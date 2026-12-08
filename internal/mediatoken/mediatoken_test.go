package mediatoken

import (
	"strings"
	"testing"

	"call-app/internal/roomauth"
)

const secret = "0123456789abcdef-test-secret"

const (
	ravi   = "11111111-2222-4333-8444-555555555555"
	meena  = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	room   = "0123456789abcdef0123456789abcdef"
	stolen = "ffffffffffffffffffffffffffffffff"
)

func TestATicketLetsOnePersonPublishAsThemselvesAndWatchTheOtherInOneRoomOnly(t *testing.T) {
	i, err := New(secret, "http://sfu.example:8090/")
	if err != nil {
		t.Fatal(err)
	}
	info := i.For(room, ravi, meena)
	if info.SFUURL != "http://sfu.example:8090" || info.Room != room || info.PublishAs != "11111111222243338444555555555555" {
		t.Fatalf("got %+v", info)
	}
	if len(info.Watch) != 1 || info.Watch[0] != "aaaaaaaabbbb4ccc8dddeeeeeeeeeeee" {
		t.Fatalf("watch: %v", info.Watch)
	}

	// What the SFU will check: the same code the SFU runs.
	sfu, _ := roomauth.New(secret)
	if err := sfu.Verify(info.Token, roomauth.RolePublish, room, info.PublishAs); err != nil {
		t.Fatalf("must publish as itself in its room: %v", err)
	}
	if err := sfu.Verify(info.Token, roomauth.RoleSubscribe, room, ""); err != nil {
		t.Fatalf("must watch its room: %v", err)
	}
	for name, c := range map[string][3]string{
		"publish as the other person": {roomauth.RolePublish, room, info.Watch[0]},
		"publish in another room":     {roomauth.RolePublish, stolen, info.PublishAs},
		"watch another room":          {roomauth.RoleSubscribe, stolen, ""},
	} {
		if sfu.Verify(info.Token, c[0], c[1], c[2]) == nil {
			t.Errorf("must not %s", name)
		}
	}
}

func TestEachPersonGetsADifferentTicketAndNamesFitTheSFU(t *testing.T) {
	i, _ := New(secret, "http://x")
	a, b := i.For(room, ravi, meena), i.For(room, meena, ravi)
	if a.Token == b.Token || a.PublishAs == b.PublishAs || a.Watch[0] != b.PublishAs || b.Watch[0] != a.PublishAs {
		t.Fatalf("%+v %+v", a, b)
	}
	for _, n := range []string{a.PublishAs, b.PublishAs} {
		if len(n) != 32 || strings.ContainsAny(n, "-") {
			t.Errorf("name %q must be 32 characters without dashes", n)
		}
	}
}

func TestNoSecretMeansNoTickets(t *testing.T) {
	if _, err := New("", "http://x"); err == nil {
		t.Fatal("an empty secret would make an open SFU look protected")
	}
	if _, err := New("short", "http://x"); err == nil {
		t.Fatal("a short secret must be refused")
	}
}
