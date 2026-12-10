// Package push wakes a phone whose app is closed when someone calls it. The sender is an interface so
// that tests, and the day Firebase is closed, do not touch the call logic.
package push

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

type Message struct {
	CallID     string
	CallerName string
	ExpiresAt  time.Time
	// Cancelled says the ring is over without an answer: the phone stops ringing and shows a missed call.
	Cancelled bool
}

type Sender interface {
	// Send returns ErrTokenGone when the phone's token will never work again.
	Send(ctx context.Context, token string, m Message) error
}

// ErrTokenGone means the app was uninstalled or its token replaced: the stored token is useless.
var ErrTokenGone = errors.New("push token is no longer valid")

type Tokens interface {
	// Token returns the user's push token, or "" if the user has no registered phone.
	Token(ctx context.Context, userID string) (string, error)
	Forget(ctx context.Context, token string) error
}

// Ringer sends the push for a new call. It never delays the caller: the push is sent in the background.
type Ringer struct {
	Tokens  Tokens
	Sender  Sender
	Timeout time.Duration

	sending sync.WaitGroup
}

func (r *Ringer) Ring(calleeID string, m Message) {
	r.sending.Add(1)
	go func() {
		defer r.sending.Done()
		r.ring(calleeID, m)
	}()
}

func (r *Ringer) Wait() { r.sending.Wait() }

func (r *Ringer) ring(calleeID string, m Message) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	token, err := r.Tokens.Token(ctx, calleeID)
	if err != nil {
		log.Printf("push: could not look up the phone: %v", err)
		return
	}
	if token == "" {
		return
	}
	// Errors never carry the token: it is a credential for waking that phone.
	switch err := r.Sender.Send(ctx, token, m); {
	case err == nil:
		log.Printf("push: sent")
	case errors.Is(err, ErrTokenGone):
		if ferr := r.Tokens.Forget(ctx, token); ferr != nil {
			log.Printf("push: could not remove a dead token: %v", ferr)
			return
		}
		log.Printf("push: a phone's token is no longer valid, its device was removed")
	default:
		log.Printf("push: not sent: %v", err)
	}
}
