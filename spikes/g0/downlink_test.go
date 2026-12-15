//go:build spike

// validate:allow M13 the spikes write synthetic packets: there is no real video to ask a keyframe for

package g0

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const slotCount = 10

// slotWriter feeds one downlink slot. The source can change while the call runs, as when one person leaves a
// seat and another takes it; the sequence and timestamp keep counting so the receiver sees one stream.
type slotWriter struct {
	track   *webrtc.TrackLocalStaticRTP
	source  atomic.Int32
	seq     uint16
	ts      uint32
	step    uint32
	every   time.Duration
	perTick int
}

func (w *slotWriter) run(stop <-chan struct{}) {
	tick := time.NewTicker(w.every)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			w.ts += w.step
			for i := 0; i < w.perTick; i++ {
				w.seq++
				w.track.WriteRTP(&rtp.Packet{
					Header:  rtp.Header{Version: 2, SequenceNumber: w.seq, Timestamp: w.ts, Marker: i == w.perTick-1},
					Payload: []byte{byte(w.source.Load()), byte(i), 1, 2, 3, 4, 5, 6},
				})
			}
		}
	}
}

type slotLog struct {
	mu      sync.Mutex
	sources map[string]map[int]int
	first   map[string]time.Time
}

func (l *slotLog) add(mid string, source int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sources[mid] == nil {
		l.sources[mid] = map[int]int{}
		l.first[mid] = time.Now()
	}
	l.sources[mid][source]++
}

func (l *slotLog) count(mid string, source int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sources[mid][source]
}

func midOf(pc *webrtc.PeerConnection, recv *webrtc.RTPReceiver) string {
	for _, tr := range pc.GetTransceivers() {
		if tr.Receiver() == recv {
			return tr.Mid()
		}
	}
	return ""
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

// G0-a: one connection can carry ten audio and ten video lines, the server fills each line from a fixed track, and a
// line can change its source without any new offer. Slot k is audio mid k, video mid 10+k.
func TestG0aTenSlotDownlink(t *testing.T) {
	goroutinesBefore := runtime.NumGoroutine()
	client := newPC(t, newAPI(t, nil))
	server := newPC(t, newAPI(t, nil))

	var negotiationsNeeded atomic.Int32
	client.OnNegotiationNeeded(func() { negotiationsNeeded.Add(1) })
	server.OnNegotiationNeeded(func() { negotiationsNeeded.Add(1) })

	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
		for i := 0; i < slotCount; i++ {
			if _, err := client.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				t.Fatal(err)
			}
		}
	}

	log := &slotLog{sources: map[string]map[int]int{}, first: map[string]time.Time{}}
	var tracksOpened atomic.Int32
	streamOfMid := map[string]string{}
	var streamMu sync.Mutex
	client.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		tracksOpened.Add(1)
		mid := midOf(client, recv)
		streamMu.Lock()
		streamOfMid[mid] = remote.StreamID()
		streamMu.Unlock()
		for {
			pkt, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			log.add(mid, int(pkt.Payload[0]))
		}
	})

	writers := map[string]*slotWriter{}
	opus := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}
	vp8 := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	attach := func() {
		for i := 0; i < slotCount; i++ {
			a, err := webrtc.NewTrackLocalStaticRTP(opus, "audio", fmt.Sprintf("seat%d", i))
			if err != nil {
				t.Fatal(err)
			}
			sender, err := server.AddTrack(a)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for {
					if _, _, e := sender.ReadRTCP(); e != nil {
						return
					}
				}
			}()
			w := &slotWriter{track: a, step: 960, every: 20 * time.Millisecond, perTick: 1}
			w.source.Store(int32(i))
			writers[fmt.Sprint(i)] = w
		}
		for i := 0; i < slotCount; i++ {
			v, err := webrtc.NewTrackLocalStaticRTP(vp8, "video", fmt.Sprintf("seat%d", i))
			if err != nil {
				t.Fatal(err)
			}
			sender, err := server.AddTrack(v)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for {
					if _, _, e := sender.ReadRTCP(); e != nil {
						return
					}
				}
			}()
			w := &slotWriter{track: v, step: 3000, every: 33 * time.Millisecond, perTick: 3}
			w.source.Store(int32(50 + i))
			writers[fmt.Sprint(slotCount+i)] = w
		}
	}

	negotiationStart := time.Now()
	offer, answer := exchange(t, client, server, attach)
	negotiated := time.Since(negotiationStart)
	t.Logf("offer %d bytes, answer %d bytes, negotiated in %v (includes ICE gathering)", len(offer.SDP), len(answer.SDP), negotiated.Round(time.Millisecond))

	if n := strings.Count(answer.SDP, "m=audio"); n != slotCount {
		t.Fatalf("answer has %d audio lines, want %d", n, slotCount)
	}
	if n := strings.Count(answer.SDP, "m=video"); n != slotCount {
		t.Fatalf("answer has %d video lines, want %d", n, slotCount)
	}
	if n := strings.Count(answer.SDP, "a=sendonly"); n != 2*slotCount {
		t.Fatalf("answer has %d sendonly lines, want %d (every line must be server-to-client)", n, 2*slotCount)
	}
	for i, tr := range server.GetTransceivers() {
		if tr.Mid() != fmt.Sprint(i) {
			t.Fatalf("server line %d has mid %q, want %q", i, tr.Mid(), fmt.Sprint(i))
		}
		if tr.Sender() == nil || tr.Sender().Track() == nil {
			t.Fatalf("server line %d has no track attached", i)
		}
		wantKind := webrtc.RTPCodecTypeAudio
		if i >= slotCount {
			wantKind = webrtc.RTPCodecTypeVideo
		}
		if tr.Kind() != wantKind || tr.Sender().Track().StreamID() != fmt.Sprintf("seat%d", i%slotCount) {
			t.Fatalf("server line %d is %s carrying %q: lines are not in slot order", i, tr.Kind(), tr.Sender().Track().StreamID())
		}
	}
	needsAfterNegotiation := negotiationsNeeded.Load()

	took := connected(t, client, server)
	t.Logf("both sides connected %v after the answer", took.Round(time.Millisecond))

	stop := make(chan struct{})
	var stopOnce sync.Once
	stopWriters := func() { stopOnce.Do(func() { close(stop) }) }
	t.Cleanup(stopWriters)
	startWriting := time.Now()
	for _, w := range writers {
		go w.run(stop)
	}

	waitFor(t, "every line to carry 25 packets of its own source", 15*time.Second, func() bool {
		for i := 0; i < 2*slotCount; i++ {
			want := i
			if i >= slotCount {
				want = 50 + (i - slotCount)
			}
			if log.count(fmt.Sprint(i), want) < 25 {
				return false
			}
		}
		return true
	})
	var earliest, latest time.Duration
	for i := 0; i < 2*slotCount; i++ {
		d := log.first[fmt.Sprint(i)].Sub(startWriting)
		if i == 0 || d < earliest {
			earliest = d
		}
		if d > latest {
			latest = d
		}
	}
	t.Logf("first packet on a line: earliest %v, latest %v after the server began writing", earliest.Round(time.Millisecond), latest.Round(time.Millisecond))
	log.mu.Lock()
	for mid, seen := range log.sources {
		if len(seen) != 1 {
			t.Errorf("line %s received several sources before any switch: %v (lines are mixed up)", mid, seen)
		}
	}
	log.mu.Unlock()
	streamMu.Lock()
	for i := 0; i < 2*slotCount; i++ {
		if got, want := streamOfMid[fmt.Sprint(i)], fmt.Sprintf("seat%d", i%slotCount); got != want {
			t.Errorf("line %d: the track's stream id is %q, want %q", i, got, want)
		}
	}
	streamMu.Unlock()
	t.Logf("tracks opened on the client: %d (want %d)", tracksOpened.Load(), 2*slotCount)

	// A different person takes seat 3: the line keeps its track and only the source behind it changes.
	writers["3"].source.Store(98)
	writers[fmt.Sprint(slotCount+3)].source.Store(99)
	waitFor(t, "seat 3 to show the new person on audio and video without a new offer", 5*time.Second, func() bool {
		return log.count("3", 98) >= 10 && log.count(fmt.Sprint(slotCount+3), 99) >= 10
	})
	if n := tracksOpened.Load(); n != 2*slotCount {
		t.Errorf("a source change opened %d tracks in total, want %d (no new tracks)", n, 2*slotCount)
	}
	if n := negotiationsNeeded.Load(); n != needsAfterNegotiation {
		t.Errorf("a source change asked for a new negotiation (%d -> %d)", needsAfterNegotiation, n)
	}
	if client.SignalingState() != webrtc.SignalingStateStable || server.SignalingState() != webrtc.SignalingStateStable {
		t.Errorf("signaling is not stable: client %s, server %s", client.SignalingState(), server.SignalingState())
	}

	stopWriters()
	client.Close()
	server.Close()
	time.Sleep(500 * time.Millisecond)
	t.Logf("goroutines: %d before, %d after closing both connections", goroutinesBefore, runtime.NumGoroutine())
}
