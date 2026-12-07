package bwe

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/webrtc/v4"

	"call-app/internal/netem"
)

const (
	bweInitial = 500_000
	bweMin     = 100_000
	bweMax     = 30_000_000
)

type Rig struct {
	API       *webrtc.API
	Estimator <-chan cc.BandwidthEstimator
	Shaper    *netem.ShapedConn
	Mux       ice.UDPMux
}

// PortMin and PortMax limit the UDP ports viewers use, so a firewall can allow exactly that range.
// Zero means any free port.
var PortMin, PortMax int

// PublicIP, when set, is the address advertised to viewers behind NAT (a cloud VM).
var PublicIP string

// ListenUDP opens one viewer socket inside the configured range, or on any free port.
func ListenUDP() (net.PacketConn, error) {
	if PortMin == 0 {
		return net.ListenPacket("udp4", "0.0.0.0:0")
	}
	var last error
	for p := PortMin; p <= PortMax; p++ {
		c, err := net.ListenPacket("udp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(p)))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, fmt.Errorf("no free viewer UDP port in %d-%d (each viewer uses one): %w", PortMin, PortMax, last)
}

func NewRig() (*Rig, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	controller, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(
			gcc.SendSideBWEInitialBitrate(bweInitial),
			gcc.SendSideBWEMinBitrate(bweMin),
			gcc.SendSideBWEMaxBitrate(bweMax),
		)
	})
	if err != nil {
		return nil, err
	}
	ch := make(chan cc.BandwidthEstimator, 1)
	controller.OnNewPeerConnection(func(_ string, e cc.BandwidthEstimator) {
		select {
		case ch <- e:
		default:
		}
	})
	ir.Add(controller)
	if err := webrtc.ConfigureTWCCHeaderExtensionSender(m, ir); err != nil {
		return nil, err
	}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}
	raw, err := ListenUDP()
	if err != nil {
		return nil, err
	}
	shaper := netem.NewShapedConn(raw)
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: shaper})
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(mux)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	if PublicIP != "" {
		se.SetNAT1To1IPs([]string{PublicIP}, webrtc.ICECandidateTypeHost)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
	return &Rig{API: api, Estimator: ch, Shaper: shaper, Mux: mux}, nil
}

func TakeEstimator(ch <-chan cc.BandwidthEstimator) (cc.BandwidthEstimator, error) {
	select {
	case e := <-ch:
		return e, nil
	case <-time.After(time.Second):
		return nil, errors.New("bandwidth estimator was not created")
	}
}
