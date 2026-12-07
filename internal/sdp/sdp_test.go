package sdp

import (
	"strings"
	"testing"
)

const chromeLike = "v=0\r\n" +
	"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n" +
	"a=rtpmap:111 opus/48000/2\r\n" +
	"m=video 9 UDP/TLS/RTP/SAVPF 96 97 102 103\r\n" +
	"a=rtpmap:96 VP8/90000\r\n" +
	"a=rtcp-fb:96 nack\r\n" +
	"a=rtpmap:97 rtx/90000\r\n" +
	"a=fmtp:97 apt=96\r\n" +
	"a=rtpmap:102 H264/90000\r\n" +
	"a=rtcp-fb:102 nack pli\r\n" +
	"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n" +
	"a=rtpmap:103 rtx/90000\r\n" +
	"a=rtcp-fb:103 nack\r\n" +
	"a=fmtp:103 apt=102\r\n" +
	"a=ssrc-group:FID 1111 2222\r\n" +
	"a=ssrc:1111 cname:x\r\n"

func TestStripRTXRemovesRetransmissionCodecsOnly(t *testing.T) {
	got := StripRTX(chromeLike)
	for _, bad := range []string{"rtx/90000", "apt=", "a=rtcp-fb:97", "a=rtcp-fb:103", "ssrc-group:FID", " 97", " 103"} {
		if strings.Contains(got, bad) {
			t.Errorf("still contains %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{"m=video 9 UDP/TLS/RTP/SAVPF 96 102\r\n", "a=rtpmap:96 VP8/90000", "a=rtcp-fb:96 nack", "a=fmtp:102 level-asymmetry-allowed=1", "m=audio 9 UDP/TLS/RTP/SAVPF 111", "a=ssrc:1111 cname:x"} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %q:\n%s", want, got)
		}
	}
}

func TestStripRTXLeavesAnOfferWithoutRTXUntouched(t *testing.T) {
	in := "v=0\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=rtpmap:96 VP8/90000\r\n"
	if got := StripRTX(in); got != in {
		t.Fatalf("changed an offer that has no RTX:\n%s", got)
	}
}

func TestStripRTXKeepsLFOnlyOffersWorking(t *testing.T) {
	in := strings.ReplaceAll(chromeLike, "\r\n", "\n")
	got := StripRTX(in)
	if strings.Contains(got, "rtx/90000") || strings.Contains(got, "\r") {
		t.Fatalf("LF offer mishandled:\n%q", got)
	}
}
