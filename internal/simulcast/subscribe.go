package simulcast

import (
	"call-app/internal/red"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"github.com/pion/rtp"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/adapt"
	"call-app/internal/bwe"
	"call-app/internal/codec"
	"call-app/internal/netpath"
	"call-app/internal/roomauth"
	"call-app/internal/sdp"
)

func SubscribeHandler(auth *roomauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, from, nameValid := roomAndUser(r, "from")
		if !nameValid {
			http.Error(w, "room and from must be 1-32 letters, digits, - or _", http.StatusBadRequest)
			return
		}
		if !auth.Check(w, r, roomauth.RoleSubscribe, room, "") {
			return
		}
		// A group room is watched through /simulcast-down only: this endpoint cannot tell who is asking, so a person who
		// has left the call could keep watching with their old ticket.
		if rooms.isGroup(room) {
			http.Error(w, "this room is a group call: use /simulcast-down", http.StatusForbidden)
			return
		}
		sim := rooms.get(room, from)
		layer := r.URL.Query().Get("layer")
		if layer == "" {
			layer = "h"
		}
		if !adapt.Valid(layer) {
			http.Error(w, "layer must be q, h or f", http.StatusBadRequest)
			return
		}
		offer, ok := sdp.DecodeOffer(w, r)
		if !ok {
			return
		}
		rig, err := bwe.NewRig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		pc, err := rig.API.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			rig.Mux.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		est, err := bwe.TakeEstimator(rig.Estimator)
		if err != nil {
			pc.Close()
			rig.Mux.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		capab, havePublisher := sim.publisherCodec()
		if !havePublisher {
			capab = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8}
		}
		track, err := webrtc.NewTrackLocalStaticRTP(capab, "video", "sim-sub")
		if err != nil {
			pc.Close()
			rig.Mux.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sender, err := pc.AddTrack(track)
		if err != nil {
			pc.Close()
			rig.Mux.Close()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		var audioTrack *webrtc.TrackLocalStaticRTP
		opusPT, redundant := red.Offered(offer.SDP)
		if strings.Contains(offer.SDP, "m=audio") {
			audio := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
			if redundant {
				audio = red.Capability
			}
			audioTrack, err = webrtc.NewTrackLocalStaticRTP(audio, "audio", "sim-sub")
			if err == nil {
				var audioSender *webrtc.RTPSender
				if audioSender, err = pc.AddTrack(audioTrack); err == nil {
					go func() {
						for {
							if _, _, e := audioSender.ReadRTCP(); e != nil {
								return
							}
						}
					}()
				}
			}
			if err != nil {
				pc.Close()
				rig.Mux.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}

		buf := make([]byte, 16)
		rand.Read(buf)
		sub := &simSub{id: hex.EncodeToString(buf), room: room, reg: sim, pc: pc, est: est, shaper: rig.Shaper, mux: rig.Mux, done: make(chan struct{}), mime: capab.MimeType}
		if audioTrack != nil {
			var mu sync.Mutex // an old and a new connection of the publisher can deliver at once
			voice := newVoiceNumbering()
			sub.audioWrite = func(p *rtp.Packet) error {
				mu.Lock()
				defer mu.Unlock()
				out := *p
				voice.number(&out, time.Now())
				return audioTrack.WriteRTP(&out)
			}
			sub.audioRED, sub.opusPT = redundant, opusPT
		}
		sub.sel = &selector{
			target:      layer,
			waitingFrom: time.Now(),
			write:       track.WriteRTP,
			isKey:       codec.Keyframe(capab.MimeType),
			askKeyframe: func(rid string) {
				sim.askKeyframe(rid, kfSelector, "selector switching viewer "+sub.tag()+" to this layer")
			},
			onSwitch: func(from, to string, waited time.Duration) {
				log.Printf("[sub %s] switched %q -> %q after waiting %v for a keyframe", sub.tag(), from, to, waited.Round(time.Millisecond))
			},
		}

		// Not counted against the TCP limit: the same person's publisher is.
		netpath.Watch(pc, "", nil)
		pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
			log.Printf("[sub %s] connection: %s", sub.tag(), s)
			if s == webrtc.PeerConnectionStateConnected {
				go sub.logLoop()
			}
			if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
				sub.stop()
				sim.mu.Lock()
				delete(sim.subs, sub.id)
				sim.mu.Unlock()
				pc.Close()
			}
		})

		go func() {
			for {
				pkts, _, err := sender.ReadRTCP()
				if err != nil {
					return
				}
				for _, p := range pkts {
					switch rp := p.(type) {
					case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
						if cur := sub.sel.currentLayer(); cur != "" {
							sim.askKeyframe(cur, kfViewerPLI, "viewer "+sub.tag()+" sent PLI/FIR")
						}
					case *rtcp.ReceiverReport:
						for _, rep := range rp.Reports {
							sub.onLoss(float64(rep.FractionLost) / 256 * 100)
						}
					}
				}
			}
		}()

		sim.mu.Lock()
		sim.subs[sub.id] = sub
		sim.mu.Unlock()

		answer, err := sdp.Negotiate(pc, offer)
		if err != nil {
			pc.Close()
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sim.mu.RLock()
		live := len(sim.layers)
		sim.mu.RUnlock()
		log.Printf("[sub %s] subscribed to %s/%s, wants layer %q, track codec %s, live publisher layers: %d", sub.tag(), room, from, layer, capab.MimeType, live)
		if live == 0 {
			log.Printf("[sub %s] no publisher is live: it stays black until simulcast.html publishes", sub.tag())
		}
		w.Header().Set("X-Publisher-Live", strconv.Itoa(live))
		w.Header().Set("X-Sub-Id", sub.id)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(answer)
	}
}
