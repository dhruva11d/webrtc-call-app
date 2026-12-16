package events

import (
	"context"
	"crypto/subtle"
	"log"
	"strings"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/push"
)

type removedMsg struct {
	V      int    `json:"v"`
	Type   string `json:"type"`
	CallID string `json:"call_id"`
}

// linkMsg is the answer to call.link. Link is "CALLID.TOKEN", a key to the call: it is never logged.
type linkMsg struct {
	V       int    `json:"v"`
	Type    string `json:"type"`
	ReplyTo string `json:"reply_to,omitempty"`
	CallID  string `json:"call_id"`
	Enabled bool   `json:"enabled"`
	Link    string `json:"link,omitempty"`
	URL     string `json:"url,omitempty"`
}

func (s *Server) removeFromGroup(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	g, was, err := s.Calls.Remove(ctx, m.CallID, id.UserID, m.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(groupState(g, m.ID))
	if was == "" {
		return
	}
	t := s.tell()
	// The new seats go first: they are what closes the removed person's media.
	t.snapshot(ctx, g.ID)
	out := strings.ToLower(m.UserID)
	s.Hub.SendGroup(out, removedMsg{V: version, Type: "call.removed", CallID: g.ID})
	if was == "invited" {
		t.stopRinging(ctx, g.ID, out)
	}
}

func (t tell) stopRinging(ctx context.Context, callID, userID string) {
	if t.Push == nil {
		return
	}
	// A phone ignores a push without a caller's name.
	name, err := t.Calls.HostName(ctx, callID)
	if err != nil {
		log.Printf("events: could not load the host of a call: %v", err)
		return
	}
	t.Push.Ring(userID, push.Message{CallID: callID, CallerName: name, Cancelled: true})
}

func (s *Server) endGroupForAll(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	g, err := s.Calls.EndAll(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(groupState(g, m.ID))
	if g.Changed {
		s.tell().ended(ctx, g, id.UserID)
	}
}

func (s *Server) groupLink(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	if s.LinkKey == nil {
		c.sendJSON(fail(m.ID, "unavailable", "join links are not available"))
		return
	}
	if m.Action == "reset" && !s.linkResetLimit.Allow(strings.ToLower(m.CallID)) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return
	}
	enabled, ver, err := s.Calls.Link(ctx, m.CallID, id.UserID, m.Action)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	out := linkMsg{V: version, Type: "call.link", ReplyTo: m.ID, CallID: strings.ToLower(m.CallID), Enabled: enabled}
	if enabled {
		out.Link = out.CallID + "." + calls.LinkToken(s.LinkKey, out.CallID, ver)
		if s.PublicWebURL != "" {
			// After the "#" the token is sent to no server, so it is in no log.
			out.URL = strings.TrimRight(s.PublicWebURL, "/") + "/join#" + out.Link
		}
	}
	c.sendJSON(out)
}

func (s *Server) joinByLink(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	if !s.joinLimit.Allow(id.UserID) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return
	}
	callID, token := strings.ToLower(m.CallID), []byte(strings.ToUpper(m.LinkToken))
	var can []calls.JoinOption
	if !c.encrypts() {
		can = append(can, calls.WithoutEncryption)
	}
	g, err := s.Calls.JoinByLink(ctx, callID, id.UserID, func(ver int) bool {
		return s.LinkKey != nil && subtle.ConstantTimeCompare(token, []byte(calls.LinkToken(s.LinkKey, callID, ver))) == 1
	}, can...)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(groupState(g, m.ID))
	if g.Changed {
		s.tell().snapshot(ctx, g.ID)
	}
	s.sendGroupMedia(ctx, c, g.ID, id.UserID)
}
