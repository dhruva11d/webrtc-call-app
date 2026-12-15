package simulcast

import (
	"call-app/internal/red"
	"encoding/json"
	"log"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/codec"
	"call-app/internal/roomauth"
)

type simLayer struct {
	pc    *webrtc.PeerConnection
	ssrc  uint32
	codec webrtc.RTPCodecCapability

	received, lost, recovered atomic.Uint64 // packets arriving from the publisher, and gaps in their sequence numbers
	lastViewerPLI             atomic.Int64  // unix nanoseconds of the last viewer PLI forwarded to the publisher
	lastPacket                atomic.Int64  // unix nanoseconds of the last packet handed to viewers
	onKeyframe                func()        // replaces the RTCP write in tests
}

func (l *simLayer) requestKeyframe() {
	if l.onKeyframe != nil {
		l.onKeyframe()
		return
	}
	l.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: l.ssrc}})
}

// viewerPLIGap is the shortest time between two viewer PLIs forwarded to the publisher for one layer.
// Every forwarded PLI makes the phone encode a full 4K keyframe, so unlimited forwarding turns viewer
// loss into more loss (a keyframe is many packets), which causes more PLIs.
var viewerPLIGap = 1500 * time.Millisecond

// allowViewerPLI reports whether a viewer PLI may be forwarded now, and records it if so.
func (l *simLayer) allowViewerPLI(now time.Time) bool {
	last := l.lastViewerPLI.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < viewerPLIGap {
		return false
	}
	return l.lastViewerPLI.CompareAndSwap(last, now.UnixNano())
}

type simRegistry struct {
	room, user string
	claimed    bool // a publisher has joined under this name; viewers asking for a name do not claim it
	current    *webrtc.PeerConnection
	live       bool         // what was last reported to the presence handler; guarded by mu
	lastRTP    atomic.Int64 // unix nanoseconds of the last packet from the current publisher; 0 = none yet
	keyframes  [3]atomic.Uint64
	mu         sync.RWMutex
	layers     map[string]*simLayer
	subs       map[string]*simSub
	rates      map[string]float64
}

func newRegistry() *simRegistry {
	return &simRegistry{layers: map[string]*simLayer{}, subs: map[string]*simSub{}, rates: map[string]float64{}}
}

const (
	defaultRoom = "default"
	defaultUser = "main"
)

var nameOK = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

type roomSet struct {
	mu   sync.Mutex
	regs map[string]*simRegistry
	max  int // most publisher names in one room; 0 means no limit (the lab rooms)

	report PresenceFunc
}

var rooms = &roomSet{regs: map[string]*simRegistry{}}

func (rs *roomSet) get(room, user string) *simRegistry {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	key := room + "/" + user
	r := rs.regs[key]
	if r == nil {
		r = newRegistry()
		r.room, r.user = room, user
		rs.regs[key] = r
	}
	return r
}

// SetRoomCapacity limits how many different publisher names one room may have. Calls use 2: the
// control plane never issues a third ticket, and this is the second line of defence if it ever did.
func SetRoomCapacity(n int) {
	rooms.mu.Lock()
	rooms.max = n
	rooms.mu.Unlock()
}

// claim is get for a publisher: it refuses a new name once the room already has max of them.
func (rs *roomSet) claim(room, user string) (*simRegistry, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	key := room + "/" + user
	r := rs.regs[key]
	if r != nil && r.claimed {
		return r, true
	}
	if rs.max > 0 {
		names := 0
		for _, other := range rs.regs {
			if other.room == room && other.claimed {
				names++
			}
		}
		if names >= rs.max {
			return nil, false
		}
	}
	if r == nil {
		r = newRegistry()
		r.room, r.user = room, user
		rs.regs[key] = r
	}
	r.claimed = true
	return r, true
}

func (rs *roomSet) findSub(id string) *simSub {
	rs.mu.Lock()
	regs := make([]*simRegistry, 0, len(rs.regs))
	for _, r := range rs.regs {
		regs = append(regs, r)
	}
	rs.mu.Unlock()
	for _, r := range regs {
		r.mu.RLock()
		s := r.subs[id]
		r.mu.RUnlock()
		if s != nil {
			return s
		}
	}
	return nil
}

func (rs *roomSet) live(room string) []string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	users := []string{}
	for key, r := range rs.regs {
		rm, user, _ := strings.Cut(key, "/")
		if rm != room {
			continue
		}
		r.mu.RLock()
		n := len(r.layers)
		r.mu.RUnlock()
		if n > 0 {
			users = append(users, user)
		}
	}
	sort.Strings(users)
	return users
}

func roomAndUser(r *http.Request, userParam string) (room, user string, ok bool) {
	q := r.URL.Query()
	room, user = q.Get("room"), q.Get(userParam)
	if room == "" {
		room = defaultRoom
	}
	if user == "" {
		user = defaultUser
	}
	return room, user, nameOK.MatchString(room) && nameOK.MatchString(user)
}

func RoomHandler(auth *roomauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room := r.URL.Query().Get("room")
		if room == "" {
			room = defaultRoom
		}
		if !nameOK.MatchString(room) {
			http.Error(w, "room must be 1-32 letters, digits, - or _", http.StatusBadRequest)
			return
		}
		if !auth.Check(w, r, roomauth.RoleSubscribe, room, "") {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"room": room, "publishers": rooms.live(room)})
	}
}

const rateSmoothing = 0.3

func (r *simRegistry) recordRate(rid string, kbps float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.rates[rid]; ok {
		kbps = old + rateSmoothing*(kbps-old)
	}
	r.rates[rid] = kbps
}

func (r *simRegistry) rateSnapshot() map[string]float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]float64, len(r.rates))
	maps.Copy(out, r.rates)
	return out
}

func (r *simRegistry) newPublisher() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.layers = map[string]*simLayer{}
	r.rates = map[string]float64{}
	for _, s := range r.subs {
		s.sel.reset()
	}
}

func (r *simRegistry) dropPublisher(pc *webrtc.PeerConnection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for rid, l := range r.layers {
		if l.pc == pc {
			delete(r.layers, rid)
		}
	}
	if len(r.layers) == 0 {
		r.rates = map[string]float64{}
	}
}

func (r *simRegistry) setLayer(rid string, l *simLayer) {
	r.mu.Lock()
	r.layers[rid] = l
	r.mu.Unlock()
}

func (r *simRegistry) publisherCodec() (webrtc.RTPCodecCapability, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, l := range r.layers {
		return l.codec, true
	}
	return webrtc.RTPCodecCapability{}, false
}

const (
	kfViewerPLI = iota
	kfSelector
	kfSuppressed // viewer PLIs not forwarded because one was sent less than viewerPLIGap ago
)

func (r *simRegistry) askKeyframe(rid string, kind int, reason string) {
	r.mu.RLock()
	l := r.layers[rid]
	r.mu.RUnlock()
	if l != nil {
		if kind == kfViewerPLI && !l.allowViewerPLI(time.Now()) {
			r.keyframes[kfSuppressed].Add(1)
			return
		}
		r.keyframes[kind].Add(1)
		log.Printf("keyframe request to publisher layer %q: %s", rid, reason)
		l.requestKeyframe()
	}
}

// dispatchAudio forwards one audio packet from the publisher to every viewer that asked for audio, in the
// form that viewer takes: with the previous frame beside it (redundant), or Opus alone.
func (r *simRegistry) dispatchAudio(pkt *rtp.Packet, redundant bool) {
	r.mu.RLock()
	subs := make([]*simSub, 0, len(r.subs))
	for _, s := range r.subs {
		if s.audioWrite != nil {
			subs = append(subs, s)
		}
	}
	r.mu.RUnlock()
	for _, s := range subs {
		payload, ok := red.Convert(pkt.Payload, redundant, s.audioRED, s.opusPT)
		if !ok {
			continue
		}
		out := *pkt
		out.Payload = payload
		_ = s.audioWrite(&out)
	}
}

// A layer silent this long is not being sent: an encoder switches layers off when its uplink or CPU cannot carry them.
const layerSilent = 2 * time.Second

var layersBySize = [...]string{"q", "h", "f"}

// standIn picks the layer for a viewer whose target is not being sent: the next smaller one that is, else the
// next larger. Empty means keep to the target.
func standIn(target string, sending [len(layersBySize)]bool) string {
	i := slices.Index(layersBySize[:], target)
	if i < 0 || sending[i] {
		return ""
	}
	for j := i - 1; j >= 0; j-- {
		if sending[j] {
			return layersBySize[j]
		}
	}
	for j := i + 1; j < len(layersBySize); j++ {
		if sending[j] {
			return layersBySize[j]
		}
	}
	return ""
}

func (r *simRegistry) dispatch(rid string, pkt *rtp.Packet) {
	now := time.Now().UnixNano()
	var sending [len(layersBySize)]bool
	r.mu.RLock()
	layer := r.layers[rid]
	if layer != nil {
		layer.lastPacket.Store(now)
	}
	for i, id := range layersBySize {
		if l := r.layers[id]; l != nil {
			sending[i] = now-l.lastPacket.Load() < int64(layerSilent)
		}
	}
	subs := make([]*simSub, 0, len(r.subs))
	for _, s := range r.subs {
		subs = append(subs, s)
	}
	r.mu.RUnlock()
	for _, s := range subs {
		if layer != nil && s.mime != "" && !codec.Same(s.mime, layer.codec.MimeType) {
			s.warnMismatch(layer.codec.MimeType)
			continue
		}
		s.sel.forward(rid, pkt, standIn(s.sel.targetLayer(), sending))
	}
}
