//go:build spike

// Lab server for the G0-b/G0-c/G0-d spikes (docs/group-call/reports/G0.md). Throwaway: publishers send real
// Chrome-encoded media, one downlink connection carries ten audio and ten video slots, and /stats says what arrived.
// Run: go run -tags spike ./spikes/g0/cmd/downlinklab -addr 127.0.0.1:18090

package main

import (
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/red"
	"call-app/internal/sdp"
	"call-app/internal/vp8"
)

const (
	slotCount     = 10
	audioLevelURI = "urn:ietf:params:rtp-hdrext:ssrc-audio-level"
)

//go:embed lab.html
var labPage []byte

//go:embed e2ee_worker.js
var e2eeWorker []byte

// pluginWorker is the plugin's own browser cryptor compiled with the Dart SDK (see docs/group-call/reports/G0.md); it is read per request.
var pluginWorker = flag.String("pluginworker", "", "path of the compiled flutter_webrtc browser worker (e2ee.worker.dart.js)")

// tcpAddr switches the lab to ICE-TCP only (G0-f with a real browser): no UDP candidate exists, so the client must use TCP.
var tcpAddr = flag.String("tcp", "", "listen address for ICE-TCP; when set the lab offers TCP candidates only")

func labAPI() *webrtc.API {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		log.Fatal(err)
	}
	if err := red.Register(m); err != nil {
		log.Fatal(err)
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: audioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		log.Fatal(err)
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		log.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	if *tcpAddr != "" {
		ln, err := net.Listen("tcp", *tcpAddr)
		if err != nil {
			log.Fatal(err)
		}
		se.SetICETCPMux(webrtc.NewICETCPMux(nil, ln, 8))
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
	} else {
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
}

type layerStat struct {
	ssrc      uint32
	packets   uint64
	media     uint64
	bytes     uint64
	keyframes uint64
	heads     []string // the first bytes of the first key frames (see keyHead)
	lastAt    time.Time
	pliAt     time.Time
	keyMs     int64
}

type audioSample struct {
	PT  uint8  `json:"pt"`
	Hex string `json:"hex"`
}

type audioStat struct {
	Packets  uint64            `json:"packets"`
	Bytes    uint64            `json:"bytes"`
	RedOK    uint64            `json:"redParsed"`
	RedFail  uint64            `json:"redFailed"`
	PTs      map[string]uint64 `json:"payloadTypes"`
	Samples  []audioSample     `json:"samples"`
	Levels   uint64            `json:"levels"`
	Voiced   uint64            `json:"voiced"`
	Quiet    uint64            `json:"quiet"`
	QuietV   uint64            `json:"quietVoiced"`
	MinLevel int               `json:"minLevel"`
	MaxLevel int               `json:"maxLevel"`
	Red      bool              `json:"red"`
}

type publisher struct {
	idx    int
	pc     *webrtc.PeerConnection
	mu     sync.Mutex
	layers map[string]*layerStat
	audio  audioStat
}

type rewriter struct {
	first   bool
	lastSeq uint16
	lastTS  uint32
	seqOff  uint16
	tsOff   uint32
}

// keepExt keeps the publisher's header extensions on forwarded packets: only for the break check of G0-b.
var keepExt = flag.Bool("keepext", false, "forward the publisher's RTP header extensions (breaks the viewer)")

func (r *rewriter) apply(p *rtp.Packet, gap uint32) *rtp.Packet {
	out := p.Clone()
	if !*keepExt {
		out.Header.Extension, out.Header.Extensions, out.Header.ExtensionProfile = false, nil, 0
	}
	if r.first {
		r.seqOff = r.lastSeq + 1 - p.SequenceNumber
		r.tsOff = r.lastTS + gap - p.Timestamp
		r.first = false
	}
	out.SequenceNumber = p.SequenceNumber + r.seqOff
	out.Timestamp = p.Timestamp + r.tsOff
	r.lastSeq, r.lastTS = out.SequenceNumber, out.Timestamp
	return out
}

type slot struct {
	idx      int
	audio    *webrtc.TrackLocalStaticRTP
	video    *webrtc.TrackLocalStaticRTP
	mu       sync.Mutex
	pub      int
	rid      string
	waitKey  bool
	vrw, arw rewriter
	wroteV   uint64
	wroteA   uint64
}

type lab struct {
	redDown atomic.Bool // the downlink carries RED audio: publishers' RED packets are forwarded unchanged
	api     *webrtc.API
	mu      sync.RWMutex
	pubs    map[int]*publisher
	down    *webrtc.PeerConnection
	slot    [slotCount]*slot
}

func (l *lab) publisher(idx int) *publisher {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.pubs[idx]
}

func (l *lab) dispatchVideo(pub int, rid string, p *rtp.Packet) {
	for _, s := range l.slot {
		if s == nil {
			continue
		}
		s.mu.Lock()
		if s.pub == pub && s.rid == rid {
			if s.waitKey {
				if !vp8.IsKeyframe(p.Payload) {
					s.mu.Unlock()
					continue
				}
				s.waitKey = false
				s.vrw.first = true
			}
			out := s.vrw.apply(p, 3000)
			s.wroteV++
			s.mu.Unlock()
			s.video.WriteRTP(out)
			continue
		}
		s.mu.Unlock()
	}
}

func (l *lab) dispatchAudio(pub int, p *rtp.Packet) {
	for _, s := range l.slot {
		if s == nil {
			continue
		}
		s.mu.Lock()
		if s.pub == pub {
			out := s.arw.apply(p, 960)
			s.wroteA++
			s.mu.Unlock()
			s.audio.WriteRTP(out)
			continue
		}
		s.mu.Unlock()
	}
}

// useFIR asks for keyframes with a Full Intra Request instead of a Picture Loss Indication (G0-b keyframe throttle check).
var useFIR = flag.Bool("fir", false, "ask keyframes with FIR instead of PLI")
var firSeq atomic.Uint32

// retryMs resends the keyframe request this often until the keyframe arrives (0 = one request only).
var retryMs = flag.Int("retry", 0, "resend the keyframe request every N ms until a keyframe arrives")

func (l *lab) askKeyframe(pub int, rid string) {
	p := l.publisher(pub)
	if p == nil {
		return
	}
	p.mu.Lock()
	st := p.layers[rid]
	p.mu.Unlock()
	if st != nil {
		p.mu.Lock()
		if st.pliAt.IsZero() {
			st.pliAt = time.Now()
		}
		p.mu.Unlock()
		if *useFIR {
			p.pc.WriteRTCP([]rtcp.Packet{&rtcp.FullIntraRequest{MediaSSRC: st.ssrc, FIR: []rtcp.FIREntry{{SSRC: st.ssrc, SequenceNumber: uint8(firSeq.Add(1))}}}})
			return
		}
		p.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: st.ssrc}})
	}
}

func closeOnFailure(name string, pc *webrtc.PeerConnection) {
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		log.Printf("%s connection: %s", name, s)
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			pc.Close()
		}
	})
}

func addDTX(answer string) string {
	lines := strings.Split(answer, "\r\n")
	pt := ""
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, "a=rtpmap:"); ok && strings.Contains(strings.ToLower(rest), " opus/48000") {
			pt = rest[:strings.IndexByte(rest, ' ')]
		}
	}
	if pt == "" {
		return answer
	}
	for i, l := range lines {
		if strings.HasPrefix(l, "a=fmtp:"+pt+" ") && !strings.Contains(l, "usedtx") {
			lines[i] = l + ";usedtx=1"
		}
	}
	return strings.Join(lines, "\r\n")
}

func (l *lab) handlePub(w http.ResponseWriter, r *http.Request) {
	idx, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || idx < 0 || idx >= slotCount {
		http.Error(w, "id must be 0..9", http.StatusBadRequest)
		return
	}
	offer, ok := sdp.DecodeOffer(w, r)
	if !ok {
		return
	}
	offer.SDP = sdp.StripRTX(offer.SDP)
	pc, err := l.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	closeOnFailure(fmt.Sprintf("publisher %d", idx), pc)
	pub := &publisher{idx: idx, pc: pc, layers: map[string]*layerStat{}, audio: audioStat{MinLevel: 255, PTs: map[string]uint64{}}}
	opusPT, _ := red.Offered(offer.SDP)
	l.mu.Lock()
	if old := l.pubs[idx]; old != nil {
		old.pc.Close()
	}
	l.pubs[idx] = pub
	l.mu.Unlock()

	pc.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		if remote.Kind() == webrtc.RTPCodecTypeAudio {
			id := 0
			for _, e := range recv.GetParameters().HeaderExtensions {
				if e.URI == audioLevelURI {
					id = e.ID
				}
			}
			redType := red.NegotiatedType(recv.GetParameters().Codecs)
			pub.mu.Lock()
			pub.audio.Red = redType != 0
			pub.mu.Unlock()
			for {
				pkt, _, err := remote.ReadRTP()
				if err != nil {
					return
				}
				pub.mu.Lock()
				pub.audio.Packets++
				pub.audio.Bytes += uint64(len(pkt.Payload))
				pub.audio.PTs[strconv.Itoa(int(pkt.PayloadType))]++
				if redType != 0 && pkt.PayloadType == redType {
					if _, ok := red.Convert(pkt.Payload, true, false, opusPT); ok {
						pub.audio.RedOK++
					} else {
						pub.audio.RedFail++
					}
				}
				if len(pub.audio.Samples) < 4 && pub.audio.Packets > 60 && len(pkt.Payload) > 40 {
					pub.audio.Samples = append(pub.audio.Samples, audioSample{pkt.PayloadType, hex.EncodeToString(pkt.Payload)})
				}
				if raw := pkt.GetExtension(uint8(id)); id != 0 && raw != nil {
					var ext rtp.AudioLevelExtension
					if ext.Unmarshal(raw) == nil {
						pub.audio.Levels++
						if ext.Voice {
							pub.audio.Voiced++
						}
						if ext.Level >= 100 {
							pub.audio.Quiet++
							if ext.Voice {
								pub.audio.QuietV++
							}
						}
						pub.audio.MinLevel = min(pub.audio.MinLevel, int(ext.Level))
						pub.audio.MaxLevel = max(pub.audio.MaxLevel, int(ext.Level))
					}
				}
				pub.mu.Unlock()
				// per packet: a publisher can negotiate RED and still send plain Opus (the phone does)
				if (redType != 0 && pkt.PayloadType == redType) == l.redDown.Load() {
					l.dispatchAudio(idx, pkt)
				}
			}
		}
		rid := remote.RID()
		if rid == "" {
			rid = "h"
		}
		st := &layerStat{ssrc: uint32(remote.SSRC())}
		pub.mu.Lock()
		pub.layers[rid] = st
		pub.mu.Unlock()
		log.Printf("publisher %d layer %q started: %s ssrc=%d", idx, rid, remote.Codec().MimeType, st.ssrc)
		pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: st.ssrc}})
		for {
			pkt, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			key := vp8.IsKeyframe(pkt.Payload)
			pub.mu.Lock()
			st.packets++
			if len(pkt.Payload) > 0 {
				st.media++
			}
			st.bytes += uint64(len(pkt.Payload))
			st.lastAt = time.Now()
			if key {
				st.keyframes++
				if len(st.heads) < 3 {
					if h := keyHead(pkt.Payload); h != "" {
						st.heads = append(st.heads, h)
					}
				}
				if !st.pliAt.IsZero() {
					st.keyMs = time.Since(st.pliAt).Milliseconds()
					st.pliAt = time.Time{}
				}
			}
			pub.mu.Unlock()
			l.dispatchVideo(idx, rid, pkt)
		}
	})

	answer, err := sdp.Negotiate(pc, offer)
	if err != nil {
		pc.Close()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("dtx") == "1" {
		answer.SDP = addDTX(answer.SDP)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(answer)
}

func (l *lab) handleDown(w http.ResponseWriter, r *http.Request) {
	offer, ok := sdp.DecodeOffer(w, r)
	if !ok {
		return
	}
	pc, err := l.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	closeOnFailure("downlink", pc)
	if err := pc.SetRemoteDescription(offer); err != nil {
		pc.Close()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	opus := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}
	redDown := r.URL.Query().Get("red") == "1"
	l.redDown.Store(redDown)
	if redDown {
		opus = red.Capability
	}
	vp8c := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	var slots [slotCount]*slot
	for i := range slots {
		a, err := webrtc.NewTrackLocalStaticRTP(opus, "audio", fmt.Sprintf("seat%d", i))
		if err == nil {
			var as *webrtc.RTPSender
			if as, err = pc.AddTrack(a); err == nil {
				go drain(as)
			}
		}
		if err != nil {
			pc.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		slots[i] = &slot{idx: i, audio: a, pub: -1}
	}
	for i := range slots {
		v, err := webrtc.NewTrackLocalStaticRTP(vp8c, "video", fmt.Sprintf("seat%d", i))
		if err != nil {
			pc.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sender, err := pc.AddTrack(v)
		if err != nil {
			pc.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		slots[i].video = v
		go l.watchSlot(slots[i], sender)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		pc.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		pc.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	<-gathered
	l.mu.Lock()
	if l.down != nil {
		l.down.Close()
	}
	l.down, l.slot = pc, slots
	l.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(pc.LocalDescription())
}

func drain(s *webrtc.RTPSender) {
	for {
		if _, _, err := s.ReadRTCP(); err != nil {
			return
		}
	}
}

func (l *lab) watchSlot(s *slot, sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				s.mu.Lock()
				pub, rid := s.pub, s.rid
				s.mu.Unlock()
				l.askKeyframe(pub, rid)
			}
		}
	}
}

func (l *lab) handleSlot(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	k, err1 := strconv.Atoi(q.Get("slot"))
	pub, err2 := strconv.Atoi(q.Get("pub"))
	rid := q.Get("rid")
	l.mu.RLock()
	var s *slot
	if err1 == nil && k >= 0 && k < slotCount {
		s = l.slot[k]
	}
	l.mu.RUnlock()
	if s == nil || err2 != nil {
		http.Error(w, "slot 0..9 (after /down) and pub required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.pub, s.rid, s.waitKey = pub, rid, true
	s.arw.first = true
	s.mu.Unlock()
	l.askKeyframe(pub, rid)
	if *retryMs > 0 {
		go func() {
			for i := 0; i < 40; i++ {
				time.Sleep(time.Duration(*retryMs) * time.Millisecond)
				s.mu.Lock()
				waiting := s.waitKey && s.pub == pub && s.rid == rid
				s.mu.Unlock()
				if !waiting {
					return
				}
				l.askKeyframe(pub, rid)
			}
		}()
	}
	w.WriteHeader(http.StatusNoContent)
}

type layerOut struct {
	Packets   uint64   `json:"packets"`
	Media     uint64   `json:"media"`
	Bytes     uint64   `json:"bytes"`
	Keyframes uint64   `json:"keyframes"`
	AgeMs     int64    `json:"ageMs"`
	KeyMs     int64    `json:"keyMs"`
	KeyHead   []string `json:"keyHead"`
}

func (l *lab) handleStats(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{"nowMs": time.Now().UnixMilli()}
	pubs := map[string]any{}
	l.mu.RLock()
	for idx, p := range l.pubs {
		p.mu.Lock()
		layers := map[string]layerOut{}
		for rid, st := range p.layers {
			layers[rid] = layerOut{st.packets, st.media, st.bytes, st.keyframes, time.Since(st.lastAt).Milliseconds(), st.keyMs, append([]string(nil), st.heads...)}
		}
		// the encoder runs after the unlock: a plain struct copy would still share the PTs map and Samples slice with the writer
		audio := p.audio
		audio.PTs = maps.Clone(p.audio.PTs)
		audio.Samples = slices.Clone(p.audio.Samples)
		pubs[strconv.Itoa(idx)] = map[string]any{"layers": layers, "audio": audio}
		p.mu.Unlock()
	}
	slots := []map[string]any{}
	for _, s := range l.slot {
		if s == nil {
			continue
		}
		s.mu.Lock()
		slots = append(slots, map[string]any{"slot": s.idx, "pub": s.pub, "rid": s.rid, "waitKey": s.waitKey, "wroteVideo": s.wroteV, "wroteAudio": s.wroteA})
		s.mu.Unlock()
	}
	l.mu.RUnlock()
	out["pubs"], out["slots"] = pubs, slots
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18090", "listen address")
	flag.Parse()
	l := &lab{api: labAPI(), pubs: map[int]*publisher{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/pub", l.handlePub)
	mux.HandleFunc("/down", l.handleDown)
	mux.HandleFunc("/slot", l.handleSlot)
	mux.HandleFunc("/stats", l.handleStats)
	hub := &phoneHub{}
	mux.HandleFunc("/phone/set", hub.handleSet)
	mux.HandleFunc("/phone/next", hub.handleNext)
	mux.HandleFunc("/phone/report", hub.handleReport)
	mux.HandleFunc("/phone/reports", hub.handleReports)
	mux.HandleFunc("/phone/mark", hub.handleMark)
	mux.HandleFunc("/phone/marks", hub.handleMarks)
	mux.HandleFunc("/e2ee.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(e2eeWorker)
	})
	mux.HandleFunc("/plugin-worker.js", func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(*pluginWorker)
		if *pluginWorker == "" || err != nil {
			http.Error(w, "start the lab with -pluginworker <compiled worker>", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(labPage)
	})
	log.Printf("downlink lab on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
