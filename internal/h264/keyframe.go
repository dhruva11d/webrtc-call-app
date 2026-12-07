package h264

const (
	nalSPS   = 7
	nalSTAPA = 24
)

// IsKeyframeStart reports whether an RTP payload begins a keyframe access unit
// that a decoder can start from. A viewer that switches layers has none of the
// new layer's parameter sets, so the switch point is the SPS, not the IDR slice
// that follows it. The SPS is either its own packet or the first NAL
// aggregated in a STAP-A packet (RFC 6184).
func IsKeyframeStart(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	switch payload[0] & 0x1F {
	case nalSPS:
		return true
	case nalSTAPA:
		for i := 1; i+2 <= len(payload); {
			size := int(payload[i])<<8 | int(payload[i+1])
			i += 2
			if size == 0 || i+size > len(payload) {
				return false
			}
			if payload[i]&0x1F == nalSPS {
				return true
			}
			i += size
		}
	}
	return false
}
