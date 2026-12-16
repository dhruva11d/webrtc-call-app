package simulcast

import (
	"log"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"call-app/internal/red"
)

const audioLogEvery = 10 * time.Second

// forwardAudio reads one publisher's voice until its connection ends. redPT is the payload type of
// redundant audio on this connection, or 0.
func forwardAudio(sim *simRegistry, remote *webrtc.TrackRemote, redPT, levelID uint8, who string) {
	mime := remote.Codec().MimeType
	if !strings.EqualFold(mime, webrtc.MimeTypeOpus) && !strings.EqualFold(mime, red.MimeType) {
		log.Printf("audio track %s ignored: only Opus is supported", mime)
		return
	}
	log.Printf("audio started: %s", who)
	var seen seqTracker
	var packets, redundant uint64
	logged := time.Now()
	for {
		pkt, _, err := remote.ReadRTP()
		if err != nil {
			return
		}
		sim.touch()
		if !seen.accept(pkt.SequenceNumber) {
			continue
		}
		isRED := redPT != 0 && pkt.PayloadType == redPT
		packets++
		if isRED {
			redundant++
		}
		if ext := pkt.GetExtension(levelID); levelID != 0 && len(ext) > 0 {
			rooms.heard(sim.room, sim.user, ext[0]&0x7f, ext[0]&0x80 != 0, time.Now())
		}
		// The publisher's header extensions are numbered for its connection, not a viewer's.
		pkt.Header.Extension, pkt.Header.Extensions = false, nil
		sim.dispatchAudio(pkt, isRED)
		if time.Since(logged) >= audioLogEvery {
			// Totals since the start: how much of this person's voice was lost on the way up.
			log.Printf("audio %s: packets=%d lost=%d resent=%d redundant=%d", who, packets, seen.lost, seen.recovered, redundant)
			logged = time.Now()
		}
	}
}
