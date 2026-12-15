package simulcast

import (
	"encoding/json"
	"github.com/pion/rtp"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"call-app/internal/roomauth"
)

func newRooms() *roomSet { return &roomSet{regs: map[string]*simRegistry{}} }

func TestSameRoomAndUserShareOneRegistryOthersDoNot(t *testing.T) {
	rs := newRooms()
	a, a2, b, c := rs.get("r1", "alice"), rs.get("r1", "alice"), rs.get("r1", "bob"), rs.get("r2", "alice")
	if a != a2 {
		t.Fatal("same room and user must resolve to the same registry")
	}
	if a == b || a == c {
		t.Fatal("different user or room must get its own registry")
	}
}

func TestNewPublisherOnlyResetsItsOwnLayers(t *testing.T) {
	rs := newRooms()
	alice, bob := rs.get("r", "alice"), rs.get("r", "bob")
	alice.setLayer("f", &simLayer{})
	bob.setLayer("f", &simLayer{})
	alice.newPublisher()
	if len(alice.layers) != 0 {
		t.Fatal("alice reconnecting must clear her own layers")
	}
	if len(bob.layers) != 1 {
		t.Fatal("alice reconnecting must not touch bob's layers")
	}
}

func TestDropPublisherRemovesOnlyThatConnectionsLayers(t *testing.T) {
	r := newRegistry()
	old, fresh := &webrtc.PeerConnection{}, &webrtc.PeerConnection{}
	r.setLayer("q", &simLayer{pc: old})
	r.setLayer("h", &simLayer{pc: old})
	r.dropPublisher(fresh)
	if len(r.layers) != 2 {
		t.Fatal("a connection that is not the publisher must not remove layers")
	}
	r.setLayer("q", &simLayer{pc: fresh})
	r.dropPublisher(old)
	if len(r.layers) != 1 || r.layers["q"].pc != fresh {
		t.Fatal("a reconnected publisher's layers must survive the old connection closing")
	}
	r.dropPublisher(fresh)
	if len(r.layers) != 0 {
		t.Fatal("the publisher's own close must clear its layers")
	}
}

func TestLiveListsOnlyPublishersWithLayersInThatRoom(t *testing.T) {
	rs := newRooms()
	rs.get("r", "bob").setLayer("q", &simLayer{})
	rs.get("r", "alice").setLayer("q", &simLayer{})
	rs.get("r", "idle")
	rs.get("other", "carol").setLayer("q", &simLayer{})
	got := rs.live("r")
	if len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("want [alice bob], got %v", got)
	}
}

func TestFindSubSearchesEveryRegistry(t *testing.T) {
	rs := newRooms()
	s := &simSub{id: "abc"}
	rs.get("r", "bob").subs["abc"] = s
	if rs.findSub("abc") != s {
		t.Fatal("a viewer of any publisher must be found by id")
	}
	if rs.findSub("nope") != nil {
		t.Fatal("unknown id must not be found")
	}
}

func TestRoomAndUserDefaultsAndValidation(t *testing.T) {
	cases := []struct {
		url        string
		room, user string
		ok         bool
	}{
		{"/x", "default", "main", true},
		{"/x?room=r1&user=alice", "r1", "alice", true},
		{"/x?room=a/b&user=alice", "", "", false},
		{"/x?room=r1&user=" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "", "", false},
		{"/x?room=r1&user=sp%20ace", "", "", false},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.url, nil)
		room, user, ok := roomAndUser(req, "user")
		if ok != c.ok || (ok && (room != c.room || user != c.user)) {
			t.Errorf("%s: got %q %q %v", c.url, room, user, ok)
		}
	}
}

func TestRoomHandlerReportsLivePublishers(t *testing.T) {
	old := rooms
	rooms = newRooms()
	defer func() { rooms = old }()
	rooms.get("demo", "alice").setLayer("q", &simLayer{})
	w := httptest.NewRecorder()
	RoomHandler(nil)(w, httptest.NewRequest(http.MethodGet, "/simulcast-room?room=demo", nil))
	var out struct {
		Room       string   `json:"room"`
		Publishers []string `json:"publishers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Room != "demo" || len(out.Publishers) != 1 || out.Publishers[0] != "alice" {
		t.Fatalf("unexpected body %s", w.Body.String())
	}
	bad := httptest.NewRecorder()
	RoomHandler(nil)(bad, httptest.NewRequest(http.MethodGet, "/simulcast-room?room=a%2Fb", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid room name must be 400, got %d", bad.Code)
	}
}

func TestHandlersDenyRequestsWithoutAValidToken(t *testing.T) {
	a, err := roomauth.New("0123456789abcdef-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]http.HandlerFunc{
		"room list": RoomHandler(a),
		"subscribe": SubscribeHandler(a),
		"publish":   PublishHandler(nil, a),
	}
	for name, h := range cases {
		for _, tok := range []string{"", "bad", a.Sign(roomauth.RolePublish, "other", "x", time.Hour)} {
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest(http.MethodPost, "/x?room=demo&user=alice&from=alice&token="+tok, nil))
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s with token %q: want 401, got %d", name, tok, w.Code)
			}
		}
	}
	w := httptest.NewRecorder()
	RoomHandler(a)(w, httptest.NewRequest(http.MethodGet, "/x?room=demo&token="+a.Sign(roomauth.RoleSubscribe, "demo", "", time.Hour), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("a valid viewer token must list the room, got %d", w.Code)
	}
}

func TestViewerControlEndpointsNeedTheRoomsViewerToken(t *testing.T) {
	a, err := roomauth.New("0123456789abcdef-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	old := rooms
	rooms = newRooms()
	defer func() { rooms = old }()
	sub := &simSub{id: "0123456789abcdef0123456789abcdef", room: "demo"}
	rooms.get("demo", "alice").subs[sub.id] = sub
	good := a.Sign(roomauth.RoleSubscribe, "demo", "", time.Hour)
	wrongRoom := a.Sign(roomauth.RoleSubscribe, "other", "", time.Hour)
	pubTok := a.Sign(roomauth.RolePublish, "demo", "alice", time.Hour)

	handlers := map[string]http.HandlerFunc{
		"select": SelectHandler(a), "impair": ImpairHandler(a), "series": SeriesHandler(a), "stats": StatsHandler(a),
	}
	for name, h := range handlers {
		for label, tok := range map[string]string{"no token": "", "other room": wrongRoom, "publisher token": pubTok} {
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest(http.MethodPost, "/x?id="+sub.id+"&layer=q&cap=0&loss=0&token="+tok, nil))
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s with %s: want 401, got %d", name, label, w.Code)
			}
		}
	}
	w := httptest.NewRecorder()
	SeriesHandler(a)(w, httptest.NewRequest(http.MethodGet, "/x?id="+sub.id+"&token="+good, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("the right viewer token must be accepted, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	SeriesHandler(a)(w, httptest.NewRequest(http.MethodGet, "/x?id=unknown&token="+good, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("an unknown id must be 404, got %d", w.Code)
	}
}

func TestSubTagIsShortAndNeverTheWholeSecretID(t *testing.T) {
	s := &simSub{id: "0123456789abcdef0123456789abcdef"}
	if s.tag() != "01234567" {
		t.Fatalf("log tag must be the first 8 characters, got %q", s.tag())
	}
	if (&simSub{id: "ab"}).tag() != "ab" {
		t.Fatal("a short id must not panic")
	}
}

func TestKeyframeRequestsAreCountedPerKind(t *testing.T) {
	r := newRegistry()
	r.setLayer("f", &simLayer{pc: &webrtc.PeerConnection{}})
	defer func() { _ = recover() }()
	r.askKeyframe("nolayer", kfViewerPLI, "x")
	if r.keyframes[kfViewerPLI].Load() != 0 {
		t.Fatal("a request for a layer that does not exist must not be counted")
	}
}

func TestViewerPLIsAreRateLimitedButLayerSwitchesAreNot(t *testing.T) {
	r := newRegistry()
	sent := 0
	l := &simLayer{onKeyframe: func() { sent++ }}
	r.setLayer("f", l)
	for i := 0; i < 5; i++ {
		r.askKeyframe("f", kfViewerPLI, "test")
	}
	if sent != 1 {
		t.Fatalf("5 viewer PLIs in a row must forward 1, forwarded %d", sent)
	}
	if got := r.keyframes[kfSuppressed].Load(); got != 4 {
		t.Fatalf("want 4 suppressed, got %d", got)
	}
	r.askKeyframe("f", kfSelector, "switch")
	r.askKeyframe("f", kfSelector, "switch")
	if sent != 3 {
		t.Fatalf("layer-switch keyframes must never be limited, sent=%d", sent)
	}
	l.lastViewerPLI.Store(time.Now().Add(-2 * viewerPLIGap).UnixNano())
	r.askKeyframe("f", kfViewerPLI, "test")
	if sent != 4 {
		t.Fatalf("a PLI after the gap must be forwarded, sent=%d", sent)
	}
}

func TestAudioReachesOnlyViewersThatAskedForIt(t *testing.T) {
	r := newRegistry()
	got := 0
	withAudio := &simSub{audioWrite: func(*rtp.Packet) error { got++; return nil }}
	videoOnly := &simSub{}
	r.subs["a"], r.subs["b"] = withAudio, videoOnly
	r.dispatchAudio(&rtp.Packet{}, false)
	r.dispatchAudio(&rtp.Packet{}, false)
	if got != 2 {
		t.Fatalf("the audio viewer must get both packets, got %d", got)
	}
}

func TestARoomRefusesAThirdPublisherNameButNotAReturningOne(t *testing.T) {
	rs := newRooms()
	rs.max = 2
	if _, ok := rs.claim("call1", "alice"); !ok {
		t.Fatal("first publisher must be allowed")
	}
	if _, ok := rs.claim("call1", "bob"); !ok {
		t.Fatal("second publisher must be allowed")
	}
	if _, ok := rs.claim("call1", "carol"); ok {
		t.Fatal("a third name in a room of two must be refused")
	}
	if _, ok := rs.claim("call1", "alice"); !ok {
		t.Fatal("alice reconnecting after a network change must not be refused")
	}
	if _, ok := rs.claim("call2", "carol"); !ok {
		t.Fatal("another room has its own capacity")
	}
}

func TestViewersAskingForNamesDoNotUseUpTheRoom(t *testing.T) {
	rs := newRooms()
	rs.max = 2
	for _, name := range []string{"x", "y", "z"} {
		rs.get("call1", name) // what a viewer does when it asks to watch a name
	}
	if _, ok := rs.claim("call1", "alice"); !ok {
		t.Fatal("names that only viewers asked for must not count against the room")
	}
	if _, ok := rs.claim("call1", "bob"); !ok {
		t.Fatal("second publisher must still be allowed")
	}
}

func TestNoLimitByDefaultSoLabRoomsKeepWorking(t *testing.T) {
	rs := newRooms()
	for i := range 12 {
		if _, ok := rs.claim("lab", string(rune('a'+i))); !ok {
			t.Fatalf("publisher %d refused in an unlimited room", i)
		}
	}
}

func TestThePublishEndpointRefusesBadTicketsAndAThirdPublisherBeforeTouchingMedia(t *testing.T) {
	auth, err := roomauth.New("0123456789abcdef-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	SetRoomCapacity(2)
	defer SetRoomCapacity(0)
	handler := PublishHandler(nil, auth) // refused or malformed requests never reach the media API
	post := func(room, user, bearer string) int {
		req := httptest.NewRequest("POST", "/simulcast?room="+room+"&user="+user, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		handler(w, req)
		return w.Code
	}
	ticket := func(room, user string) string { return auth.CallToken(room, user, time.Minute) }

	if got := post("callx", "alice", ""); got != http.StatusUnauthorized {
		t.Fatalf("no ticket: %d", got)
	}
	if got := post("callx", "alice", ticket("callx", "bob")); got != http.StatusUnauthorized {
		t.Fatalf("a ticket for another name: %d", got)
	}
	if got := post("callx", "alice", ticket("othercall", "alice")); got != http.StatusUnauthorized {
		t.Fatalf("a ticket for another room: %d", got)
	}
	// Allowed requests get as far as reading the offer, which is empty here: 400, not 401 or 409.
	if got := post("callx", "alice", ticket("callx", "alice")); got != http.StatusBadRequest {
		t.Fatalf("first publisher: %d", got)
	}
	if got := post("callx", "bob", ticket("callx", "bob")); got != http.StatusBadRequest {
		t.Fatalf("second publisher: %d", got)
	}
	if got := post("callx", "carol", ticket("callx", "carol")); got != http.StatusConflict {
		t.Fatalf("a third publisher holding a perfectly valid ticket must be refused: %d", got)
	}
	if got := post("callx", "alice", ticket("callx", "alice")); got != http.StatusBadRequest {
		t.Fatalf("alice coming back must still be let in: %d", got)
	}
}
