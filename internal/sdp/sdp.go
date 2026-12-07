package sdp

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/pion/webrtc/v4"
)

var rtxMap = regexp.MustCompile(`^a=rtpmap:(\d+) rtx/`)

// StripRTX removes the RTX (retransmission) payload types from an offer. With RTX negotiated, a sender
// resends a lost packet on a second stream that an SFU that forwards the original stream cannot use.
// Without it, the sender resends the packet unchanged on the original stream, where the SFU can forward it.
func StripRTX(offer string) string {
	nl := "\n"
	if strings.Contains(offer, "\r\n") {
		nl = "\r\n"
	}
	lines := strings.Split(offer, nl)
	rtx := map[string]bool{}
	for _, l := range lines {
		if m := rtxMap.FindStringSubmatch(l); m != nil {
			rtx[m[1]] = true
		}
	}
	if len(rtx) == 0 {
		return offer
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if pt, ok := payloadOf(l); ok && rtx[pt] {
			continue
		}
		if strings.HasPrefix(l, "a=ssrc-group:FID") {
			continue
		}
		if strings.HasPrefix(l, "m=") {
			f := strings.Fields(l)
			keep := f[:3:3]
			for _, pt := range f[3:] {
				if !rtx[pt] {
					keep = append(keep, pt)
				}
			}
			l = strings.Join(keep, " ")
		}
		out = append(out, l)
	}
	return strings.Join(out, nl)
}

// payloadOf returns the payload type named by an rtpmap, fmtp or rtcp-fb line.
func payloadOf(line string) (string, bool) {
	for _, p := range []string{"a=rtpmap:", "a=fmtp:", "a=rtcp-fb:"} {
		if rest, ok := strings.CutPrefix(line, p); ok {
			if i := strings.IndexByte(rest, ' '); i > 0 {
				return rest[:i], true
			}
		}
	}
	return "", false
}

func Negotiate(pc *webrtc.PeerConnection, offer webrtc.SessionDescription) (*webrtc.SessionDescription, error) {
	if err := pc.SetRemoteDescription(offer); err != nil {
		return nil, err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return nil, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return nil, err
	}
	<-gathered
	return pc.LocalDescription(), nil
}

func DecodeOffer(w http.ResponseWriter, r *http.Request) (webrtc.SessionDescription, bool) {
	var offer webrtc.SessionDescription
	if err := json.NewDecoder(r.Body).Decode(&offer); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return offer, false
	}
	return offer, true
}
