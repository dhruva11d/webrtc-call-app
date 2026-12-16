package simulcast

import (
	"fmt"
	"math"
	"net/http"
	"runtime"
	"sort"
	"strings"

	"call-app/internal/netpath"
	"call-app/internal/roomauth"
)

type family struct {
	name, help, typ string
	samples         []string
}

type exposition struct {
	order []string
	fams  map[string]*family
}

func newExposition() *exposition { return &exposition{fams: map[string]*family{}} }

func (e *exposition) add(name, help, typ string, value float64, labels ...string) {
	f := e.fams[name]
	if f == nil {
		f = &family{name: name, help: help, typ: typ}
		e.fams[name] = f
		e.order = append(e.order, name)
	}
	var sb strings.Builder
	sb.WriteString(name)
	if len(labels) > 0 {
		sb.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `%s="%s"`, labels[i], escapeLabel(labels[i+1]))
		}
		sb.WriteByte('}')
	}
	fmt.Fprintf(&sb, " %g", math.Round(value*100)/100)
	f.samples = append(f.samples, sb.String())
}

func escapeLabel(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)
}

func (e *exposition) String() string {
	var sb strings.Builder
	for _, n := range e.order {
		f := e.fams[n]
		fmt.Fprintf(&sb, "# HELP %s %s\n# TYPE %s %s\n", f.name, f.help, f.name, f.typ)
		for _, s := range f.samples {
			sb.WriteString(s)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func (rs *roomSet) collect() *exposition {
	e := newExposition()
	rs.mu.Lock()
	regs := make([]*simRegistry, 0, len(rs.regs))
	for _, r := range rs.regs {
		regs = append(regs, r)
	}
	rs.mu.Unlock()
	sort.Slice(regs, func(i, j int) bool {
		return regs[i].room+"/"+regs[i].user < regs[j].room+"/"+regs[j].user
	})

	livePubs := 0
	totalViewers := 0
	for _, r := range regs {
		r.mu.RLock()
		rates := make(map[string]float64, len(r.rates))
		for k, v := range r.rates {
			rates[k] = v
		}
		live := len(r.layers) > 0
		rids := make([]string, 0, len(r.layers))
		lays := make(map[string]*simLayer, len(r.layers))
		for rid, l := range r.layers {
			rids = append(rids, rid)
			lays[rid] = l
		}
		subs := make([]*simSub, 0, len(r.subs))
		for _, s := range r.subs {
			subs = append(subs, s)
		}
		r.mu.RUnlock()
		sort.Strings(rids)

		if live {
			livePubs++
		}
		for _, rid := range rids {
			e.add("sfu_publisher_layer_kbps", "Smoothed receive rate of a publisher layer.", "gauge", rates[rid], "room", r.room, "user", r.user, "layer", rid)
		}
		for _, rid := range rids {
			l := lays[rid]
			e.add("sfu_publisher_received_packets_total", "RTP packets received from the publisher, per layer.", "counter", float64(l.received.Load()), "room", r.room, "user", r.user, "layer", rid)
			e.add("sfu_publisher_recovered_packets_total", "Missing packets that arrived later as retransmissions, per layer.", "counter", float64(l.recovered.Load()), "room", r.room, "user", r.user, "layer", rid)
			e.add("sfu_publisher_lost_packets_total", "RTP packets missing from the publisher's sequence numbers, per layer (loss on the publisher to SFU leg).", "counter", float64(l.lost.Load()), "room", r.room, "user", r.user, "layer", rid)
		}
		if len(rids) > 0 {
			e.add("sfu_publisher_rtt_ms", "Round-trip time of the publisher connection (the phone path).", "gauge", pairRTTMs(lays[rids[0]].pc), "room", r.room, "user", r.user)
		}
		e.add("sfu_viewers", "Viewers subscribed to a publisher.", "gauge", float64(len(subs)), "room", r.room, "user", r.user)
		e.add("sfu_keyframe_requests_total", "Keyframe requests sent to the publisher.", "counter", float64(r.keyframes[kfViewerPLI].Load()), "room", r.room, "user", r.user, "reason", "viewer_pli")
		e.add("sfu_keyframe_requests_total", "Keyframe requests sent to the publisher.", "counter", float64(r.keyframes[kfSelector].Load()), "room", r.room, "user", r.user, "reason", "layer_switch")
		e.add("sfu_keyframe_requests_total", "Keyframe requests sent to the publisher.", "counter", float64(r.keyframes[kfSuppressed].Load()), "room", r.room, "user", r.user, "reason", "viewer_pli_suppressed")
		totalViewers += len(subs)

		for _, s := range subs {
			s.serMu.Lock()
			var p seriesPoint
			have := len(s.series) > 0
			if have {
				p = s.series[len(s.series)-1]
			}
			s.serMu.Unlock()
			if !have {
				continue
			}
			l := []string{"room", r.room, "user", r.user, "viewer", s.tag()}
			e.add("sfu_viewer_estimate_kbps", "Bandwidth estimate for a viewer.", "gauge", p.Est, l...)
			e.add("sfu_viewer_send_kbps", "Rate the SFU sends to a viewer.", "gauge", p.Send, l...)
			e.add("sfu_viewer_cap_kbps", "Impairment rate cap on a viewer (0 = none).", "gauge", p.Cap, l...)
			e.add("sfu_viewer_loss_percent", "Impairment random loss on a viewer.", "gauge", p.LossPct, l...)
			if s.shaper != nil {
				e.add("sfu_viewer_dropped_packets_total", "Packets the SFU dropped on its way to a viewer (impairment queue).", "counter", float64(s.shaper.Dropped()), l...)
			}
			e.add("sfu_viewer_rtt_ms", "Round-trip time of a viewer connection.", "gauge", p.RttMs, l...)
			e.add("sfu_viewer_layer", "Layer a viewer currently receives (value is always 1).", "gauge", 1, append(l, "layer", p.Layer, "policy", p.Policy)...)
		}
	}
	udp, tcp := netpath.Totals()
	e.add("media_path_total", "Media connections that came up, by the way they go.", "counter", float64(udp), "path", "udp")
	e.add("media_path_total", "Media connections that came up, by the way they go.", "counter", float64(tcp), "path", "tcp")
	e.add("sfu_publishers_live", "Publishers with at least one live layer.", "gauge", float64(livePubs))
	e.add("sfu_viewers_total", "All subscribed viewers.", "gauge", float64(totalViewers))
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	e.add("sfu_goroutines", "Goroutines in the SFU process.", "gauge", float64(runtime.NumGoroutine()))
	e.add("sfu_heap_bytes", "Heap in use.", "gauge", float64(m.HeapAlloc))
	return e
}

// MetricsHandler serves Prometheus text. With a secret set it needs a metrics token
// (Authorization: Bearer <token> or ?token=).
func MetricsHandler(auth *roomauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if auth != nil {
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if tok == "" {
				tok = r.URL.Query().Get("token")
			}
			if err := auth.Verify(tok, roomauth.RoleMetrics, "*", ""); err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprint(w, rooms.collect().String())
	}
}
