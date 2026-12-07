package codec

import (
	"strings"

	"call-app/internal/h264"
	"call-app/internal/vp8"
)

func Keyframe(mime string) func([]byte) bool {
	switch strings.ToLower(mime) {
	case "video/vp8":
		return vp8.IsKeyframe
	case "video/h264":
		return h264.IsKeyframeStart
	}
	return nil
}

func Same(a, b string) bool { return strings.EqualFold(a, b) }
