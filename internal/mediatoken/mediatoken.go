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

// name is the user id without dashes: 32 characters, which the SFU accepts.
func name(userID string) string { return strings.ReplaceAll(strings.ToLower(userID), "-", "") }

func (i *Issuer) For(room, userID, peerID string) Info {
	me := name(userID)
	return Info{
		SFUURL:    i.sfuURL,
		Token:     i.auth.CallToken(room, me, i.TTL),
		Room:      room,
		PublishAs: me,
		Watch:     []string{name(peerID)},
	}
}
