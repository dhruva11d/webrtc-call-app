package bwe

import (
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtp"
)

// validate:allow M22 estimatorOptions, which this test is about, sets the pacer
// The default pacer lets about 200 packets a second through while the estimate is low, which is less than 720p plus audio.
func TestForwardedPacketsAreNotQueuedWhenTheEstimateIsLow(t *testing.T) {
	est, err := gcc.NewSendSideBWE(estimatorOptions(300_000)...)
	if err != nil {
		t.Fatal(err)
	}
	defer est.Close()

	sent := make(chan time.Time, 1000)
	w := est.AddStream(&interceptor.StreamInfo{SSRC: 1}, interceptor.RTPWriterFunc(
		func(_ *rtp.Header, p []byte, _ interceptor.Attributes) (int, error) {
			sent <- time.Now()
			return len(p), nil
		}))

	// 3 packets every 10 ms for 2 s: 300 packets a second, as when 720p is still being sent on a falling estimate.
	var handedOver []time.Time
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for i := range 600 {
		if i%3 == 0 {
			<-tick.C
		}
		handedOver = append(handedOver, time.Now())
		if _, err := w.Write(&rtp.Header{SSRC: 1, SequenceNumber: uint16(i)}, make([]byte, 600), interceptor.Attributes{}); err != nil {
			t.Fatal(err)
		}
	}

	var worst time.Duration
	deadline := time.After(10 * time.Second)
	for _, in := range handedOver {
		select {
		case out := <-sent:
			worst = max(worst, out.Sub(in))
		case <-deadline:
			t.Fatal("packets were still queued after 10 s")
		}
	}
	t.Logf("worst delay added by the server: %v", worst.Round(time.Millisecond))
	if worst > 200*time.Millisecond {
		t.Fatalf("the server held a packet for %v: delay builds up for as long as the estimate stays low", worst.Round(time.Millisecond))
	}
}
