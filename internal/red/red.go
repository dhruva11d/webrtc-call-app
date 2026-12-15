// Package red protects voice against loss: redundant audio (RFC 2198, the previous frame beside this one) and resends.
package red

import (
	"regexp"
	"strings"

	"github.com/pion/webrtc/v4"
)

const MimeType = "audio/red"

var Capability = webrtc.RTPCodecCapability{MimeType: MimeType, ClockRate: 48000, Channels: 2, SDPFmtpLine: "111/111"}

const defaultOpusPT = 111

// Register adds redundant audio and the resending of lost audio to a media engine that already has the
// default codecs. Both are used only with a peer whose offer asks for them.
func Register(m *webrtc.MediaEngine) error {
	err := m.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: Capability, PayloadType: 63}, webrtc.RTPCodecTypeAudio)
	if err != nil {
		return err
	}
	// Pion sets up resending for video only.
	m.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeAudio)
	return nil
}

func NegotiatedType(codecs []webrtc.RTPCodecParameters) uint8 {
	for _, c := range codecs {
		if strings.EqualFold(c.MimeType, MimeType) {
			return uint8(c.PayloadType)
		}
	}
	return 0
}

var rtpmap = regexp.MustCompile(`(?mi)^a=rtpmap:(\d+) (opus|red)/48000`)

// Offered reads a viewer's offer: the payload type it uses for Opus, and whether it takes redundant audio.
func Offered(offer string) (opusPT uint8, redundant bool) {
	opusPT = defaultOpusPT
	for _, m := range rtpmap.FindAllStringSubmatch(offer, -1) {
		if strings.EqualFold(m[2], "red") {
			redundant = true
			continue
		}
		n := 0
		for _, d := range m[1] {
			n = n*10 + int(d-'0')
		}
		opusPT = uint8(n)
	}
	return opusPT, redundant
}

// Convert turns a publisher's audio payload into what one viewer takes. It returns false for a payload
// that is not what it claims to be, and never changes the one it was given.
func Convert(payload []byte, isRED, wantRED bool, opusPT uint8) ([]byte, bool) {
	switch {
	case isRED && wantRED:
		return retype(payload, opusPT)
	case isRED:
		_, primary, ok := parse(payload)
		return primary, ok
	case wantRED:
		// A one-block redundant packet: only the header that names the codec.
		return append([]byte{opusPT & 0x7f}, payload...), true
	}
	return payload, true
}

func parse(p []byte) (headers []int, primary []byte, ok bool) {
	i, redundantBytes := 0, 0
	for i < len(p) && p[i]&0x80 != 0 {
		if i+4 > len(p) {
			return nil, nil, false
		}
		headers = append(headers, i)
		redundantBytes += int(p[i+2]&0x03)<<8 | int(p[i+3])
		i += 4
	}
	start := i + 1 + redundantBytes
	if i >= len(p) || start > len(p) {
		return nil, nil, false
	}
	return append(headers, i), p[start:], true
}

func retype(p []byte, opusPT uint8) ([]byte, bool) {
	headers, _, ok := parse(p)
	if !ok {
		return nil, false
	}
	for _, at := range headers {
		if p[at]&0x7f != opusPT {
			out := append([]byte(nil), p...)
			for _, h := range headers {
				out[h] = out[h]&0x80 | opusPT&0x7f
			}
			return out, true
		}
	}
	return p, true
}
