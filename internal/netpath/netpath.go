// Package netpath is how media reaches a network that blocks UDP: one TCP port beside it, off unless it is opened
// (docs/group-call/17_NETWORK_REACH.md).
package netpath

import (
	"log"
	"net"
	"sync"
	"sync/atomic"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// TCPShare is how much of a TCP viewer's estimate is used: TCP waits for every lost packet, so a full line queues.
const TCPShare = 0.6

const (
	defaultMost = 10
	// What may wait for one slow person before packets are dropped: about two seconds of a small picture and the voices.
	writeBuffer = 512 << 10
)

var (
	mu     sync.Mutex
	mux    ice.TCPMux
	most   = defaultMost
	people = map[string]map[*webrtc.PeerConnection]bool{} // who is on TCP, with their connections

	overUDP, overTCP atomic.Uint64
)

// Listen opens the TCP media port; 0 leaves TCP off. limit is the most people on it at once, 0 for the default.
func Listen(port, limit int) error {
	if port == 0 {
		return nil
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: port})
	if err != nil {
		return err
	}
	Serve(ln, limit)
	log.Printf("media: also on tcp port %d, for at most %d people at once", port, most)
	return nil
}

// Serve uses ln as the TCP media port.
func Serve(ln net.Listener, limit int) {
	mu.Lock()
	defer mu.Unlock()
	mux = ice.NewTCPMuxDefault(ice.TCPMuxParams{Listener: ln, ReadBufferSize: 32, WriteBufferSize: writeBuffer})
	most = defaultMost
	if limit > 0 {
		most = limit
	}
}

// Close turns TCP off again.
func Close() {
	mu.Lock()
	m := mux
	mux = nil
	clear(people)
	mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// Configure lets a server connection also be reached over TCP, when the port is open.
func Configure(se *webrtc.SettingEngine) {
	mu.Lock()
	defer mu.Unlock()
	if mux == nil {
		return
	}
	se.SetICETCPMux(mux)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeTCP4})
}

// Watch follows which way pc's media goes, and closes pc when it would be one TCP person too many. person is one
// person in one room, and "" is not counted. changed may be nil. Call it before the offer is applied.
func Watch(pc *webrtc.PeerConnection, person string, changed func(tcp bool)) {
	var first sync.Once
	pc.SCTP().Transport().ICETransport().OnSelectedCandidatePairChange(func(p *webrtc.ICECandidatePair) {
		if p == nil || p.Local == nil {
			return
		}
		tcp := p.Local.Protocol == webrtc.ICEProtocolTCP
		if tcp && person != "" && !claim(person, pc) {
			log.Printf("media: %s refused: %d people are on tcp already", person, most)
			go pc.Close() // closing waits for this callback to return
			return
		}
		if !tcp {
			release(person, pc)
		}
		first.Do(func() {
			if tcp {
				overTCP.Add(1)
			} else {
				overUDP.Add(1)
			}
		})
		if changed != nil {
			changed(tcp)
		}
	})
	pc.OnICEConnectionStateChange(func(s webrtc.ICEConnectionState) {
		if s == webrtc.ICEConnectionStateClosed || s == webrtc.ICEConnectionStateFailed {
			release(person, pc)
		}
	})
}

// Totals is how many connections came up each way since the start.
func Totals() (udp, tcp uint64) { return overUDP.Load(), overTCP.Load() }

// People is how many people are on TCP now.
func People() int {
	mu.Lock()
	defer mu.Unlock()
	return len(people)
}

func claim(person string, pc *webrtc.PeerConnection) bool {
	mu.Lock()
	defer mu.Unlock()
	if people[person] == nil {
		if len(people) >= most {
			return false
		}
		people[person] = map[*webrtc.PeerConnection]bool{}
	}
	people[person][pc] = true
	return true
}

func release(person string, pc *webrtc.PeerConnection) {
	mu.Lock()
	defer mu.Unlock()
	delete(people[person], pc)
	if len(people[person]) == 0 {
		delete(people, person)
	}
}
