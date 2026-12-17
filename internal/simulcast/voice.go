package simulcast

import (
	"time"

	"github.com/pion/rtp"

	"call-app/internal/rtprewrite"
)

// voiceNumbering keeps one viewer's voice line numbered without a break. A person who publishes again (a new network,
// a reload) numbers their packets from somewhere else, and a viewer drops numbers it has already had as replays: that
// person would not be heard.
type voiceNumbering struct {
	rw   rtprewrite.Rewriter
	ssrc uint32
}

func newVoiceNumbering() voiceNumbering {
	n := voiceNumbering{rw: rtprewrite.Rewriter{Rate: 48000}}
	n.rw.BeginSource()
	return n
}

func (n *voiceNumbering) number(p *rtp.Packet, now time.Time) {
	if p.SSRC != n.ssrc {
		n.ssrc = p.SSRC
		n.rw.BeginSource()
	}
	n.rw.Rewrite(p, now)
}
