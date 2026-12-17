// Command groupload puts N headless people into one group call on the lab media server (cmd/sfu) and reports what that
// costs the server: CPU and memory of its process, loss and the delay it adds. It needs no database and no accounts.
//
//	go build -o sfu.exe ./cmd/sfu && go run ./tools/groupload -server ./sfu.exe -people 10 -for 60s
//
// validate:allow M06 each connection makes exactly one offer
// validate:allow M05 a connection that does not come up ends the run with an error
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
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
	"call-app/internal/rtc"
)

const slots = 10

type layer struct {
	rid            string
	code           byte
	packets, bytes int // per frame, at 25 frames a second
}

var allLayers = []layer{
	{"q", 1, 1, 750},  // 150 kbps
	{"h", 2, 3, 830},  // 500 kbps
	{"f", 3, 7, 1070}, // 1500 kbps
}

type counters struct {
	sentBytes, sentPackets  atomic.Int64
	gotBytes, gotPackets    atomic.Int64
	videoPackets, videoLost atomic.Int64
	voicePackets            atomic.Int64
	delay                   [2001]atomic.Int64 // milliseconds; the last bucket is "2 s or more"
}

func (c *counters) reset() {
	for _, v := range []*atomic.Int64{&c.sentBytes, &c.sentPackets, &c.gotBytes, &c.gotPackets, &c.videoPackets, &c.videoLost, &c.voicePackets} {
		v.Store(0)
	}
	for i := range c.delay {
		c.delay[i].Store(0)
	}
}

func (c *counters) percentile(p float64) int {
	var total int64
	for i := range c.delay {
		total += c.delay[i].Load()
	}
	var seen int64
	for i := range c.delay {
		seen += c.delay[i].Load()
		if total > 0 && float64(seen) >= p*float64(total) {
			return i
		}
	}
	return 0
}

type person struct {
	seat      int
	name      string
	pub, down *webrtc.PeerConnection
	stop      chan struct{}
	talking   atomic.Bool
}

func (p *person) leave() {
	close(p.stop)
	p.pub.Close()
	p.down.Close()
}

type run struct {
	base   string
	room   string
	api    *webrtc.API
	layers []layer
	dtx    bool
	people int
	c      counters
}

func newAPI() (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	if err := red.Register(m); err != nil {
		return nil, err
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: rtc.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), nil
}

func (r *run) post(path string, query url.Values, body any) ([]byte, http.Header, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	resp, err := http.Post(r.base+path+"?"+query.Encode(), "application/json", bytes.NewReader(b))
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, nil, fmt.Errorf("%s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, resp.Header, nil
}

func (r *run) connect(pc *webrtc.PeerConnection, path, name string) (http.Header, error) {
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return nil, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return nil, err
	}
	<-gathered
	body, header, err := r.post(path, url.Values{"room": {r.room}, "user": {name}}, pc.LocalDescription())
	if err != nil {
		return nil, err
	}
	var answer webrtc.SessionDescription
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, err
	}
	if err := pc.SetRemoteDescription(answer); err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(30 * time.Second); pc.ConnectionState() != webrtc.PeerConnectionStateConnected; {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s for %s did not connect in 30 s", path, name)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return header, nil
}

func (r *run) join(seat int) (*person, error) {
	p := &person{seat: seat, name: fmt.Sprintf("p%d", seat), stop: make(chan struct{})}
	var err error
	if p.pub, err = r.api.NewPeerConnection(webrtc.Configuration{}); err != nil {
		return nil, err
	}
	voice, err := webrtc.NewTrackLocalStaticRTP(red.Capability, "audio", "pub")
	if err != nil {
		return nil, err
	}
	voiceSender, err := p.pub.AddTrack(voice)
	if err != nil {
		return nil, err
	}
	vp8 := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	tracks := make([]*webrtc.TrackLocalStaticRTP, len(r.layers))
	var sender *webrtc.RTPSender
	for i, l := range r.layers {
		if tracks[i], err = webrtc.NewTrackLocalStaticRTP(vp8, "video", "pub", webrtc.WithRTPStreamID(l.rid)); err != nil {
			return nil, err
		}
		if sender == nil {
			sender, err = p.pub.AddTrack(tracks[i])
		} else {
			err = sender.AddEncoding(tracks[i])
		}
		if err != nil {
			return nil, err
		}
	}
	if _, err := r.connect(p.pub, "/simulcast", p.name); err != nil {
		return nil, err
	}
	go r.send(p, voice, voiceSender, sender, tracks)

	if p.down, err = r.api.NewPeerConnection(webrtc.Configuration{}); err != nil {
		return nil, err
	}
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
		for i := 0; i < slots; i++ {
			if _, err := p.down.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				return nil, err
			}
		}
	}
	p.down.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { r.receive(t) })
	header, err := r.connect(p.down, "/simulcast-down", p.name)
	if err != nil {
		return nil, err
	}
	// Like the main screen of the apps: three pictures, the rest hidden.
	type entry struct {
		Seat   int    `json:"seat"`
		Tier   string `json:"tier"`
		Pinned bool   `json:"pinned"`
	}
	var want []entry
	for k := 0; k < slots; k++ {
		tier := "hidden"
		if ahead := (k - seat + r.people) % r.people; k < r.people && ahead >= 1 && ahead <= 3 {
			tier = "main"
		}
		want = append(want, entry{Seat: k, Tier: tier})
	}
	if _, _, err := r.post("/simulcast-want", nil, map[string]any{"sub": header.Get("X-Sub-Id"), "want": want}); err != nil {
		return nil, err
	}
	return p, nil
}

func (r *run) send(p *person, voice *webrtc.TrackLocalStaticRTP, voiceSender, sender *webrtc.RTPSender, tracks []*webrtc.TrackLocalStaticRTP) {
	var levelExt, midExt, ridExt uint8
	for _, e := range voiceSender.GetParameters().HeaderExtensions {
		if e.URI == rtc.AudioLevelURI {
			levelExt = uint8(e.ID)
		}
	}
	for _, e := range sender.GetParameters().HeaderExtensions {
		switch e.URI {
		case "urn:ietf:params:rtp-hdrext:sdes:mid":
			midExt = uint8(e.ID)
		case "urn:ietf:params:rtp-hdrext:sdes:rtp-stream-id":
			ridExt = uint8(e.ID)
		}
	}
	mid := ""
	for _, tr := range p.pub.GetTransceivers() {
		if tr.Sender() == sender {
			mid = tr.Mid()
		}
	}
	// A PictureLossIndication is answered with a keyframe, as a real encoder does.
	keyWanted := make([]atomic.Bool, len(r.layers))
	for i, l := range r.layers {
		go func() {
			for {
				packets, _, err := sender.ReadSimulcastRTCP(l.rid)
				if err != nil {
					return
				}
				for _, pkt := range packets {
					if _, ok := pkt.(*rtcp.PictureLossIndication); ok {
						keyWanted[i].Store(true)
					}
				}
			}
		}()
	}

	seq := make([]uint16, len(r.layers))
	var voiceSeq, frame uint16
	previous := []byte{0}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-p.stop:
			return
		case <-tick.C:
		}
		frame++
		talking := p.talking.Load()
		if talking || !r.dtx || n%10 == 0 {
			size, level := 40, byte(127)
			if talking {
				size, level = 100, 0x80|20
			} else if r.dtx {
				size = 10
			}
			current := make([]byte, size)
			header := []byte{0x80 | 111, 960 >> 6, (960 & 0x3f) << 2, byte(len(previous)), 111}
			voiceSeq++
			pkt := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: voiceSeq, Timestamp: uint32(frame) * 960}, Payload: append(append(header, previous...), current...)}
			if levelExt != 0 {
				_ = pkt.SetExtension(levelExt, []byte{level})
			}
			if voice.WriteRTP(pkt) == nil {
				r.c.sentPackets.Add(1)
				r.c.sentBytes.Add(int64(len(pkt.Payload) + 12))
			}
			previous = current
		}
		if n%2 != 0 {
			continue
		}
		for i, l := range r.layers {
			key := (n/2)%50 == 0 || keyWanted[i].Swap(false)
			for k := 0; k < l.packets; k++ {
				payload := make([]byte, l.bytes)
				if k == 0 {
					payload[0] = 0x10
				}
				if !key {
					payload[1] = 1
				}
				payload[2], payload[3] = byte(p.seat), l.code
				binary.BigEndian.PutUint64(payload[4:], uint64(time.Now().UnixNano()))
				seq[i]++
				pkt := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq[i], Timestamp: uint32(n) * 1800, Marker: k == l.packets-1}, Payload: payload}
				_ = pkt.SetExtension(midExt, []byte(mid))
				_ = pkt.SetExtension(ridExt, []byte(l.rid))
				if tracks[i].WriteRTP(pkt) == nil {
					r.c.sentPackets.Add(1)
					r.c.sentBytes.Add(int64(len(payload) + 12))
				}
			}
		}
	}
}

func (r *run) receive(t *webrtc.TrackRemote) {
	video := t.Kind() == webrtc.RTPCodecTypeVideo
	var last uint16
	started := false
	for {
		pkt, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		r.c.gotPackets.Add(1)
		r.c.gotBytes.Add(int64(len(pkt.Payload) + 12))
		if !video {
			r.c.voicePackets.Add(1)
			continue
		}
		r.c.videoPackets.Add(1)
		if started {
			switch gap := pkt.SequenceNumber - last; {
			case gap == 0:
				continue
			case gap < 0x8000:
				r.c.videoLost.Add(int64(gap) - 1)
				last = pkt.SequenceNumber
			default: // a late or resent packet fills a gap counted before
				r.c.videoLost.Add(-1)
			}
		} else {
			started, last = true, pkt.SequenceNumber
		}
		if len(pkt.Payload) >= 12 {
			ms := (time.Now().UnixNano() - int64(binary.BigEndian.Uint64(pkt.Payload[4:]))) / 1e6
			if ms >= 0 {
				r.c.delay[min(ms, 2000)].Add(1)
			}
		}
	}
}

// gauges reads goroutines and live heap from a server built with net/http/pprof, whose address is in GROUPLOAD_PPROF.
func gauges(when string) error {
	base := os.Getenv("GROUPLOAD_PPROF")
	if base == "" {
		return nil
	}
	read := func(path, after string) (string, error) {
		resp, err := http.Get(base + path)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", err
		}
		_, rest, found := strings.Cut(string(body), after)
		if !found {
			return "", fmt.Errorf("%s has no %q", path, after)
		}
		value, _, _ := strings.Cut(rest, "\n")
		return value, nil
	}
	// Twice: what sits in a sync.Pool survives one collection.
	if _, err := read("/debug/pprof/heap?gc=1&debug=1", "# HeapAlloc = "); err != nil {
		return err
	}
	heap, err := read("/debug/pprof/heap?gc=1&debug=1", "# HeapAlloc = ")
	if err != nil {
		return err
	}
	goroutines, err := read("/debug/pprof/goroutine?debug=1", "goroutine profile: total ")
	if err != nil {
		return err
	}
	bytes, err := strconv.ParseFloat(heap, 64)
	if err != nil {
		return err
	}
	fmt.Printf("%-28s %s goroutines, %.1f MB live heap\n", when, goroutines, bytes/(1<<20))
	return nil
}

func startServer(path string) (base string, pid int, stop func(), err error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", 0, nil, err
	}
	addr := l.Addr().String()
	l.Close()
	cmd := exec.Command(path, "-addr", addr)
	var logFile *os.File
	if keep := os.Getenv("GROUPLOAD_SERVER_LOG"); keep != "" {
		logFile, err = os.Create(keep)
	} else {
		logFile, err = os.CreateTemp("", "groupload-sfu-*.log")
	}
	if err != nil {
		return "", 0, nil, err
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SFU_ROOM_SECRET=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	if err := cmd.Start(); err != nil {
		return "", 0, nil, err
	}
	stop = func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		logFile.Close()
		if os.Getenv("GROUPLOAD_SERVER_LOG") == "" {
			os.Remove(logFile.Name())
		}
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		conn, err := net.Dial("tcp", addr)
		if err == nil {
			conn.Close()
			return "http://" + addr, cmd.Process.Pid, stop, nil
		}
		if time.Now().After(deadline) {
			stop()
			return "", 0, nil, errors.New("the media server did not start listening in 10 s")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func main() {
	server := flag.String("server", "", "path of a built cmd/sfu; it is started on a free port and stopped at the end")
	people := flag.Int("people", 10, "people in the call, 2 to 10")
	length := flag.Duration("for", time.Minute, "how long to measure, after a 10 s warm-up")
	rids := flag.String("layers", "q,h,f", "layers every person sends; q,h is what layer gating usually leaves")
	dtx := flag.Bool("dtx", false, "silent people send 5 voice packets a second instead of 50")
	churn := flag.Duration("churn", 0, "if set, one person leaves and comes back this often")
	flag.Parse()
	if *server == "" || *people < 2 || *people > slots {
		flag.Usage()
		os.Exit(2)
	}
	if err := measure(*server, *people, *length, *rids, *dtx, *churn); err != nil {
		log.Fatal(err)
	}
}

func measure(server string, people int, length time.Duration, rids string, dtx bool, churn time.Duration) error {
	base, pid, stop, err := startServer(server)
	if err != nil {
		return err
	}
	defer stop()
	api, err := newAPI()
	if err != nil {
		return err
	}
	r := &run{base: base, room: "load", api: api, dtx: dtx, people: people}
	for _, l := range allLayers {
		if strings.Contains(","+rids+",", ","+l.rid+",") {
			r.layers = append(r.layers, l)
		}
	}
	if len(r.layers) == 0 {
		return errors.New("-layers names none of q, h, f")
	}
	seats := map[string]int{}
	for i := 0; i < people; i++ {
		seats[fmt.Sprintf("p%d", i)] = i
	}
	if _, _, err := r.post("/simulcast-seats", url.Values{"room": {r.room}}, seats); err != nil {
		return err
	}
	_, idleMB, err := usage(pid)
	if err != nil {
		return err
	}

	if err := gauges("before anyone joined:"); err != nil {
		return err
	}

	var mu sync.Mutex
	call := make([]*person, people)
	for i := range call {
		if call[i], err = r.join(i); err != nil {
			return err
		}
	}
	fmt.Printf("%d people in, warming up\n", people)

	done := make(chan struct{})
	go func() { // three people talk at a time, four seconds a turn
		for turn := 0; ; turn++ {
			mu.Lock()
			for i, p := range call {
				p.talking.Store((i-turn*3%people+people)%people < min(3, people))
			}
			mu.Unlock()
			select {
			case <-done:
				return
			case <-time.After(4 * time.Second):
			}
		}
	}()
	defer close(done)

	time.Sleep(10 * time.Second)
	r.c.reset()
	cpuStart, _, err := usage(pid)
	if err != nil {
		return err
	}
	started, lastCPU, lastAt := time.Now(), cpuStart, time.Now()
	var peakMB, worstCPU float64
	nextChurn, churned := churn, 0
	nextLine := time.Minute
	for time.Since(started) < length {
		time.Sleep(5 * time.Second)
		cpu, mb, err := usage(pid)
		if err != nil {
			return fmt.Errorf("the media server stopped answering: %w", err)
		}
		now := time.Now()
		worstCPU = max(worstCPU, 100*(cpu-lastCPU).Seconds()/now.Sub(lastAt).Seconds())
		peakMB, lastCPU, lastAt = max(peakMB, mb), cpu, now
		if time.Since(started) >= nextLine {
			fmt.Printf("  after %2.0f min: %3.0f MB\n", nextLine.Minutes(), mb)
			nextLine += time.Minute
		}
		if churn > 0 && time.Since(started) >= nextChurn {
			seat := churned % people
			mu.Lock()
			call[seat].leave()
			mu.Unlock()
			time.Sleep(2 * time.Second)
			p, err := r.join(seat)
			if err != nil {
				return fmt.Errorf("rejoin %d: %w", churned+1, err)
			}
			mu.Lock()
			call[seat] = p
			mu.Unlock()
			churned++
			nextChurn += churn
		}
	}
	secs := time.Since(started).Seconds()
	cpuEnd, endMB, err := usage(pid)
	if err != nil {
		return err
	}
	in, out := float64(r.c.sentBytes.Load())*8/secs/1e6, float64(r.c.gotBytes.Load())*8/secs/1e6
	inPPS, outPPS := float64(r.c.sentPackets.Load())/secs, float64(r.c.gotPackets.Load())/secs
	lost, got := r.c.videoLost.Load(), r.c.videoPackets.Load()
	p50, p95, p99 := r.c.percentile(0.50), r.c.percentile(0.95), r.c.percentile(0.99)
	voice := r.c.voicePackets.Load()

	core := 100 * (cpuEnd - cpuStart).Seconds() / secs
	fmt.Printf("\npeople %d, layers %s, silence suppression %v, measured %.0f s on %d cores\n", people, rids, dtx, secs, runtime.NumCPU())
	fmt.Printf("server CPU      %.0f%% of one core (worst 5 s: %.0f%%), %.1f%% of this machine\n", core, worstCPU, core/float64(runtime.NumCPU()))
	fmt.Printf("server memory   idle %.0f MB, peak %.0f MB, end %.0f MB\n", idleMB, max(peakMB, endMB), endMB)
	fmt.Printf("traffic         in %.1f Mbps (%.0f packets/s), out %.1f Mbps (%.0f packets/s)\n", in, inPPS, out, outPPS)
	fmt.Printf("received        %.0f video and %.0f voice packets/s\n", float64(got)/secs, float64(voice)/secs)
	fmt.Printf("video lost      %d of %d (%.3f%%)\n", max(lost, 0), got, 100*float64(max(lost, 0))/float64(max(got, 1)))
	fmt.Printf("forwarding      p50 %d ms, p95 %d ms, p99 %d ms (includes this program's own scheduling)\n", p50, p95, p99)
	if churn > 0 {
		mu.Lock()
		for _, p := range call {
			p.leave()
		}
		mu.Unlock()
		time.Sleep(60 * time.Second)
		if err := gauges("60 s after everyone left:"); err != nil {
			return err
		}
		_, afterMB, err := usage(pid)
		if err != nil {
			return err
		}
		fmt.Printf("churn           %d leave-and-rejoin, memory 60 s after everyone left: %.0f MB\n", churned, afterMB)
	}
	return nil
}
