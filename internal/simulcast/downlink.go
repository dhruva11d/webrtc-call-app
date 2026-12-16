package simulcast

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/alloc"
	"call-app/internal/bwe"
	"call-app/internal/codec"
	"call-app/internal/netem"
	"call-app/internal/netpath"
	"call-app/internal/red"
	"call-app/internal/roomauth"
	"call-app/internal/rtprewrite"
	"call-app/internal/sdp"
	"call-app/internal/speaker"
)

// A group call is received on one connection, the downlink, with SlotCount audio and SlotCount video lines that are
// negotiated once (docs/group-call/04 section 5). Slot k always carries the person in seat k, so joining and leaving
// only change what a line is fed from. The call service says who sits where with SetSeats; the media server keeps no
// membership of its own.
const SlotCount = 10

// wantsPerSecond is how often one downlink may replace its want list.
const wantsPerSecond = 5

// The estimate a downlink starts from: room for nine small pictures and the voices.
const downlinkStartBps = 2_000_000

var tierLayer = map[string]int{"full": 2, "main": 1, "grid": 0, "hidden": alloc.None}

type groupRoom struct {
	version int64
	seats   map[string]int // publisher name to slot
	downs   map[string]*downlink

	dmu      sync.Mutex // the detector: voice packets and the tick both use it
	det      speaker.Detector
	dominant string // guarded by the roomSet, like talking
	talking  []string
	untold   bool // the next three belong to the tick alone
	spokeAt  time.Time
	needs    map[string]*needState
}

type downlink struct {
	id, room, name string
	rooms          *roomSet
	pc             *webrtc.PeerConnection
	mux            ice.UDPMux
	shaper         *netem.ShapedConn

	audioPT  uint8
	audioRED bool

	mu       sync.Mutex
	slots    [SlotCount]*slotOut
	wants    [SlotCount]int // what the viewer asked for, per slot
	pinned   [SlotCount]bool
	steady   [SlotCount]alloc.Steady
	estimate func() float64    // kbps the viewer's line carries
	target   [SlotCount]string // the layer each slot is sent
	asked    []time.Time       // when the last want lists arrived
	up       bool              // the connection is established
	tcp      bool              // media goes over TCP: small pictures only, and less of the estimate
	closed   bool
}

// slotOut is one pair of lines. The tracks stay for the life of the downlink; the source behind them changes.
type slotOut struct {
	video, audio func(*rtp.Packet) error

	source string  // publisher name, "" when nobody sits here
	sub    *simSub // registered with the source's registry

	audioMu  sync.Mutex
	audioGen uint64
	audioRW  rtprewrite.Rewriter
}

func (rs *roomSet) group(room string) *groupRoom {
	if rs.groups == nil {
		rs.groups = map[string]*groupRoom{}
	}
	g := rs.groups[room]
	if g == nil {
		g = &groupRoom{seats: map[string]int{}, downs: map[string]*downlink{}}
		rs.groups[room] = g
	}
	return g
}

func (rs *roomSet) isGroup(room string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.groups[room] != nil
}

// seated says whether name may send or receive in room: always in a 1:1 or lab room, only with a seat in a group room.
func (rs *roomSet) seated(room, name string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	g := rs.groups[room]
	if g == nil {
		return true
	}
	_, ok := g.seats[name]
	return ok
}

// SetSeats makes room a group room and says who sits in which slot. An update older than the one already applied (by
// version) is ignored, so two changes told out of order cannot bring a person back. Anybody who had a seat and no longer
// has one is disconnected at once.
func SetSeats(room string, version int64, seats map[string]int) { rooms.setSeats(room, version, seats) }

func (rs *roomSet) setSeats(room string, version int64, seats map[string]int) {
	rs.mu.Lock()
	g := rs.group(room)
	if version < g.version {
		rs.mu.Unlock()
		return
	}
	g.version = version
	var gone []string
	for name := range g.seats {
		if _, still := seats[name]; !still {
			gone = append(gone, name)
		}
	}
	g.seats = map[string]int{}
	for name, seat := range seats {
		if seat >= 0 && seat < SlotCount {
			g.seats[name] = seat
		}
	}
	var closing []*downlink
	for _, name := range gone {
		if d := g.downs[name]; d != nil {
			closing = append(closing, d)
			delete(g.downs, name)
		}
	}
	downs := make([]*downlink, 0, len(g.downs))
	for _, d := range g.downs {
		downs = append(downs, d)
	}
	if !rs.ticking {
		rs.ticking = true
		go rs.runGroups()
	}
	rs.mu.Unlock()

	for _, d := range closing {
		d.close()
	}
	for _, name := range gone {
		rs.removeParticipant(room, name)
	}
	for _, d := range downs {
		d.retarget()
	}
}

// shutFor outlives every ticket of a room that has ended.
const shutFor = 10 * time.Minute

// shut leaves an ended group room behind as one nobody has a seat in, so an old ticket opens nothing and a change told
// late does not bring it back. The caller holds rs.mu.
func (rs *roomSet) shut(room string) {
	gone := &groupRoom{version: math.MaxInt64, seats: map[string]int{}, downs: map[string]*downlink{}}
	rs.groups[room] = gone
	time.AfterFunc(shutFor, func() {
		rs.mu.Lock()
		defer rs.mu.Unlock()
		if rs.groups[room] == gone {
			delete(rs.groups, room)
		}
	})
}

// removeParticipant closes what a person who has left still had: their uplink, and any 1:1 viewer connection left over
// from before the call became a group call (those carry no identity, so all of them go).
func (rs *roomSet) removeParticipant(room, name string) {
	rs.mu.Lock()
	key := room + "/" + name
	gone := rs.regs[key]
	delete(rs.regs, key)
	var others []*simRegistry
	for _, r := range rs.regs {
		if r.room == room {
			others = append(others, r)
		}
	}
	rs.mu.Unlock()

	var pcs []*webrtc.PeerConnection
	if gone != nil {
		others = append(others, gone)
		gone.mu.Lock()
		if gone.current != nil {
			pcs = append(pcs, gone.current)
		}
		gone.live, gone.current = false, nil
		for _, l := range gone.layers {
			if l.pc != nil {
				pcs = append(pcs, l.pc)
			}
		}
		gone.mu.Unlock()
	}
	for _, r := range others {
		r.mu.Lock()
		for id, s := range r.subs {
			if !s.slot && s.pc != nil {
				pcs = append(pcs, s.pc)
				delete(r.subs, id)
			}
		}
		r.mu.Unlock()
	}
	for _, pc := range pcs {
		pc.Close()
	}
}

func (rs *roomSet) peek(room, name string) *simRegistry {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.regs[room+"/"+name]
}

// seatNames is who sits in each slot of room, "" for an empty one.
func (rs *roomSet) seatNames(room string) (out [SlotCount]string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if g := rs.groups[room]; g != nil {
		for name, seat := range g.seats {
			out[seat] = name
		}
	}
	return out
}

// retarget points every slot at the person who sits in its seat now. The person's own slot stays empty.
func (d *downlink) retarget() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	for k, name := range d.rooms.seatNames(d.room) {
		if name == d.name {
			name = ""
		}
		slot := d.slots[k]
		// A registry can be replaced (the person left and joined again): the slot must follow the new one.
		if name == slot.source && (name == "" || d.rooms.peek(d.room, name) != nil && d.rooms.peek(d.room, name) == slot.sub.reg) {
			continue
		}
		d.assign(k, name)
	}
	d.allocate(time.Now(), true)
}

// assign moves slot k to another publisher ("" for nobody). The caller holds d.mu.
func (d *downlink) assign(k int, name string) {
	slot := d.slots[k]
	var numbering rtprewrite.Rewriter
	if old := slot.sub; old != nil {
		old.reg.mu.Lock()
		delete(old.reg.subs, old.id)
		old.reg.mu.Unlock()
		numbering = old.sel.retire()
	}
	slot.audioMu.Lock()
	slot.audioGen++
	gen := slot.audioGen
	slot.audioRW.BeginSource()
	slot.audioMu.Unlock()
	slot.source, slot.sub = name, nil
	if name == "" {
		// nobody: the numbering is kept for whoever sits here next
		slot.sub = d.newSlotSub(k, gen, numbering, &simRegistry{subs: map[string]*simSub{}})
		return
	}
	reg := d.rooms.get(d.room, name)
	sub := d.newSlotSub(k, gen, numbering, reg)
	slot.sub = sub
	reg.mu.Lock()
	reg.subs[sub.id] = sub
	reg.mu.Unlock()
}

func (d *downlink) newSlotSub(k int, gen uint64, numbering rtprewrite.Rewriter, reg *simRegistry) *simSub {
	slot := d.slots[k]
	id := d.id + "-" + string(rune('0'+k))
	sub := &simSub{id: id, room: d.room, reg: reg, slot: true, mime: webrtc.MimeTypeVP8, audioRED: d.audioRED, opusPT: d.audioPT}
	sub.audioWrite = func(p *rtp.Packet) error {
		slot.audioMu.Lock()
		defer slot.audioMu.Unlock()
		if slot.audioGen != gen {
			return nil
		}
		out := *p
		out.Header.Extension, out.Header.Extensions = false, nil
		slot.audioRW.Rewrite(&out, time.Now())
		return slot.audio(&out)
	}
	numbering.BeginSource()
	sub.sel = &selector{
		held:        !d.up,
		rw:          numbering,
		target:      d.target[k],
		waitingFrom: time.Now(),
		dropEmpty:   true,
		isKey:       codec.Keyframe(webrtc.MimeTypeVP8),
		write: func(p *rtp.Packet) error {
			// The publisher's header extensions are numbered for its connection, not this one (R-26).
			p.Header.Extension, p.Header.Extensions = false, nil
			return slot.video(p)
		},
		askKeyframe: func(rid string) {
			reg.askKeyframe(rid, kfSelector, "downlink "+sub.tag()+" switching to this layer")
		},
		onSwitch: func(from, to string, waited time.Duration) {
			log.Printf("[down %s] seat %d: %q -> %q after waiting %v for a keyframe", d.tag(), k, from, to, waited.Round(time.Millisecond))
		},
	}
	return sub
}

func (d *downlink) connected() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.up = true
	for _, slot := range d.slots {
		if slot != nil && slot.sub != nil {
			slot.sub.sel.release()
		}
	}
}

func (d *downlink) close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	for _, slot := range d.slots {
		if slot != nil && slot.sub != nil {
			slot.sub.reg.mu.Lock()
			delete(slot.sub.reg.subs, slot.sub.id)
			slot.sub.reg.mu.Unlock()
			slot.sub.sel.retire()
		}
	}
	pc, mux := d.pc, d.mux
	d.mu.Unlock()
	if pc != nil {
		pc.Close()
	}
	if mux != nil {
		mux.Close()
	}
}

// path is told which way the media goes, and chooses the pictures again.
func (d *downlink) path(tcp bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tcp = tcp
	d.allocate(time.Now(), true)
}

// wanted is what slot k should show at most: the viewer's wish, held to the small picture on TCP. The caller holds d.mu.
func (d *downlink) wanted(k int) int {
	if d.tcp {
		return min(d.wants[k], 0)
	}
	return d.wants[k]
}

// add makes d the downlink of its person, closing the one they had before.
func (rs *roomSet) add(d *downlink) bool {
	rs.mu.Lock()
	g := rs.groups[d.room]
	if g == nil {
		rs.mu.Unlock()
		return false
	}
	if _, ok := g.seats[d.name]; !ok {
		rs.mu.Unlock()
		return false
	}
	old := g.downs[d.name]
	g.downs[d.name] = d
	rs.mu.Unlock()
	if old != nil {
		old.close()
	}
	d.retarget()
	return true
}

func (rs *roomSet) drop(d *downlink) {
	rs.mu.Lock()
	if g := rs.groups[d.room]; g != nil && g.downs[d.name] == d {
		delete(g.downs, d.name)
	}
	rs.mu.Unlock()
	d.close()
}

func (rs *roomSet) findDown(id string) *downlink {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for _, g := range rs.groups {
		for _, d := range g.downs {
			if d.id == id {
				return d
			}
		}
	}
	return nil
}

// downOffer checks that an offer is the fixed shape of a downlink: SlotCount audio lines, then SlotCount video lines,
// all of them for receiving.
func downOffer(offer string) bool {
	var kinds []string
	receiving := 0
	for _, line := range strings.Split(strings.ReplaceAll(offer, "\r\n", "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, "m="); ok {
			kinds = append(kinds, strings.Fields(rest + " ?")[0])
		}
		if line == "a=recvonly" {
			receiving++
		}
	}
	want := append(slices.Repeat([]string{"audio"}, SlotCount), slices.Repeat([]string{"video"}, SlotCount)...)
	return slices.Equal(kinds, want) && receiving == 2*SlotCount
}

// DownHandler is POST /simulcast-down?room&user: the downlink offer of a person in a group call. The ticket must be the
// one that publishes as that user, which is what tells the server whose seat to leave empty.
func DownHandler(auth *roomauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		room, user, nameValid := roomAndUser(r, "user")
		if !nameValid {
			http.Error(w, "room and user must be 1-32 letters, digits, - or _", http.StatusBadRequest)
			return
		}
		if !auth.Check(w, r, roomauth.RolePublish, room, user) {
			return
		}
		if !rooms.isGroup(room) || !rooms.seated(room, user) {
			http.Error(w, "not in a group call in this room", http.StatusForbidden)
			return
		}
		offer, ok := sdp.DecodeOffer(w, r)
		if !ok {
			return
		}
		if !downOffer(offer.SDP) {
			http.Error(w, "a downlink offer has 10 audio and then 10 video receive-only lines", http.StatusBadRequest)
			return
		}
		d, answer, err := newDownlink(rooms, room, user, offer)
		if err != nil {
			log.Printf("downlink for %s/%s failed: %v", room, user, err)
			http.Error(w, "the downlink could not be set up", http.StatusBadRequest)
			return
		}
		if !rooms.add(d) {
			d.close()
			http.Error(w, "not in a group call in this room", http.StatusForbidden)
			return
		}
		log.Printf("[down %s] %s/%s: %d slots, redundant audio %v", d.tag(), room, user, SlotCount, d.audioRED)
		w.Header().Set("X-Sub-Id", d.id)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(answer)
	}
}

func (d *downlink) tag() string { return d.id[:8] }

func newDownlink(rs *roomSet, room, name string, offer webrtc.SessionDescription) (*downlink, *webrtc.SessionDescription, error) {
	rig, err := bwe.NewRigAt(downlinkStartBps)
	if err != nil {
		return nil, nil, err
	}
	pc, err := rig.API.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		rig.Mux.Close()
		return nil, nil, err
	}
	buf := make([]byte, 16)
	rand.Read(buf)
	d := &downlink{id: hex.EncodeToString(buf), room: room, name: name, rooms: rs, pc: pc, mux: rig.Mux, shaper: rig.Shaper}
	est, err := bwe.TakeEstimator(rig.Estimator)
	if err != nil {
		d.close()
		return nil, nil, err
	}
	d.estimate = func() float64 { return float64(est.GetTargetBitrate()) / 1000 }
	d.audioPT, d.audioRED = red.Offered(offer.SDP)
	for k := range d.target {
		d.target[k] = layerName(tierLayer["grid"])
	}
	netpath.Watch(pc, room+"/"+name, d.path)
	answer, err := d.negotiate(offer)
	if err != nil {
		d.close()
		return nil, nil, err
	}
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		log.Printf("[down %s] connection: %s", d.tag(), s)
		if s == webrtc.PeerConnectionStateConnected {
			d.connected()
		}
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			d.rooms.drop(d)
		}
	})
	return d, answer, nil
}

// negotiate answers the offer with one track on every line: the audio tracks in slot order, then the video tracks, which
// is the order the offered lines are filled in.
func (d *downlink) negotiate(offer webrtc.SessionDescription) (*webrtc.SessionDescription, error) {
	if err := d.pc.SetRemoteDescription(offer); err != nil {
		return nil, err
	}
	audio := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	if d.audioRED {
		audio = red.Capability
	}
	video := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	for k := range d.slots {
		d.slots[k] = &slotOut{audioRW: rtprewrite.Rewriter{Rate: 48000}}
	}
	add := func(c webrtc.RTPCodecCapability, kind string, k int) (func(*rtp.Packet) error, *webrtc.RTPSender, error) {
		track, err := webrtc.NewTrackLocalStaticRTP(c, kind, "seat"+string(rune('0'+k)))
		if err != nil {
			return nil, nil, err
		}
		sender, err := d.pc.AddTrack(track)
		if err != nil {
			return nil, nil, err
		}
		return track.WriteRTP, sender, nil
	}
	for k, slot := range d.slots {
		write, sender, err := add(audio, "audio", k)
		if err != nil {
			return nil, err
		}
		slot.audio = write
		go func() {
			for {
				if _, _, err := sender.ReadRTCP(); err != nil {
					return
				}
			}
		}()
	}
	for k, slot := range d.slots {
		write, sender, err := add(video, "video", k)
		if err != nil {
			return nil, err
		}
		slot.video = write
		go d.readFeedback(k, sender)
	}
	answer, err := d.pc.CreateAnswer(nil)
	if err != nil {
		return nil, err
	}
	gathered := webrtc.GatheringCompletePromise(d.pc)
	if err := d.pc.SetLocalDescription(answer); err != nil {
		return nil, err
	}
	<-gathered
	return d.pc.LocalDescription(), nil
}

// readFeedback passes a viewer's request for a keyframe to whoever sits in the slot.
func (d *downlink) readFeedback(k int, sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				d.mu.Lock()
				sub := d.slots[k].sub
				d.mu.Unlock()
				if sub != nil {
					if cur := sub.sel.currentLayer(); cur != "" {
						sub.reg.askKeyframe(cur, kfViewerPLI, "downlink "+d.tag()+" sent PLI/FIR")
					}
				}
			}
		}
	}
}

type wantEntry struct {
	Seat   int    `json:"seat"`
	Tier   string `json:"tier"`
	Pinned bool   `json:"pinned"`
}

// want replaces the whole list: a seat that is not named is not shown. It reports false when the list arrives too often.
func (d *downlink) want(list []wantEntry, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = slices.DeleteFunc(d.asked, func(t time.Time) bool { return now.Sub(t) >= time.Second })
	if len(d.asked) >= wantsPerSecond {
		return false
	}
	d.asked = append(d.asked, now)
	for k := range d.wants {
		d.wants[k], d.pinned[k] = alloc.None, false
	}
	for _, e := range list {
		d.wants[e.Seat], d.pinned[e.Seat] = tierLayer[e.Tier], e.Pinned
	}
	// an empty slot takes the answer at once, so that whoever sits there next is already set
	for k, slot := range d.slots {
		if slot != nil && slot.source == "" {
			d.steady[k].Layer = min(d.wants[k], 0)
			d.setLayer(k, d.steady[k].Layer)
		}
	}
	d.allocate(now, true)
	return true
}

// WantHandler is POST /simulcast-want with {"sub": "<X-Sub-Id>", "want": [{"seat": 0, "tier": "main"}]}.
func WantHandler(auth *roomauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Sub  string      `json:"sub"`
			Want []wantEntry `json:"want"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.Want == nil || len(body.Want) > SlotCount {
			http.Error(w, "want needs sub and a list of at most 10 entries", http.StatusBadRequest)
			return
		}
		for _, e := range body.Want {
			if _, ok := tierLayer[e.Tier]; !ok || e.Seat < 0 || e.Seat >= SlotCount {
				http.Error(w, "seat is 0 to 9 and tier is full, main, grid or hidden", http.StatusBadRequest)
				return
			}
		}
		d := rooms.findDown(body.Sub)
		if d == nil {
			http.Error(w, "unknown downlink", http.StatusNotFound)
			return
		}
		if !auth.Check(w, r, roomauth.RolePublish, d.room, d.name) {
			return
		}
		if !d.want(body.Want, time.Now()) {
			http.Error(w, "too many want lists", http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// SeatsHandler lets the lab page set the seats that the call service sets in the real server. Lab routes only.
func SeatsHandler(auth *roomauth.Auth) http.HandlerFunc {
	var mu sync.Mutex
	var version int64
	return func(w http.ResponseWriter, r *http.Request) {
		room := r.URL.Query().Get("room")
		var seats map[string]int
		if r.Method != http.MethodPost || !nameOK.MatchString(room) || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&seats) != nil {
			http.Error(w, "POST {\"name\": seat} with ?room=", http.StatusBadRequest)
			return
		}
		if auth != nil && !auth.Check(w, r, roomauth.RoleSubscribe, room, "") {
			return
		}
		mu.Lock()
		version++
		v := version
		mu.Unlock()
		SetSeats(room, v, seats)
		w.WriteHeader(http.StatusNoContent)
	}
}
