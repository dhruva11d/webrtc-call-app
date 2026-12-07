package simulcast

import (
	"net"
	"sync/atomic"
	"testing"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
)

type countingEstimator struct{ closes atomic.Int32 }

func (c *countingEstimator) AddStream(_ *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	return w
}
func (c *countingEstimator) WriteRTCP([]rtcp.Packet, interceptor.Attributes) error { return nil }
func (c *countingEstimator) GetTargetBitrate() int                                 { return 0 }
func (c *countingEstimator) OnTargetBitrateChange(func(int))                       {}
func (c *countingEstimator) GetStats() map[string]any                              { return nil }
func (c *countingEstimator) Close() error                                          { c.closes.Add(1); return nil }

func TestStopLeavesEstimatorToThePeerConnection(t *testing.T) {
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	est := &countingEstimator{}
	s := &simSub{est: est, mux: ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: raw}), done: make(chan struct{})}

	s.stop()
	s.stop()

	if n := est.closes.Load(); n != 0 {
		t.Fatalf("the PeerConnection closes its own estimator; stop closed it %d times, which panics when both run", n)
	}
	select {
	case <-s.done:
	default:
		t.Fatal("stop must signal the log loop to end")
	}
}
