package rtc

import (
	"call-app/internal/netpath"
	"call-app/internal/red"
	"fmt"
	"log"
	"net"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
)

// AudioLevelURI is the header extension of RFC 6464.
const AudioLevelURI = "urn:ietf:params:rtp-hdrext:ssrc-audio-level"

// Options pin the media path for a server behind a firewall. Zero values keep the lab default
// (random UDP ports, host addresses only).
type Options struct {
	UDPPort  int    // one UDP port shared by all connections; open exactly this port in the firewall
	PublicIP string // address browsers should send media to, when the machine sits behind NAT
}

func (o Options) Validate() error {
	if o.UDPPort < 0 || o.UDPPort > 65535 {
		return fmt.Errorf("udp port %d out of range", o.UDPPort)
	}
	if o.PublicIP != "" && net.ParseIP(o.PublicIP) == nil {
		return fmt.Errorf("public ip %q is not an IP address", o.PublicIP)
	}
	if o.PublicIP != "" && o.UDPPort == 0 {
		return fmt.Errorf("a public ip needs a fixed udp port, otherwise the firewall cannot be opened for it")
	}
	return nil
}

func NewAPI(opts Options) *webrtc.API {
	if err := opts.Validate(); err != nil {
		log.Fatal(err)
	}
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		log.Fatal(err)
	}
	if err := red.Register(m); err != nil {
		log.Fatal(err)
	}
	// The loudness of each voice packet, which is how the server tells who is speaking in a group call.
	level := webrtc.RTPHeaderExtensionCapability{URI: AudioLevelURI}
	if err := m.RegisterHeaderExtension(level, webrtc.RTPCodecTypeAudio); err != nil {
		log.Fatal(err)
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		log.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	if opts.UDPPort != 0 {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: opts.UDPPort})
		if err != nil {
			log.Fatalf("cannot listen on udp port %d: %v", opts.UDPPort, err)
		}
		se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, conn))
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		log.Printf("media: all connections share udp port %d", opts.UDPPort)
	}
	netpath.Configure(&se)
	if opts.PublicIP != "" {
		se.SetNAT1To1IPs([]string{opts.PublicIP}, webrtc.ICECandidateTypeHost)
		log.Printf("media: advertising public ip %s", opts.PublicIP)
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
}
