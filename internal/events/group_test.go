package events

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// groupRig is a rig with group calls on, and a crew of connected people who are all online with the group capability.
type crew struct {
	r      *rig
	host   user
	hp     *phone
	people []user
	phones []*phone
	starts int
}

func (r *rig) onlineWith(u user, caps ...string) (*phone, msg) {
	r.t.Helper()
	p := r.dial()
	m := msg{"type": "hello", "access_token": u.token}
	if caps != nil {
		m["caps"] = caps
	}
	p.send(m)
	return p, p.expect("hello.ok")
}

func newGroupRig(t *testing.T, n int) *crew {
	t.Helper()
	r := newRig(t)
	r.srv.GroupCalls = true
	c := &crew{r: r, host: r.user("hosty")}
	c.hp, _ = r.onlineWith(c.host, "group")
	for i := 0; i < n; i++ {
		u := r.user(fmt.Sprintf("guest%d", i))
		r.link(c.host, u)
		p, _ := r.onlineWith(u, "group")
		c.people, c.phones = append(c.people, u), append(c.phones, p)
	}
	return c
}

func ids(us []user) []string {
	var out []string
	for _, u := range us {
		out = append(out, u.id)
	}
	return out
}

// startGroup has the host start a call to the first n guests and returns the call id.
func (c *crew) startGroup(n int) string {
	c.r.t.Helper()
	c.starts++
	id := fmt.Sprintf("g-%d-%d", n, c.starts)
	c.hp.send(msg{"type": "call.start", "id": id, "to_user_ids": ids(c.people[:n])})
	reply := c.hp.expect("call.state")
	if reply["state"] != "ringing" || reply["kind"] != "group" || reply["reply_to"] != id {
		c.r.t.Fatalf("start: %v", reply)
	}
	c.hp.expect("call.participants")
	callID := reply["call_id"].(string)
	for i := 0; i < n; i++ {
		in := c.phones[i].expect("call.incoming")
		if in["call_id"] != callID || in["kind"] != "group" {
			c.r.t.Fatalf("incoming: %v", in)
		}
	}
	return callID
}

func people(m msg) map[string]string {
	out := map[string]string{}
	for _, p := range m["participants"].([]any) {
		pm := p.(map[string]any)
		out[pm["user_id"].(string)] = pm["status"].(string)
	}
	return out
}

func TestHelloListsTheGroupCapabilityOnlyWhenTheServerHasItOn(t *testing.T) {
	r := newRig(t)
	a := r.user("alice")
	if _, ok := r.onlineWith(a, "group"); fmt.Sprint(ok["server_caps"]) != "[]" {
		t.Fatalf("flag off: %v", ok)
	}
	r.srv.GroupCalls = true
	if _, ok := r.onlineWith(a, "group"); fmt.Sprint(ok["server_caps"]) != "[group]" {
		t.Fatalf("flag on: %v", ok)
	}
}

func TestAGroupCallRingsEveryoneAndTheHostSeesWhoIsIn(t *testing.T) {
	c := newGroupRig(t, 3)
	callID := c.startGroup(3)

	// the first person to accept makes it active; the host and that person get the same snapshot
	c.phones[0].send(msg{"type": "call.accept", "id": "a1", "call_id": callID})
	reply := c.phones[0].expect("call.state")
	if reply["state"] != "active" || reply["reply_to"] != "a1" || reply["kind"] != "group" {
		t.Fatalf("%v", reply)
	}
	mine := c.phones[0].expect("call.participants")
	theirs := c.hp.expect("call.participants")
	if mine["version"] != theirs["version"] || theirs["state"] != "active" || theirs["host_id"] != c.host.id {
		t.Fatalf("%v %v", mine, theirs)
	}
	got := people(theirs)
	if got[c.host.id] != "joined" || got[c.people[0].id] != "joined" || got[c.people[1].id] != "invited" || len(got) != 4 {
		t.Fatalf("%v", got)
	}
	c.phones[1].quiet() // still ringing: nothing but the ring itself

	// decline: the host sees the person gone; the decliner gets only the reply
	c.phones[1].send(msg{"type": "call.decline", "id": "d1", "call_id": callID})
	c.phones[1].expect("call.state")
	snap := c.hp.expect("call.participants")
	if _, in := people(snap)[c.people[1].id]; in {
		t.Fatalf("a declined invitation is not in the snapshot: %v", people(snap))
	}
	c.phones[0].expect("call.participants")
}

func TestLeavingHandsTheHostToTheLongestJoinedAndTheLastLeaverEndsTheCallForTheRinging(t *testing.T) {
	c := newGroupRig(t, 2)
	callID := c.startGroup(2)
	c.phones[0].send(msg{"type": "call.accept", "id": "a1", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	c.hp.expect("call.participants")

	c.hp.send(msg{"type": "call.leave", "id": "l1", "call_id": callID})
	if st := c.hp.expect("call.state"); st["state"] != "active" || st["reply_to"] != "l1" {
		t.Fatalf("%v", st)
	}
	snap := c.phones[0].expect("call.participants")
	if snap["host_id"] != c.people[0].id {
		t.Fatalf("the host handed over: %v", snap)
	}

	c.phones[0].send(msg{"type": "call.leave", "id": "l2", "call_id": callID})
	c.phones[0].state(callID, "ended", "completed")
	// the person who was still ringing is told the ring is over
	if st := c.phones[1].expect("call.state"); st["state"] != "ended" || st["end_reason"] != "cancelled" || st["kind"] != "group" {
		t.Fatalf("%v", st)
	}
}

func TestTheHostCancelsAGroupRingNobodyAnswered(t *testing.T) {
	c := newGroupRig(t, 2)
	pushed := &fakePush{}
	c.r.srv.Push = pushed
	callID := c.startGroup(2)
	if len(pushed.rung) != 2 {
		t.Fatalf("each invitee is pushed to: %v", pushed.to)
	}
	c.hp.send(msg{"type": "call.cancel", "id": "x1", "call_id": callID})
	c.hp.state(callID, "ended", "cancelled")
	for _, p := range c.phones {
		if st := p.expect("call.state"); st["end_reason"] != "cancelled" {
			t.Fatalf("%v", st)
		}
	}
	cancelled := 0
	for _, m := range pushed.rung {
		if m.Cancelled {
			cancelled++
		}
	}
	if cancelled != 2 {
		t.Fatalf("both phones are told to stop ringing: %+v", pushed.rung)
	}
	for _, m := range pushed.rung {
		if m.CallerName == "" {
			t.Fatalf("a phone ignores a push without a caller's name: %+v", m)
		}
	}

	// once somebody answered there is nothing to cancel
	callID = c.startGroup(2)
	c.phones[0].send(msg{"type": "call.accept", "id": "a2", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	c.hp.expect("call.participants")
	c.hp.send(msg{"type": "call.cancel", "id": "x2", "call_id": callID})
	if e := c.hp.expect("error"); e["code"] != "bad_request" {
		t.Fatalf("%v", e)
	}
}

func TestARetriedGroupStartRingsAgainButPushesOnce(t *testing.T) {
	c := newGroupRig(t, 2)
	pushed := &fakePush{}
	c.r.srv.Push = pushed
	c.startGroup(2)
	c.hp.send(msg{"type": "call.start", "id": "g-2-1", "to_user_ids": ids(c.people[:2])})
	c.hp.expect("call.state")
	c.hp.expect("call.participants")
	for _, p := range c.phones {
		p.expect("call.incoming")
	}
	if len(pushed.rung) != 2 {
		t.Fatalf("a retry must not push again: %v", pushed.to)
	}
}

func TestWrongRequestsGetTheirOwnErrorCodes(t *testing.T) {
	c := newGroupRig(t, 3)
	r := c.r
	send := func(p *phone, m msg) msg {
		p.send(m)
		return p.expect("error")
	}
	cases := []struct {
		name string
		m    msg
		code string
	}{
		{"one person", msg{"type": "call.start", "id": "e1", "to_user_ids": ids(c.people[:1])}, "bad_request"},
		{"both fields", msg{"type": "call.start", "id": "e2", "to_user_id": c.people[0].id, "to_user_ids": ids(c.people[:2])}, "bad_request"},
		{"ten people", msg{"type": "call.start", "id": "e3", "to_user_ids": append(ids(c.people), make([]string, 7)...)}, "too_many_invitees"},
		{"no id", msg{"type": "call.start", "to_user_ids": ids(c.people[:2])}, "bad_request"},
	}
	for _, tc := range cases {
		if e := send(c.hp, tc.m); e["code"] != tc.code {
			t.Errorf("%s: %v", tc.name, e)
		}
	}
	// a stranger among the invitees is not_connected, however busy or unknown they are
	stranger := r.user("stranger")
	if e := send(c.hp, msg{"type": "call.start", "id": "e4", "to_user_ids": []string{c.people[0].id, stranger.id}}); e["code"] != "not_connected" {
		t.Errorf("%v", e)
	}
	// a stranger with an old app must not be told to update: that would show they exist and which app they run
	strangerOld := r.user("strangeold")
	r.online(strangerOld)
	if e := send(c.hp, msg{"type": "call.start", "id": "e4b", "to_user_ids": []string{c.people[0].id, strangerOld.id}}); e["code"] != "not_connected" {
		t.Errorf("a stranger learns nothing about the app: %v", e)
	}
	// an app that did not say "group" cannot send group requests
	old, _ := r.online(r.user("oldie"))
	if e := send(old, msg{"type": "call.start", "id": "e5", "to_user_ids": ids(c.people[:2])}); e["code"] != "bad_request" {
		t.Errorf("%v", e)
	}

	callID := c.startGroup(2)
	if e := send(c.hp, msg{"type": "call.end", "id": "e6", "call_id": callID}); e["code"] != "wrong_kind" {
		t.Errorf("a group call is left, not ended: %v", e)
	}
	// and the other way round
	a, b := r.pair("annie", "bobby")
	ap, _ := r.onlineWith(a, "group")
	bp, _ := r.onlineWith(b, "group")
	one := ring(t, ap, bp, b, "o1")
	if e := send(ap, msg{"type": "call.leave", "id": "e7", "call_id": one}); e["code"] != "wrong_kind" {
		t.Errorf("%v", e)
	}
}

func TestWithTheFlagOffGroupRequestsAreRefusedAndOneToOneWorksAsBefore(t *testing.T) {
	r := newRig(t)
	a, b := r.pair("annie", "bobby")
	c := r.user("carol")
	r.link(a, c)
	ap, _ := r.onlineWith(a, "group")
	bp, _ := r.online(b)
	ap.send(msg{"type": "call.start", "id": "g", "to_user_ids": []string{b.id, c.id}})
	if e := ap.expect("error"); e["code"] != "unavailable" {
		t.Fatalf("%v", e)
	}
	ap.send(msg{"type": "call.invite", "id": "i", "call_id": c.id, "user_id": b.id})
	if e := ap.expect("error"); e["code"] != "unavailable" {
		t.Fatalf("%v", e)
	}
	ap.send(msg{"type": "call.leave", "id": "l", "call_id": c.id})
	if e := ap.expect("error"); e["code"] != "unavailable" {
		t.Fatalf("%v", e)
	}
	id := ring(t, ap, bp, b, "o1")
	bp.send(msg{"type": "call.accept", "id": "a", "call_id": id})
	bp.expect("call.state")
}

func TestAnOldAppIsNeverRungForAGroupAndTheInviterIsToldToUpdate(t *testing.T) {
	c := newGroupRig(t, 2)
	oldUser := c.r.user("oldie")
	c.r.link(c.host, oldUser)
	op, _ := c.r.online(oldUser) // hello without caps

	c.hp.send(msg{"type": "call.start", "id": "o1", "to_user_ids": []string{c.people[0].id, oldUser.id}})
	e := c.hp.expect("error")
	if e["code"] != "update_required" || e["reply_to"] != "o1" || fmt.Sprint(e["users"]) != "["+oldUser.id+"]" {
		t.Fatalf("%v", e)
	}
	op.quiet()
	c.phones[0].quiet()
	// nothing was created: the host is free to start another call
	c.startGroup(2)
}

func TestAnOldAppStaysSilentEvenIfAGroupMessageIsAimedAtIt(t *testing.T) {
	c := newGroupRig(t, 2)
	oldUser := c.r.user("oldie")
	c.r.link(c.host, oldUser)
	op, _ := c.r.online(oldUser)
	callID := c.startGroup(2)
	// put the old app into the call behind the server's back, as a race or a later downgrade could
	if _, _, err := c.r.store.Invite(context.Background(), callID, c.host.id, oldUser.id); err != nil {
		t.Fatal(err)
	}
	c.phones[0].send(msg{"type": "call.accept", "id": "a", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	c.hp.expect("call.participants")
	c.phones[1].quiet()
	c.r.srv.ring(context.Background(), c.host.id, callID, oldUser.id, true) // the ring of that invite, sent late
	c.r.srv.tell().snapshot(context.Background(), callID)
	op.quiet()
	c.r.hub.Send(oldUser.id, msg{"type": "ping-test"}) // the plain channel still works: it is the group one that is closed
	if m := op.next(); m["type"] != "ping-test" {
		t.Fatalf("%v", m)
	}
}

func TestAnAppRegisteredBelowTheMinimumVersionCannotBeInvitedWhileOffline(t *testing.T) {
	c := newGroupRig(t, 1)
	c.r.srv.GroupMinAppVersion = "1.4.0+12"
	for i, tc := range []struct {
		version string
		refused bool
	}{{"1.3.9+99", true}, {"1.4.0+11", true}, {"1.4.0+12", false}, {"1.10.0+1", false}, {"", false}} {
		u := c.r.user(fmt.Sprintf("offl%d", i))
		c.r.link(c.host, u)
		if tc.version != "" {
			c.r.pool.Exec(context.Background(), "INSERT INTO devices (user_id, push_token, app_version) VALUES ($1, $2, $3)", u.id, "tok"+u.id, tc.version)
		}
		c.hp.send(msg{"type": "call.start", "id": fmt.Sprint("v", i), "to_user_ids": []string{c.people[0].id, u.id}})
		m := c.hp.next()
		if tc.refused != (m["code"] == "update_required") {
			t.Fatalf("version %q refused=%v: %v", tc.version, tc.refused, m)
		}
		if !tc.refused { // a real call now: end it so the next case can start
			c.hp.expect("call.participants")
			c.phones[0].expect("call.incoming")
			c.hp.send(msg{"type": "call.cancel", "id": fmt.Sprint("c", i), "call_id": m["call_id"]})
			c.hp.expect("call.state")
			c.phones[0].expect("call.state")
		}
	}
}

func TestAnInviteAddsAPersonAndAOneToOneCallBecomesAGroup(t *testing.T) {
	r := newRig(t)
	r.srv.GroupCalls = true
	a, b := r.pair("annie", "bobby")
	cc := r.user("carol")
	r.link(a, cc)
	ap, _ := r.onlineWith(a, "group")
	bp, _ := r.onlineWith(b, "group")
	cp, _ := r.onlineWith(cc, "group")

	id := ring(t, ap, bp, b, "o1")
	bp.send(msg{"type": "call.accept", "id": "acc", "call_id": id})
	bp.expect("call.state")
	ap.expect("call.state")
	// a call is invited into only once its media runs
	if _, err := r.pool.Exec(context.Background(), "UPDATE calls SET state = 'active' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	// inviting Carol makes it a group call
	ap.send(msg{"type": "call.invite", "id": "i1", "call_id": id, "user_id": cc.id})
	if st := ap.expect("call.state"); st["kind"] != "group" || st["reply_to"] != "i1" {
		t.Fatalf("%v", st)
	}
	if in := cp.expect("call.incoming"); in["call_id"] != id || in["kind"] != "group" {
		t.Fatalf("%v", in)
	}
	snap := ap.expect("call.participants")
	if got := people(snap); got[a.id] != "joined" || got[b.id] != "joined" || got[cc.id] != "invited" {
		t.Fatalf("%v", got)
	}
	bp.expect("call.participants")

	// a repeat changes nothing and rings nobody again
	ap.send(msg{"type": "call.invite", "id": "i2", "call_id": id, "user_id": cc.id})
	ap.expect("call.state")
	cp.quiet()
}

func TestInvitingSomeoneWhoseAppCannotDoGroupsLeavesTheOneToOneCallAlone(t *testing.T) {
	r := newRig(t)
	r.srv.GroupCalls = true
	a, b := r.pair("annie", "bobby")
	cc := r.user("carol")
	r.link(a, cc)
	ap, _ := r.onlineWith(a, "group")
	bp, _ := r.online(b) // the person in the 1:1 call has an old app
	cp, _ := r.onlineWith(cc, "group")
	id := ring(t, ap, bp, b, "o1")
	bp.send(msg{"type": "call.accept", "id": "acc", "call_id": id})
	bp.expect("call.state")
	ap.expect("call.state")
	ap.send(msg{"type": "call.invite", "id": "i1", "call_id": id, "user_id": cc.id})
	e := ap.expect("error")
	if e["code"] != "update_required" || fmt.Sprint(e["users"]) != "["+b.id+"]" {
		t.Fatalf("%v", e)
	}
	cp.quiet()
	bp.quiet()
	if k, _ := r.store.KindFor(context.Background(), id, a.id); k != "direct" {
		t.Fatalf("the call stays a 1:1 call, got %q", k)
	}
}

func TestACallThatIsFullRefusesTheNextInviteAndTheServerCapRefusesTheStart(t *testing.T) {
	c := newGroupRig(t, 9)
	callID := c.startGroup(9)
	extra := c.r.user("extra")
	c.r.link(c.host, extra)
	c.hp.send(msg{"type": "call.invite", "id": "i1", "call_id": callID, "user_id": extra.id})
	if e := c.hp.expect("error"); e["code"] != "call_full" {
		t.Fatalf("%v", e)
	}

	c2 := newGroupRig(t, 3)
	c2.r.store.MaxPeople = 3
	c2.hp.send(msg{"type": "call.start", "id": "s1", "to_user_ids": ids(c2.people[:3])})
	if e := c2.hp.expect("error"); e["code"] != "server_busy" {
		t.Fatalf("%v", e)
	}
	for _, p := range c2.phones {
		p.quiet()
	}
}

func TestInviteAndGroupStartAreRateLimited(t *testing.T) {
	c := newGroupRig(t, 2)
	// 5 group starts a minute: one real, four refused for being in a call, the sixth is cut off before anything else
	for i := 0; i < 5; i++ {
		c.hp.send(msg{"type": "call.start", "id": fmt.Sprint("s", i), "to_user_ids": ids(c.people[:2])})
	}
	c.hp.send(msg{"type": "call.start", "id": "s6", "to_user_ids": ids(c.people[:2])})
	for {
		m := c.hp.next()
		if m["reply_to"] == "s6" {
			if m["code"] != "rate_limited" {
				t.Fatalf("%v", m)
			}
			break
		}
	}
}

func TestInvitesAreLimitedToTenAMinute(t *testing.T) {
	c := newGroupRig(t, 2)
	callID := c.startGroup(2)
	for i := 0; i < 10; i++ {
		c.hp.send(msg{"type": "call.invite", "id": fmt.Sprint("i", i), "call_id": callID, "user_id": c.people[0].id})
		c.hp.expect("call.state")
	}
	c.hp.send(msg{"type": "call.invite", "id": "i11", "call_id": callID, "user_id": c.people[0].id})
	if e := c.hp.expect("error"); e["code"] != "rate_limited" {
		t.Fatalf("%v", e)
	}
}

func TestACameBackPhoneAndTheHTTPEndpointShowTheGroupCallToItsPeopleOnly(t *testing.T) {
	c := newGroupRig(t, 2)
	callID := c.startGroup(2)
	c.phones[0].send(msg{"type": "call.accept", "id": "a", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	c.hp.expect("call.participants")

	_, ok := c.r.onlineWith(c.people[0], "group") // a second connection replaces the first
	open, _ := ok["open_call"].(map[string]any)
	if open == nil || open["call_id"] != callID || open["kind"] != "group" || open["state"] != "active" || len(open["participants"].([]any)) != 3 {
		t.Fatalf("hello.ok shows the group call: %v", ok)
	}
	// the same phone without the capability is not shown a group snapshot it cannot read
	if _, ok := c.r.onlineWith(c.people[1]); ok["open_call"] != nil {
		t.Fatalf("an old app is shown nothing: %v", ok)
	}

	get := func(token string) (int, string) {
		req, _ := http.NewRequest("GET", c.r.http.URL+"/v1/calls/"+callID, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var sb strings.Builder
		buf := make([]byte, 4096)
		n, _ := resp.Body.Read(buf)
		sb.Write(buf[:n])
		return resp.StatusCode, sb.String()
	}
	if code, body := get(c.host.token); code != 200 || !strings.Contains(body, `"kind":"group"`) || !strings.Contains(body, `"participants"`) {
		t.Fatalf("%d %s", code, body)
	}
	stranger := c.r.user("stranger")
	if code, _ := get(stranger.token); code != 404 {
		t.Fatalf("a stranger gets 404, got %d", code)
	}
}

func TestTheSweeperTellsTheHostAndTheInviteeWhoseRingRanOut(t *testing.T) {
	c := newGroupRig(t, 2)
	callID := c.startGroup(2)
	c.phones[0].send(msg{"type": "call.accept", "id": "a", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	c.hp.expect("call.participants")

	if _, err := c.r.pool.Exec(context.Background(),
		"UPDATE call_participants SET invite_deadline = now() - interval '1 second' WHERE call_id = $1 AND user_id = $2", callID, c.people[1].id); err != nil {
		t.Fatal(err)
	}
	sw := &Sweeper{Calls: c.r.store, Notify: c.r.hub}
	if n, err := sw.Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if st := c.phones[1].expect("call.state"); st["state"] != "ended" || st["end_reason"] != "missed" || st["call_id"] != callID {
		t.Fatalf("%v", st)
	}
	for _, p := range []*phone{c.hp, c.phones[0]} {
		snap := p.expect("call.participants")
		if _, in := people(snap)[c.people[1].id]; in {
			t.Fatalf("%v", people(snap))
		}
	}
	// nothing is due now: a second sweep says nothing to anyone
	if n, _ := sw.Sweep(context.Background()); n != 0 {
		t.Fatalf("%d", n)
	}
	c.hp.quiet()
}

func TestTheSweeperEndsATooOldCallAndTellsEveryoneWhoWasIn(t *testing.T) {
	c := newGroupRig(t, 2)
	rooms := &fakeRooms{}
	callID := c.startGroup(2)
	c.phones[0].send(msg{"type": "call.accept", "id": "a", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	c.hp.expect("call.participants")
	c.r.pool.Exec(context.Background(), "UPDATE calls SET created_at = now() - interval '9 hours' WHERE id = $1", callID)
	sw := &Sweeper{Calls: c.r.store, Notify: c.r.hub, Rooms: rooms}
	if n, err := sw.Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	for i, p := range []*phone{c.hp, c.phones[0], c.phones[1]} {
		want := "completed"
		if i == 2 {
			want = "cancelled" // still being rung: the phone stops ringing
		}
		if st := p.expect("call.state"); st["state"] != "ended" || st["end_reason"] != want {
			t.Fatalf("%d: %v", i, st)
		}
	}
	var room string
	c.r.pool.QueryRow(context.Background(), "SELECT media_room FROM calls WHERE id = $1", callID).Scan(&room)
	if room == "" || !slices.Contains(rooms.closed, room) {
		t.Fatalf("the media room %q is closed: %v", room, rooms.closed)
	}
}
