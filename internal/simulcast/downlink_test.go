package simulcast

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/red"
	"call-app/internal/roomauth"
	"call-app/internal/rtc"
)

// Headless people: each publishes three layers and voice to the real handlers and receives a downlink, as a phone does.
// A video payload is {VP8 start byte, frame type, person, layer}; a voice frame is {person, number high, number low}.
//
// validate:allow M13 synthetic packets: there is no encoder to ask a keyframe of, the test sends one in every 10
// validate:allow M06 each connection makes exactly one offer
// validate:allow M05 test clients: a connection that fails makes the wait for media fail the test

const testSecret = "a-test-room-secret-long-enough"

type sfu struct {
	t    *testing.T
	auth *roomauth.Auth
	url  string
}

func newSFU(t *testing.T) *sfu {
	t.Helper()
	auth, err := roomauth.New(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Routes(mux, rtc.NewAPI(rtc.Options{}), auth, t.TempDir(), false)
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return &sfu{t: t, auth: auth, url: s.URL}
}

func clientAPI(t *testing.T) *webrtc.API {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if err := red.Register(m); err != nil {
		t.Fatal(err)
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: rtc.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
}

// post sends an offer and returns the status and the response.
func (s *sfu) post(path, token string, body any) (int, []byte, http.Header) {
	s.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", s.url+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, resp.Header
}

func (s *sfu) token(room, name string) string { return s.auth.CallToken(room, name, time.Minute) }

func offerOf(t *testing.T, pc *webrtc.PeerConnection) webrtc.SessionDescription {
	t.Helper()
	o, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(o); err != nil {
		t.Fatal(err)
	}
	<-gathered
	return *pc.LocalDescription()
}

func waitFor(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", within, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func connectedWithin(t *testing.T, pc *webrtc.PeerConnection, d time.Duration) {
	t.Helper()
	waitFor(t, "a connection", d, func() bool { return pc.ConnectionState() == webrtc.PeerConnectionStateConnected })
}

var layerCode = map[string]byte{"q": 1, "h": 2, "f": 3}

type publisher struct {
	pc      *webrtc.PeerConnection
	stop    chan struct{}
	padding bool         // send a packet without payload after every frame
	level   atomic.Int32 // loudness put on the voice, in dBov below full scale; 0 puts none
	once    sync.Once
}

func (p *publisher) close() {
	p.once.Do(func() {
		close(p.stop)
		p.pc.Close()
	})
}

// publish joins room as name, the person numbered who, and sends three layers and voice until closed.
func (s *sfu) publish(room, name string, who byte, padding bool) *publisher {
	s.t.Helper()
	t := s.t
	pc, err := clientAPI(t).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	p := &publisher{pc: pc, stop: make(chan struct{}), padding: padding}
	t.Cleanup(p.close)

	voice, err := webrtc.NewTrackLocalStaticRTP(red.Capability, "audio", "pub")
	if err != nil {
		t.Fatal(err)
	}
	voiceSender, err := pc.AddTrack(voice)
	if err != nil {
		t.Fatal(err)
	}
	vp8 := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	tracks := map[string]*webrtc.TrackLocalStaticRTP{}
	var sender *webrtc.RTPSender
	for _, rid := range []string{"q", "h", "f"} {
		track, err := webrtc.NewTrackLocalStaticRTP(vp8, "video", "pub", webrtc.WithRTPStreamID(rid))
		if err != nil {
			t.Fatal(err)
		}
		tracks[rid] = track
		if sender == nil {
			sender, err = pc.AddTrack(track)
		} else {
			err = sender.AddEncoding(track)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	code, body, _ := s.post("/simulcast?room="+room+"&user="+name, s.token(room, name), offerOf(t, pc))
	if code != 200 {
		t.Fatalf("publish: %d %s", code, body)
	}
	var answer webrtc.SessionDescription
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	connectedWithin(t, pc, 15*time.Second)

	var levelExt uint8
	for _, e := range voiceSender.GetParameters().HeaderExtensions {
		if e.URI == rtc.AudioLevelURI {
			levelExt = uint8(e.ID)
		}
	}
	var mid, ridExt uint8
	for _, e := range sender.GetParameters().HeaderExtensions {
		switch e.URI {
		case "urn:ietf:params:rtp-hdrext:sdes:mid":
			mid = uint8(e.ID)
		case "urn:ietf:params:rtp-hdrext:sdes:rtp-stream-id":
			ridExt = uint8(e.ID)
		}
	}
	videoMid := ""
	for _, tr := range pc.GetTransceivers() {
		if tr.Sender() == sender {
			videoMid = tr.Mid()
		}
	}

	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		var seq = map[string]uint16{}
		var frame uint16
		for n := 0; ; n++ {
			select {
			case <-p.stop:
				return
			case <-tick.C:
			}
			// voice, redundant: the frame before beside this one
			frame++
			seq["a"]++
			prev, cur := []byte{who, byte((frame - 1) >> 8), byte(frame - 1)}, []byte{who, byte(frame >> 8), byte(frame)}
			payload := append([]byte{0x80 | 111, 960 >> 6, (960 & 0x3f) << 2, byte(len(prev)), 111}, prev...)
			spoken := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq["a"], Timestamp: uint32(frame) * 960}, Payload: append(payload, cur...)}
			if level := p.level.Load(); level != 0 && levelExt != 0 {
				spoken.SetExtension(levelExt, []byte{0x80 | byte(level)})
			}
			voice.WriteRTP(spoken)
			if n%2 != 0 {
				continue
			}
			kind := byte(1)
			if (n/2)%10 == 0 {
				kind = 0 // a keyframe
			}
			for rid, track := range tracks {
				send := func(body []byte) {
					seq[rid]++
					pkt := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq[rid], Timestamp: uint32(n) * 1800, Marker: true}, Payload: body}
					pkt.SetExtension(mid, []byte(videoMid))
					pkt.SetExtension(ridExt, []byte(rid))
					track.WriteRTP(pkt)
				}
				send([]byte{0x10, kind, who, layerCode[rid]})
				if p.padding {
					send(nil)
				}
			}
		}
	}()
	return p
}

type seen struct {
	who, layer, kind byte
	seq              uint16
}

type viewer struct {
	t    *testing.T
	s    *sfu
	pc   *webrtc.PeerConnection
	id   string
	room string
	name string

	mu       sync.Mutex
	video    [SlotCount][]seen
	voice    [SlotCount]map[int]int // frame number (person in the high bits) to times seen
	badExt   int
	empty    int
	streamOf map[int]string
}

// downlinkOffer makes the fixed offer: ten audio then ten video receive-only lines.
func downlinkOffer(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	pc, err := clientAPI(t).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
		for i := 0; i < SlotCount; i++ {
			if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return pc
}

func (s *sfu) watch(room, name string) *viewer {
	s.t.Helper()
	t := s.t
	v := &viewer{t: t, s: s, room: room, name: name, pc: downlinkOffer(t), streamOf: map[int]string{}}
	for k := range v.voice {
		v.voice[k] = map[int]int{}
	}
	v.pc.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		mid := -1
		for _, tr := range v.pc.GetTransceivers() {
			if tr.Receiver() == recv {
				fmt.Sscan(tr.Mid(), &mid)
			}
		}
		v.mu.Lock()
		v.streamOf[mid] = remote.StreamID()
		v.mu.Unlock()
		redPT := uint8(63)
		for {
			pkt, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			v.take(mid, pkt, redPT)
		}
	})
	code, body, header := s.post("/simulcast-down?room="+room+"&user="+name, s.token(room, name), offerOf(t, v.pc))
	if code != 200 {
		t.Fatalf("downlink: %d %s", code, body)
	}
	var answer webrtc.SessionDescription
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"m=audio", "m=video"} {
		if n := strings.Count(answer.SDP, m); n != SlotCount {
			t.Fatalf("the answer has %d %s lines", n, m)
		}
	}
	if err := v.pc.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	v.id = header.Get("X-Sub-Id")
	connectedWithin(t, v.pc, 15*time.Second)
	return v
}

func (v *viewer) take(mid int, pkt *rtp.Packet, redPT uint8) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range pkt.GetExtensionIDs() {
		switch string(pkt.GetExtension(id)) {
		case "q", "h", "f":
			v.badExt++
		}
	}
	if len(pkt.Payload) == 0 {
		v.empty++
		return
	}
	if mid >= SlotCount {
		if len(pkt.Payload) >= 4 {
			v.video[mid-SlotCount] = append(v.video[mid-SlotCount], seen{who: pkt.Payload[2], layer: pkt.Payload[3], kind: pkt.Payload[1], seq: pkt.SequenceNumber})
		}
		return
	}
	note := func(f []byte) {
		if len(f) == 3 {
			v.voice[mid][int(f[0])<<16|int(f[1])<<8|int(f[2])]++
		}
	}
	p := pkt.Payload
	if pkt.PayloadType != redPT {
		note(p)
		return
	}
	if len(p) >= 1 && p[0]&0x80 == 0 {
		note(p[1:])
		return
	}
	if len(p) >= 5 {
		n := int(p[2]&0x03)<<8 | int(p[3])
		if len(p) >= 5+n {
			note(p[5 : 5+n])
			note(p[5+n:])
		}
	}
}

// count says how many video packets of person who on layer have arrived in slot k.
func (v *viewer) count(k int, who, layer byte) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	n := 0
	for _, s := range v.video[k] {
		if s.who == who && (layer == 0 || s.layer == layer) {
			n++
		}
	}
	return n
}

func (v *viewer) videoCount(k int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.video[k])
}

func (v *viewer) voiceFrom(k int, who byte) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	n := 0
	for f := range v.voice[k] {
		if byte(f>>16) == who {
			n++
		}
	}
	return n
}

func (v *viewer) want(list ...wantEntry) int {
	if list == nil {
		list = []wantEntry{}
	}
	code, _, _ := v.s.post("/simulcast-want", v.s.token(v.room, v.name), map[string]any{"sub": v.id, "want": list})
	return code
}

// freshRoom gives each test its own room in the process-wide room set and closes it afterwards.
func freshRoom(t *testing.T) string {
	t.Helper()
	room := fmt.Sprintf("g%d", time.Now().UnixNano())
	t.Cleanup(func() { CloseRoom(room) })
	return room
}

func TestEachSlotCarriesThePersonInThatSeatAndMyOwnStaysEmpty(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1, "cleo": 2})
	s.publish(room, "anna", 'a', false)
	s.publish(room, "ben", 'b', false)
	s.publish(room, "cleo", 'c', false)
	v := s.watch(room, "anna")

	waitFor(t, "video and voice of both others", 15*time.Second, func() bool {
		return v.count(1, 'b', layerCode["q"]) > 20 && v.count(2, 'c', layerCode["q"]) > 20 && v.voiceFrom(1, 'b') > 40 && v.voiceFrom(2, 'c') > 40
	})
	// the slot entries have no connection or estimator of their own: the metrics must cope
	if out := rooms.collect().String(); !strings.Contains(out, "sfu_viewers_total") {
		t.Errorf("metrics: %q", out)
	}
	for k := 0; k < SlotCount; k++ {
		if k == 1 || k == 2 {
			continue
		}
		if v.videoCount(k) != 0 || len(v.voice[k]) != 0 {
			t.Errorf("slot %d carries something: nobody else is there, and my own slot stays empty", k)
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for mid, stream := range v.streamOf {
		if want := fmt.Sprintf("seat%d", mid%SlotCount); stream != want {
			t.Errorf("line %d is stream %q, want %q", mid, stream, want)
		}
	}
	for _, s := range v.video[1] {
		if s.who != 'b' {
			t.Fatalf("slot 1 carried somebody else: %c", s.who)
		}
	}
	if v.video[1][0].kind != 0 {
		t.Errorf("the first picture of a slot is a keyframe")
	}
	if v.badExt != 0 {
		t.Errorf("%d forwarded packets carried the publisher's header extensions", v.badExt)
	}
}

func TestTheWantListChoosesTheLayerAndHidingKeepsTheVoice(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1, "cleo": 2})
	s.publish(room, "ben", 'b', false)
	s.publish(room, "cleo", 'c', false)
	v := s.watch(room, "anna")
	waitFor(t, "the small layer of both", 15*time.Second, func() bool { return v.count(1, 'b', 1) > 5 && v.count(2, 'c', 1) > 5 })

	if code := v.want(wantEntry{Seat: 1, Tier: "full"}, wantEntry{Seat: 2, Tier: "hidden"}); code != 204 {
		t.Fatalf("want: %d", code)
	}
	waitFor(t, "the big layer in slot 1", 5*time.Second, func() bool { return v.count(1, 'b', 3) > 10 })
	hidden, voice := v.videoCount(2), v.voiceFrom(2, 'c')
	time.Sleep(time.Second)
	if v.videoCount(2) > hidden+2 {
		t.Errorf("a hidden seat still gets video: %d more packets", v.videoCount(2)-hidden)
	}
	if v.voiceFrom(2, 'c') < voice+20 {
		t.Errorf("a hidden seat must still be heard")
	}
	// shown again: starts on a keyframe
	before := v.videoCount(2)
	v.want(wantEntry{Seat: 2, Tier: "main"})
	waitFor(t, "the middle layer in slot 2", 5*time.Second, func() bool { return v.count(2, 'c', 2) > 5 })
	v.mu.Lock()
	first := v.video[2][before]
	v.mu.Unlock()
	if first.kind != 0 {
		t.Errorf("video resumes on a keyframe, got frame kind %d", first.kind)
	}
}

func TestASeatPassesToANewPersonCleanlyAndTheOldOneIsCutOff(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1})
	ben := s.publish(room, "ben", 'b', false)
	v := s.watch(room, "anna")
	waitFor(t, "ben in slot 1", 15*time.Second, func() bool { return v.count(1, 'b', 1) > 10 })

	// ben leaves and dave takes the seat
	SetSeats(room, 2, map[string]int{"anna": 0, "dave": 1})
	waitFor(t, "ben's uplink to close", 10*time.Second, func() bool {
		st := ben.pc.ConnectionState()
		return st != webrtc.PeerConnectionStateConnected
	})
	s.publish(room, "dave", 'd', false)
	waitFor(t, "dave in slot 1", 15*time.Second, func() bool { return v.count(1, 'd', 1) > 10 && v.voiceFrom(1, 'd') > 20 })

	v.mu.Lock()
	defer v.mu.Unlock()
	line := v.video[1]
	firstNew := -1
	for i, p := range line {
		if p.who == 'd' && firstNew < 0 {
			firstNew = i
		}
		if firstNew >= 0 && p.who == 'b' {
			t.Fatalf("a packet of the person who left arrived after the new one")
		}
	}
	if line[firstNew].kind != 0 {
		t.Errorf("the new person's picture starts on a keyframe")
	}
	if step := line[firstNew].seq - line[firstNew-1].seq; step != 1 {
		t.Errorf("the line's numbering continues across the change, step %d", step)
	}
}

func TestPaddingIsNotForwardedAndLeavesNoGap(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1})
	s.publish(room, "ben", 'b', true)
	v := s.watch(room, "anna")
	waitFor(t, "ben's video", 15*time.Second, func() bool { return v.count(1, 'b', 1) > 40 })
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.empty != 0 {
		t.Errorf("%d packets without payload were forwarded", v.empty)
	}
	gaps := 0
	for i := 1; i < len(v.video[1]); i++ {
		if v.video[1][i].seq-v.video[1][i-1].seq != 1 {
			gaps++
		}
	}
	if gaps > 1 {
		t.Errorf("%d gaps in the numbering: skipped padding must not look like loss", gaps)
	}
}

func TestOnlyASeatedPersonWithTheirOwnTicketGetsIn(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1})
	offer := offerOf(t, downlinkOffer(t))
	// annas ticket does not open ben's downlink, and a stranger's name has no seat
	if code, _, _ := s.post("/simulcast-down?room="+room+"&user=ben", s.token(room, "anna"), offer); code != 401 {
		t.Errorf("another person's name: %d", code)
	}
	if code, _, _ := s.post("/simulcast-down?room="+room+"&user=zed", s.token(room, "zed"), offer); code != 403 {
		t.Errorf("no seat: %d", code)
	}
	if code, _, _ := s.post("/simulcast-down?room=other&user=anna", s.token(room, "anna"), offer); code != 401 {
		t.Errorf("another room: %d", code)
	}
	if code, _, _ := s.post("/simulcast?room="+room+"&user=zed", s.token(room, "zed"), offer); code != 403 {
		t.Errorf("publishing without a seat: %d", code)
	}
	// the old way of watching names a publisher, not the person asking, so it is shut for a group room
	if code, _, _ := s.post("/simulcast-sub?room="+room+"&from=ben", s.token(room, "zed"), offer); code != 403 {
		t.Errorf("legacy viewer in a group room: %d", code)
	}
	if code, body, _ := s.post("/simulcast-down?room="+room+"&user=anna", s.token(room, "anna"),
		webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=recvonly\r\n"}); code != 400 {
		t.Errorf("a wrong offer shape: %d %s", code, body)
	}

	v := s.watch(room, "anna")
	if code, _, _ := s.post("/simulcast-want", s.token(room, "ben"), map[string]any{"sub": v.id, "want": []wantEntry{}}); code != 401 {
		t.Errorf("another person's downlink: %d", code)
	}
	for name, bad := range map[string]any{
		"seat":    []wantEntry{{Seat: 10, Tier: "main"}},
		"tier":    []wantEntry{{Seat: 1, Tier: "huge"}},
		"no list": nil,
	} {
		if code, _, _ := s.post("/simulcast-want", s.token(room, "anna"), map[string]any{"sub": v.id, "want": bad}); code != 400 {
			t.Errorf("bad %s: %d", name, code)
		}
	}
	codes := []int{}
	for i := 0; i < 7; i++ {
		codes = append(codes, v.want())
	}
	if codes[0] != 204 || codes[6] != 429 {
		t.Errorf("more than 5 want lists a second are refused: %v", codes)
	}
}

func TestALeaversDownlinkClosesAndALateOlderUpdateDoesNotBringThemBack(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 5, map[string]int{"anna": 0, "ben": 1})
	v := s.watch(room, "ben")
	SetSeats(room, 6, map[string]int{"anna": 0})
	waitFor(t, "ben's downlink to close", 10*time.Second, func() bool { return v.pc.ConnectionState() != webrtc.PeerConnectionStateConnected })
	SetSeats(room, 4, map[string]int{"anna": 0, "ben": 1}) // an older update, told late
	if code, _, _ := s.post("/simulcast-down?room="+room+"&user=ben", s.token(room, "ben"), offerOf(t, downlinkOffer(t))); code != 403 {
		t.Errorf("ben is out: %d", code)
	}
}

// T-SEC-02 and the end of a call: a ticket works for one name in one room, and only while that room is in use.
func TestAnOldTicketOpensNothingAfterTheGroupCallEnds(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1})
	offer := offerOf(t, downlinkOffer(t))
	if code, _, _ := s.post("/simulcast?room="+room+"&user=ben", s.token(room, "anna"), offer); code != 401 {
		t.Errorf("publishing as another name: %d", code)
	}
	ben := s.publish(room, "ben", 'b', false)
	v := s.watch(room, "anna")

	CloseRoom(room)
	for what, pc := range map[string]*webrtc.PeerConnection{"uplink": ben.pc, "downlink": v.pc} {
		pc := pc
		waitFor(t, "the "+what+" to close", 10*time.Second, func() bool { return pc.ConnectionState() != webrtc.PeerConnectionStateConnected })
	}
	SetSeats(room, 2, map[string]int{"anna": 0, "ben": 1}) // a change of the call told late
	for _, path := range []string{"/simulcast?room=" + room + "&user=ben", "/simulcast-down?room=" + room + "&user=anna", "/simulcast-sub?room=" + room + "&from=ben"} {
		name := "anna"
		if strings.HasPrefix(path, "/simulcast?") {
			name = "ben"
		}
		if code, _, _ := s.post(path, s.token(room, name), offer); code != 403 {
			t.Errorf("%s after the end: %d, want 403", path, code)
		}
	}
}

func TestTheOneToOneLimitDoesNotApplyToAGroupRoomAndSeatsDo(t *testing.T) {
	rs := newRooms()
	rs.max = 2
	rs.setSeats("grp", 1, map[string]int{"a": 0, "b": 1, "c": 2})
	for _, name := range []string{"a", "b", "c"} {
		if _, ok := rs.claim("grp", name); !ok {
			t.Errorf("%s has a seat", name)
		}
	}
	if _, ok := rs.claim("grp", "z"); ok {
		t.Error("z has no seat")
	}
	rs.setSeats("grp", 2, map[string]int{"a": 0, "b": 1})
	if _, ok := rs.claim("grp", "c"); ok {
		t.Error("c was removed")
	}
	rs.claim("two", "a")
	rs.claim("two", "b")
	if _, ok := rs.claim("two", "c"); ok {
		t.Error("a 1:1 room still takes two")
	}
}

// The offer can still be on its way when the person is removed: the connection it would make must not survive.
func TestAPersonRemovedWhileTheirOfferIsArrivingGetsNoUplink(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1})
	body, _ := json.Marshal(offerOf(t, downlinkOffer(t)))
	reader, writer := io.Pipe()
	req, _ := http.NewRequest("POST", s.url+"/simulcast?room="+room+"&user=ben", reader)
	req.Header.Set("Authorization", "Bearer "+s.token(room, "ben"))
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		resp.Body.Close()
		status <- resp.StatusCode
	}()
	if _, err := writer.Write(body[:10]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the publisher to be claimed", 5*time.Second, func() bool { return rooms.peek(room, "ben") != nil })
	SetSeats(room, 2, map[string]int{"anna": 0})
	writer.Write(body[10:])
	writer.Close()
	select {
	case code := <-status:
		if code != 403 {
			t.Fatalf("status %d, want 403", code)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no answer")
	}
}

// T-SPK-02 and T-ALLOC-03 over real connections.
func TestTheServerHearsWhoIsSpeakingAndSaysWhatToSend(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	var mu sync.Mutex
	var dominant, need string
	OnGroupEvents(func(r, d string, _ []string) {
		mu.Lock()
		defer mu.Unlock()
		if r == room {
			dominant = d
		}
	}, func(r, name string, layers []string) {
		mu.Lock()
		defer mu.Unlock()
		if r == room && name == "ben" {
			need = strings.Join(layers, "")
		}
	})
	t.Cleanup(func() { OnGroupEvents(nil, nil) })
	is := func(p *string, want string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return *p == want
		}
	}

	SetSeats(room, 1, map[string]int{"anna": 0, "ben": 1})
	ben := s.publish(room, "ben", 'b', false)
	waitFor(t, "everything while nobody watches", 5*time.Second, is(&need, "qhf"))
	v := s.watch(room, "anna")

	ben.level.Store(30)
	started := time.Now()
	waitFor(t, "ben to be the speaker", 3*time.Second, is(&dominant, "ben"))
	t.Logf("speaker named after %v", time.Since(started).Round(10*time.Millisecond))
	ben.level.Store(127)
	waitFor(t, "nobody to be the speaker", 5*time.Second, is(&dominant, ""))

	if code := v.want(wantEntry{Seat: 1, Tier: "grid"}); code != 204 {
		t.Fatalf("want: %d", code)
	}
	waitFor(t, "only the small picture to be asked for", 8*time.Second, is(&need, "q"))
	v.want(wantEntry{Seat: 1, Tier: "main"})
	waitFor(t, "the middle one too", 2*time.Second, is(&need, "qh"))
	v.want()
	waitFor(t, "nothing once nobody looks", 8*time.Second, is(&need, ""))
}
