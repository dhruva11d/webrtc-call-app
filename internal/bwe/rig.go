package bwe

import (
	"call-app/internal/red"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/webrtc/v4"

	"call-app/internal/netem"
	"call-app/internal/netpath"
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

// SetViewerPorts restricts viewer UDP ports to a range written like "50001-50100"; empty means any port.
func SetViewerPorts(spec string) error {
	if spec == "" {
		return nil
	}
	var lo, hi int
	if _, err := fmt.Sscanf(spec, "%d-%d", &lo, &hi); err != nil || lo < 1 || hi < lo || hi > 65535 {
		return fmt.Errorf("-viewer-udp-ports %q must look like 50001-50100", spec)
	}
	PortMin, PortMax = lo, hi
	log.Printf("media: viewers use udp ports %d-%d (up to %d viewers at once)", lo, hi, hi-lo+1)
	return nil
}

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

func NewRig() (*Rig, error) { return NewRigAt(bweInitial) }

// NewRigAt is NewRig with the estimate the connection starts from, in bits per second.
func NewRigAt(initial int) (*Rig, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	if err := red.Register(m); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	controller, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(estimatorOptions(initial)...)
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
	netpath.Configure(&se)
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

func estimatorOptions(initial int) []gcc.Option {
	return []gcc.Option{
		gcc.SendSideBWEInitialBitrate(initial),
		gcc.SendSideBWEMinBitrate(bweMin),
		gcc.SendSideBWEMaxBitrate(bweMax),
		// The sender already spaced these packets. The default pacer queues them here, where the estimator cannot see the delay.
		gcc.SendSideBWEPacer(gcc.NewNoOpPacer()),
	}
}
