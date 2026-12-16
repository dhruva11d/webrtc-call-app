package events

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// T-COMP-01 and T-PROTO-01 on the Go side. The Dart and TypeScript apps read the same files in their own tests (G4, G5).

func TestTheRecordedOneToOneLogGetsIdenticalRepliesWhetherGroupsAreOffOrOnAndWithOrWithoutCaps(t *testing.T) {
	cases := []struct {
		name string
		on   bool
		caps []string
	}{
		{"groups off, an old app", false, nil},
		{"groups on, an old app", true, nil},
		{"groups on, a new app", true, []string{"group", "slots"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.srv.GroupCalls = tc.on
			replayDirectLog(t, r, func(u user) *phone { p, _ := r.onlineWith(u, tc.caps...); return p })
		})
	}
}

func readFixture(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../testdata/protocol/group", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if m["v"] != float64(1) || m["type"] == nil {
		t.Fatalf("%s: every message has v and type", name)
	}
	return m
}

// sameShape says whether two messages have the same fields with the same kinds of values. A null matches anything,
// because a seat is a number for one person and null for another; arrays are compared by their first element.
func sameShape(got, want any, path string) string {
	if got == nil || want == nil {
		return ""
	}
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return path + ": not an object"
		}
		var gk, wk []string
		for k := range g {
			gk = append(gk, k)
		}
		for k := range w {
			wk = append(wk, k)
		}
		sort.Strings(gk)
		sort.Strings(wk)
		if !reflect.DeepEqual(gk, wk) {
			return path + ": fields " + strings.Join(gk, ",") + " but the fixture has " + strings.Join(wk, ",")
		}
		for _, k := range wk {
			if e := sameShape(g[k], w[k], path+"."+k); e != "" {
				return e
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok {
			return path + ": not a list"
		}
		if len(g) > 0 && len(w) > 0 {
			return sameShape(g[0], w[0], path+"[0]")
		}
	default:
		if reflect.TypeOf(got) != reflect.TypeOf(want) {
			return path + ": different kind of value"
		}
	}
	return ""
}

func TestTheGroupFixturesAreWhatTheServerReallySends(t *testing.T) {
	c := newGroupRig(t, 3)
	r := c.r
	got := map[string]msg{}

	// an invitee with an old app: update_required
	oldUser := r.user("oldie")
	r.link(c.host, oldUser)
	r.online(oldUser)
	c.hp.send(msg{"type": "call.start", "id": "u1", "to_user_ids": []string{c.people[0].id, oldUser.id}})
	got["server_error_update_required"] = c.hp.expect("error")

	// a start where one invitee is busy in another call: the reply lists them
	busy := r.user("busyone")
	friend := r.user("friend")
	r.link(c.host, busy)
	r.link(busy, friend)
	if _, err := r.store.Start(t.Context(), "pre", friend.id, busy.id); err != nil {
		t.Fatal(err)
	}
	c.hp.send(msg{"type": "call.start", "id": "7d1c", "to_user_ids": []string{c.people[0].id, c.people[1].id, busy.id}})
	got["server_call_state"] = c.hp.expect("call.state")
	c.hp.expect("call.participants")
	got["server_call_incoming"] = c.phones[0].expect("call.incoming")
	c.phones[1].expect("call.incoming")
	callID := got["server_call_state"]["call_id"].(string)

	c.phones[0].send(msg{"type": "call.accept", "id": "a1", "call_id": callID})
	c.phones[0].expect("call.state")
	got["server_call_participants"] = c.phones[0].expect("call.participants")
	_, got["server_hello_ok"] = r.onlineWith(c.people[0], "group", "slots")

	for name, m := range got {
		if e := sameShape(map[string]any(m), readFixture(t, name), name); e != "" {
			t.Errorf("%s", e)
		}
	}
	if got["server_call_state"]["busy"] == nil {
		t.Errorf("the busy invitee is listed: %v", got["server_call_state"])
	}
	// the request fixtures are what the server reads: they parse into the inbound message with every field in place
	for name, check := range map[string]func(inbound) bool{
		"client_hello":       func(m inbound) bool { return len(m.Caps) == 2 && m.AccessToken != "" },
		"client_call_start":  func(m inbound) bool { return len(m.ToUserIDs) == 3 && m.ID != "" },
		"client_call_invite": func(m inbound) bool { return m.CallID != "" && m.UserID != "" && m.ID != "" },
		"client_call_leave":  func(m inbound) bool { return m.CallID != "" && m.ID != "" },
	} {
		b, err := os.ReadFile(filepath.Join("../../testdata/protocol/group", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var m inbound
		if err := json.Unmarshal(b, &m); err != nil || !check(m) {
			t.Errorf("%s does not parse into what the server reads: %+v %v", name, m, err)
		}
		readFixture(t, name)
	}
}
