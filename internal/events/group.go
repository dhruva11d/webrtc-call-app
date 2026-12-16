package events

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/mediatoken"
	"call-app/internal/push"
)

// GroupNotifier is a Notifier that can also send a group message, which an app without the "group" capability never gets.
type GroupNotifier interface {
	Notifier
	SendGroup(userID string, msg any)
}

// MediaSeats tells the media server who sits in which slot of a group call's room. The server's RoomCloser does this
// too when there is a media server.
type MediaSeats interface {
	SetSeats(room string, version int64, seats map[string]int)
}

// seats passes a snapshot's seats on, so that a person who is out loses their media before anyone is told.
func (t tell) seats(snap calls.Snapshot) {
	m, ok := t.Rooms.(MediaSeats)
	if !ok || snap.MediaRoom == "" || snap.State == calls.StateEnded {
		return
	}
	seats := map[string]int{}
	for _, p := range snap.Participants {
		if p.Status == "joined" && p.Seat != nil {
			seats[mediatoken.Name(p.UserID)] = *p.Seat
		}
	}
	m.SetSeats(snap.MediaRoom, snap.Version, seats)
}

// tell is what both the socket and the sweeper use to say what happened in a group call. Postgres has already decided:
// this only passes the news on, after the transaction that made it has committed.
type tell struct {
	Calls *calls.Store
	N     GroupNotifier
	Rooms RoomCloser
	Push  Pusher
}

func groupState(g calls.GroupCall, replyTo string) callState {
	s := callState{V: version, Type: "call.state", ReplyTo: replyTo, CallID: g.ID, State: g.State, EndReason: g.EndReason, Kind: "group"}
	s.Busy = g.Busy
	return s
}

// snapshot sends the current snapshot to every joined person of the call.
func (t tell) snapshot(ctx context.Context, callID string) {
	snap, err := t.Calls.GroupSnapshot(ctx, callID)
	if err != nil {
		log.Printf("events: could not load a group call to tell its people: %v", err)
		return
	}
	t.seats(snap)
	m := snapshotMsg(snap, "call.participants")
	if d, ok := t.N.(interface{ Device(string) string }); ok {
		m = withDevices(m, d.Device)
	}
	for _, p := range snap.Participants {
		if p.Status == "joined" {
			t.N.SendGroup(p.UserID, m)
		}
	}
}

// personal tells people they are out of a call that goes on, or that the call is over.
func (t tell) personal(ctx context.Context, g calls.GroupCall, people []calls.Told, except string) {
	for _, p := range people {
		if p.UserID == except {
			continue
		}
		// The push first: whoever has the socket message can rely on the push having been handed over.
		if p.Reason == calls.ReasonMissed || p.Reason == calls.ReasonCancelled {
			t.stopRinging(ctx, g.ID, p.UserID)
		}
		t.N.SendGroup(p.UserID, callState{V: version, Type: "call.state", CallID: g.ID, State: calls.StateEnded, EndReason: p.Reason, Kind: "group"})
	}
	if g.State == calls.StateEnded && t.Rooms != nil && g.MediaRoom != "" {
		t.Rooms.CloseRoom(g.MediaRoom)
	}
}

// changed is what follows any change a request or a sweep made: the people still in get the new snapshot, people who
// are out are told, and the media room of an ended call is closed. The asker already has the reply.
func (t tell) changed(ctx context.Context, g calls.GroupCall, people []calls.Told, asker string) {
	if g.State != calls.StateEnded {
		t.snapshot(ctx, g.ID)
	}
	t.personal(ctx, g, people, asker)
}

// ended tells everybody who was in a call that this request ended.
func (t tell) ended(ctx context.Context, g calls.GroupCall, asker string) {
	if g.State != calls.StateEnded {
		return
	}
	people, err := t.Calls.EndAudience(ctx, g.ID)
	if err != nil {
		log.Printf("events: could not load who to tell about an ended call: %v", err)
		return
	}
	t.personal(ctx, g, people, asker)
}

func (s *Server) tell() tell {
	return tell{Calls: s.Calls, N: s.Hub, Rooms: s.Rooms, Push: s.Push}
}

// ---- media ----

// groupMedia makes the ticket of one person who is in the call: nobody else gets one. The seats go to the media server
// first, so that the ticket is never ahead of the room that has to accept it.
func (s *Server) groupMedia(ctx context.Context, callID, userID string) (groupAccepted, bool) {
	if s.Media == nil {
		return groupAccepted{}, false
	}
	snap, err := s.Calls.GroupSnapshot(ctx, callID)
	if err != nil {
		if !errors.Is(err, calls.ErrNotFound) {
			log.Printf("events: could not load a group call for a ticket: %v", err)
		}
		return groupAccepted{}, false
	}
	if snap.State == calls.StateEnded {
		return groupAccepted{}, false
	}
	for _, p := range snap.Participants {
		if p.UserID == strings.ToLower(userID) && p.Status == "joined" && p.Seat != nil {
			if snap.E2EE && s.Hub.Device(p.UserID) == "" {
				return groupAccepted{}, false
			}
			s.tell().seats(snap)
			return groupAccepted{V: version, Type: "call.accepted", CallID: snap.CallID, Kind: "group", E2EE: snap.E2EE,
				Media: s.Media.ForGroup(snap.MediaRoom, p.UserID, *p.Seat)}, true
		}
	}
	return groupAccepted{}, false
}

func (s *Server) sendGroupMedia(ctx context.Context, c *client, callID, userID string) {
	if a, ok := s.groupMedia(ctx, callID, userID); ok {
		c.sendJSON(a)
	}
}

// renewGroupMedia is call.media for a group call: a person who is in gets a new ticket, anyone else the call's state.
func (s *Server) renewGroupMedia(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	if a, ok := s.groupMedia(ctx, m.CallID, id.UserID); ok {
		c.sendJSON(a)
		return
	}
	s.received(ctx, c, id, m)
}

func (s *Server) applyGroupPresence(ctx context.Context, ev presenceEvent) {
	g, err := s.Calls.GroupMediaByRoom(ctx, ev.room, ev.user, ev.up)
	switch {
	case errors.Is(err, calls.ErrNotFound):
		return // a lab room, a call that has ended, or a person who is out
	case err != nil:
		log.Printf("events: presence failed: %v", err)
		return
	}
	if g.Changed {
		s.tell().snapshot(ctx, g.ID)
	}
}

// ---- requests ----

// groupPeerState is peer.state in a group call: everyone learns it from the next snapshot.
func (s *Server) groupPeerState(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	changed, err := s.Calls.SetGroupPeerState(ctx, m.CallID, id.UserID, m.Muted, m.CameraOff)
	if err != nil {
		log.Printf("events: peer state failed: %v", err)
		c.sendJSON(fail(m.ID, "internal", ""))
		return
	}
	if changed {
		s.tell().snapshot(ctx, m.CallID)
	}
}

// groupAllowed answers the sender when group calls are off or their app did not say hello with "group".
func (s *Server) groupAllowed(c *client, replyTo string) bool {
	if !s.GroupCalls {
		c.sendJSON(fail(replyTo, "unavailable", "group calls are not available"))
		return false
	}
	if !c.caps["group"] {
		c.sendJSON(fail(replyTo, "bad_request", "hello did not list the group capability"))
		return false
	}
	return true
}

// isGroup says whether the request is about a group call the sender is in, so the 1:1 handlers keep their old path.
func (s *Server) isGroup(ctx context.Context, userID, callID string) bool {
	if !s.GroupCalls {
		return false
	}
	k, err := s.Calls.KindFor(ctx, callID, userID)
	return err == nil && k == "group"
}

// tooOld lists the people among ids whose app cannot be in a group call: online without the capability, or offline
// with a registered app older than GroupMinAppVersion. A person who never registered an app is not blocked.
func (s *Server) tooOld(ctx context.Context, ids []string) ([]string, error) {
	var out []string
	for _, id := range ids {
		if caps, online := s.Hub.Caps(id); online {
			if !caps["group"] {
				out = append(out, id)
			}
			continue
		}
		if s.GroupMinAppVersion == "" {
			continue
		}
		v, err := s.Calls.AppVersion(ctx, id)
		if err != nil {
			return nil, err
		}
		if v != "" && versionBefore(v, s.GroupMinAppVersion) {
			out = append(out, id)
		}
	}
	return out, nil
}

// versionBefore compares "1.4.2+7" style versions: the dotted numbers first, then the build number after the plus.
func versionBefore(a, b string) bool {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func versionParts(v string) []int {
	main, build, _ := strings.Cut(v, "+")
	var out []int
	for _, p := range strings.Split(main, ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	n, _ := strconv.Atoi(build)
	return append(out, n)
}

func (s *Server) refuseOldApps(ctx context.Context, c *client, replyTo string, ids []string) bool {
	old, err := s.tooOld(ctx, ids)
	if err != nil {
		log.Printf("events: app version check failed: %v", err)
		c.sendJSON(fail(replyTo, "internal", ""))
		return true
	}
	if len(old) > 0 {
		f := fail(replyTo, "update_required", "")
		f.Users = old
		c.sendJSON(f)
		return true
	}
	return false
}

func (s *Server) startGroup(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if m.ID == "" {
		c.sendJSON(fail("", "bad_request", "call.start needs an id: it is what makes a retry safe"))
		return
	}
	switch {
	case m.ToUserID != "" || len(m.ToUserIDs) < calls.MinInvitees:
		c.sendJSON(fail(m.ID, "bad_request", "to_user_ids needs 2 to 9 people and cannot be combined with to_user_id"))
		return
	case len(m.ToUserIDs) > calls.MaxInvitees:
		c.sendJSON(fail(m.ID, "too_many_invitees", ""))
		return
	}
	if !s.groupAllowed(c, m.ID) {
		return
	}
	if !s.groupStartLimit.Allow(id.UserID) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return
	}
	// A stranger must not learn anything from update_required, so only connections are checked for their app.
	var known []string
	for _, u := range m.ToUserIDs {
		if ok, err := s.Calls.IsConnected(ctx, id.UserID, u); err == nil && ok {
			known = append(known, u)
		}
	}
	if s.refuseOldApps(ctx, c, m.ID, known) {
		return
	}
	g, err := s.Calls.StartGroup(ctx, m.ID, id.UserID, m.ToUserIDs, calls.Encrypted(s.encryptNew(ctx, c, m, known)))
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(groupState(g, m.ID))
	t := s.tell()
	if g.State == calls.StateEnded {
		s.closeIfEnded(calls.Call{State: g.State, MediaRoom: g.MediaRoom})
		return // nobody could be rung: the people who are busy are not disturbed
	}
	for _, u := range g.Invited {
		s.ring(ctx, id.UserID, g.ID, u, g.Changed)
	}
	t.snapshot(ctx, g.ID)
	s.sendGroupMedia(ctx, c, g.ID, id.UserID)
}

// ring tells one invited person's phone that a group call is ringing for them. It is sent again on a retry too (the
// phone treats the same call_id as the same call); the push is not.
func (s *Server) ring(ctx context.Context, from, callID, to string, push bool) {
	in, err := s.Calls.Incoming(ctx, callID, to)
	if err != nil {
		if !errors.Is(err, calls.ErrNotFound) {
			log.Printf("events: could not load a group call to ring: %v", err)
		}
		return
	}
	n := in.OthersCount
	s.Hub.SendGroup(to, incoming{V: version, Type: "call.incoming", CallID: callID, From: person{ID: in.HostID, DisplayName: in.HostName},
		ExpiresAt: in.Deadline, Kind: "group", OthersCount: &n})
	if s.Push != nil && push {
		s.Push.Ring(to, pushMessage(callID, in))
	}
}

func pushMessage(callID string, in calls.IncomingGroup) push.Message {
	return push.Message{CallID: callID, CallerName: in.HostName, ExpiresAt: in.Deadline}
}

// answerGroup is accept, decline and leave of a group call: the asker gets the call as it is, everybody else the news.
func (s *Server) answerGroup(ctx context.Context, c *client, id auth.Identity, m inbound,
	apply func(ctx context.Context, callID, userID string) (calls.GroupCall, error)) {
	if !s.groupAllowed(c, m.ID) {
		return
	}
	g, err := apply(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(groupState(g, m.ID))
	if g.Changed {
		t := s.tell()
		t.changed(ctx, g, nil, id.UserID)
		t.ended(ctx, g, id.UserID)
	}
	// Only a person who is in gets one, so this is nothing after decline and leave. A repeated accept gets it again.
	s.sendGroupMedia(ctx, c, g.ID, id.UserID)
}

func (s *Server) inviteGroup(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if m.ID == "" || m.CallID == "" || m.UserID == "" {
		c.sendJSON(fail(m.ID, "bad_request", "call.invite needs id, call_id and user_id"))
		return
	}
	if !s.groupAllowed(c, m.ID) {
		return
	}
	if !s.inviteLimit.Allow(id.UserID) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return
	}
	// On a 1:1 call the other person is upgraded into a group call too, so their app must be able to be in one.
	who := []string{}
	if ok, err := s.Calls.IsConnected(ctx, id.UserID, m.UserID); err == nil && ok {
		who = append(who, m.UserID)
	}
	peer := "" // set when this invite would turn a 1:1 call into a group call
	if k, err := s.Calls.KindFor(ctx, m.CallID, id.UserID); err == nil && k == "direct" {
		if v, err := s.Calls.Get(ctx, m.CallID, id.UserID); err == nil {
			peer = v.PeerID
			who = append(who, peer)
		}
	}
	if s.refuseOldApps(ctx, c, m.ID, who) {
		return
	}
	// Somebody who cannot encrypt is not invited into an encrypted call.
	if on, err := s.Calls.IsEncrypted(ctx, m.CallID, id.UserID); err == nil && on {
		for _, u := range who {
			if _, online := s.Hub.Caps(u); online && s.Hub.Device(u) == "" {
				f := fail(m.ID, "e2ee_required", "")
				f.Users = []string{u}
				c.sendJSON(f)
				return
			}
		}
	}
	g, outcome, err := s.Calls.Invite(ctx, m.CallID, id.UserID, m.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(groupState(g, m.ID))
	if g.Changed {
		if outcome == calls.Invited {
			s.ring(ctx, id.UserID, g.ID, m.UserID, true)
		}
		s.tell().snapshot(ctx, g.ID)
	}
	// Both people of an upgraded call now receive through a downlink: each needs to be told their seat.
	if peer != "" && g.Kind == "group" {
		s.sendGroupMedia(ctx, c, g.ID, id.UserID)
		if a, ok := s.groupMedia(ctx, g.ID, peer); ok {
			s.Hub.SendGroup(peer, a)
		}
	}
}
