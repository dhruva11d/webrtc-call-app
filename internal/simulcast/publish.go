package simulcast

import (
	"call-app/internal/netpath"
	"call-app/internal/red"
	"call-app/internal/rtc"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/codec"
	"call-app/internal/h264"
	"call-app/internal/roomauth"
	"call-app/internal/sdp"
)

var keyDebug = os.Getenv("SFU_KEYDEBUG") != ""

func PublishHandler(api *webrtc.API, auth *roomauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, user, nameValid := roomAndUser(r, "user")
		if !nameValid {
			http.Error(w, "room and user must be 1-32 letters, digits, - or _", http.StatusBadRequest)
			return
		}
		if !auth.Check(w, r, roomauth.RolePublish, room, user) {
			return
		}
		if !rooms.seated(room, user) {
			log.Printf("simulcast publisher refused: %s is not in the group call of room %s", user, room)
			http.Error(w, "not in this call", http.StatusForbidden)
			return
		}
		sim, allowed := rooms.claim(room, user)
		if !allowed && !rooms.seated(room, user) {
			http.Error(w, "not in this call", http.StatusForbidden)
			return
		}
		if !allowed {
			log.Printf("simulcast publisher refused: room %s is full", room)
			http.Error(w, "room is full", http.StatusConflict)
			return
		}
		offer, ok := sdp.DecodeOffer(w, r)
		if !ok {
			return
		}
		offer.SDP = sdp.StripRTX(offer.SDP)
		pc, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		netpath.Watch(pc, room+"/"+user, nil)
		pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
			log.Printf("simulcast publisher %s/%s connection: %s", room, user, s)
			if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
				sim.dropPublisher(pc)
				if sim.publisherGone(pc) {
					rooms.emit(room, user, false)
				}
				pc.Close()
			}
		})

		sim.startPublisher(pc)
		// Removed, or the call ended, while the offer was on its way: nothing would ever close this connection.
		if rooms.peek(room, user) != sim {
			pc.Close()
			http.Error(w, "not in this call", http.StatusForbidden)
			return
		}

		pc.OnTrack(func(remote *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
			if remote.Kind() == webrtc.RTPCodecTypeAudio {
				params := receiver.GetParameters()
				var level uint8
				for _, h := range params.HeaderExtensions {
					if h.URI == rtc.AudioLevelURI {
						level = uint8(h.ID)
					}
				}
				forwardAudio(sim, remote, red.NegotiatedType(params.Codecs), level, room+"/"+user)
				return
			}
			if remote.Kind() != webrtc.RTPCodecTypeVideo {
				return
			}
			cap := remote.Codec().RTPCodecCapability
			isKey := codec.Keyframe(cap.MimeType)
			if isKey == nil {
				switch strings.ToLower(cap.MimeType) {
				case "video/rtx", "video/red", "video/ulpfec", "video/flexfec-03":
				default:
					log.Printf("track %s ignored: only VP8 and H264 are supported", cap.MimeType)
				}
				return
			}
			rid := remote.RID()
			if rid == "" {
				log.Println("track without RID: the browser did not send simulcast")
			}
			log.Printf("layer started: rid=%q ssrc=%d codec=%s fmtp=%q", rid, remote.SSRC(), cap.MimeType, cap.SDPFmtpLine)
			layer := &simLayer{pc: pc, ssrc: uint32(remote.SSRC()), codec: cap}
			sim.setLayer(rid, layer)
			pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(remote.SSRC())}})

			var n, keyframes, bytes uint64
			var coded h264.SPSInfo
			isH264 := codec.Same(cap.MimeType, "video/H264")
			flagged := 0
			var tr seqTracker
			start := time.Now()
			for {
				pkt, _, err := remote.ReadRTP()
				if err != nil {
					log.Printf("layer %q ended: %v", rid, err)
					return
				}
				sim.touch()
				if !tr.accept(pkt.SequenceNumber) {
					continue
				}
				layer.received.Add(1)
				layer.lost.Store(tr.lost)
				layer.recovered.Store(tr.recovered)
				n++
				bytes += uint64(len(pkt.Payload))
				if isKey(pkt.Payload) {
					keyframes++
					if isH264 {
						if info, ok := h264.ParseSPS(pkt.Payload); ok && info != coded {
							coded = info
							log.Printf("layer %q coded size %dx%d (SPS profile_idc=%d level_idc=%d)", rid, info.Width, info.Height, info.Profile, info.Level)
						}
					}
					if keyDebug && flagged < 20 {
						flagged++
						head := pkt.Payload
						if len(head) > 10 {
							head = head[:10]
						}
						log.Printf("keydebug rid=%q seq=%d ts=%d marker=%v len=%d head=%s", rid, pkt.SequenceNumber, pkt.Timestamp, pkt.Marker, len(pkt.Payload), hex.EncodeToString(head))
					}
				}
				sim.dispatch(rid, pkt)

				if time.Since(start) >= 2*time.Second {
					s := time.Since(start).Seconds()
					kbps := float64(bytes) * 8 / s / 1000
					sim.recordRate(rid, kbps)
					log.Printf("layer %-2q: %4.0f pkt/s %5.0f kbps | keyframes=%d lost=%d", rid, float64(n)/s, kbps, keyframes, tr.lost)
					n, bytes, start = 0, 0, time.Now()
				}
			}
		})

		answer, err := sdp.Negotiate(pc, offer)
		if err != nil {
			pc.Close()
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(answer)
	}
}
