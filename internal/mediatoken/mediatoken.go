// Package mediatoken issues the tickets that let a phone join the media room of its own call. A ticket
// names one room and one participant and lives for minutes (PRODUCT_DESIGN.md section 8.5).
package mediatoken

import (
	"fmt"
	"strings"
	"time"

	"call-app/internal/roomauth"
)

// Info is what a phone is given to join: PROTOCOL.md `call.accepted.media`.
type Info struct {
	SFUURL    string   `json:"sfu_url"`
	Token     string   `json:"token"`
	Room      string   `json:"room"`
	PublishAs string   `json:"publish_as"`
	Watch     []string `json:"watch"`
}

type Issuer struct {
	auth   *roomauth.Auth
	sfuURL string
	TTL    time.Duration
}

func New(secret, sfuURL string) (*Issuer, error) {
	if secret == "" {
		return nil, fmt.Errorf("a media secret is required: the SFU would accept anyone without one")
	}
	a, err := roomauth.New(secret)
	if err != nil {
		return nil, err
	}
	return &Issuer{auth: a, sfuURL: strings.TrimRight(sfuURL, "/"), TTL: 5 * time.Minute}, nil
}

// Name is what a person publishes as: the user id without dashes, 32 characters, which the SFU accepts.
func Name(userID string) string { return strings.ReplaceAll(strings.ToLower(userID), "-", "") }

// GroupInfo is the media block of a group call: no list of names, the slots of the downlink say who is where.
type GroupInfo struct {
	SFUURL    string `json:"sfu_url"`
	Token     string `json:"token"`
	Room      string `json:"room"`
	PublishAs string `json:"publish_as"`
	Seat      int    `json:"seat"`
	Slots     int    `json:"slots"`
}

// Slots is the number of audio and of video lines of a group downlink.
const Slots = 10

func (i *Issuer) ForGroup(room, userID string, seat int) GroupInfo {
	me := Name(userID)
	return GroupInfo{SFUURL: i.sfuURL, Token: i.auth.CallToken(room, me, i.TTL), Room: room, PublishAs: me, Seat: seat, Slots: Slots}
}

func (i *Issuer) For(room, userID, peerID string) Info {
	me := Name(userID)
	return Info{
		SFUURL:    i.sfuURL,
		Token:     i.auth.CallToken(room, me, i.TTL),
		Room:      room,
		PublishAs: me,
		Watch:     []string{Name(peerID)},
	}
}
