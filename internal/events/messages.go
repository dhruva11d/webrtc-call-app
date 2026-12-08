package events

import (
	"time"

	"call-app/internal/calls"
	"call-app/internal/mediatoken"
)

const version = 1

// inbound is every field a phone may send; which ones matter depends on type.
type inbound struct {
	V           int    `json:"v"`
	Type        string `json:"type"`
	ID          string `json:"id"`
	AccessToken string `json:"access_token"`
	ToUserID    string `json:"to_user_id"`
	CallID      string `json:"call_id"`
	State       string `json:"state"`
	Muted       bool   `json:"muted"`
	CameraOff   bool   `json:"camera_off"`
}

type person struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// callState is call.state, and also the reply to a request (then reply_to is set). end_reason is
// absent until the call has ended.
type callState struct {
	V         int    `json:"v"`
	Type      string `json:"type"`
	ReplyTo   string `json:"reply_to,omitempty"`
	CallID    string `json:"call_id"`
	State     string `json:"state"`
	EndReason string `json:"end_reason,omitempty"`
}

func stateOf(c calls.Call, replyTo string) callState {
	return callState{V: version, Type: "call.state", ReplyTo: replyTo, CallID: c.ID, State: c.State, EndReason: c.EndReason}
}

type incoming struct {
	V         int       `json:"v"`
	Type      string    `json:"type"`
	CallID    string    `json:"call_id"`
	From      person    `json:"from"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ringing struct {
	V      int    `json:"v"`
	Type   string `json:"type"`
	CallID string `json:"call_id"`
}

type peerState struct {
	V         int    `json:"v"`
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Muted     bool   `json:"muted"`
	CameraOff bool   `json:"camera_off"`
}

type helloOK struct {
	V        int       `json:"v"`
	Type     string    `json:"type"`
	OpenCall *callJSON `json:"open_call"`
}

type failure struct {
	V       int    `json:"v"`
	Type    string `json:"type"`
	ReplyTo string `json:"reply_to,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

func fail(replyTo, code, message string) failure {
	return failure{V: version, Type: "error", ReplyTo: replyTo, Code: code, Message: message}
}

// callJSON is the call object of PROTOCOL.md section 2, as the person asking sees it.
type callJSON struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	EndReason string     `json:"end_reason,omitempty"`
	Role      string     `json:"role"`
	Peer      person     `json:"peer"`
	Deadline  *time.Time `json:"deadline,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

func viewJSON(v calls.View) *callJSON {
	return &callJSON{ID: v.ID, State: v.State, EndReason: v.EndReason, Role: v.Role,
		Peer: person{ID: v.PeerID, DisplayName: v.PeerName}, Deadline: v.Deadline, CreatedAt: v.Created}
}

// accepted tells a person how to join the media room. Each person gets their own, with their own ticket.
type accepted struct {
	V      int             `json:"v"`
	Type   string          `json:"type"`
	CallID string          `json:"call_id"`
	Media  mediatoken.Info `json:"media"`
}
