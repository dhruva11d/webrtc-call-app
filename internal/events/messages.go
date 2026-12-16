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
	// Group calls (docs/group-call/06).
	Caps      []string `json:"caps"`
	ToUserIDs []string `json:"to_user_ids"`
	UserID    string   `json:"user_id"`
	Action    string   `json:"action"`
	// LinkToken is a key to a call: never logged.
	LinkToken string `json:"link_token"`
	// End-to-end encryption (docs/group-call/16). Envelopes are never logged.
	DeviceID string   `json:"device_id"`
	E2EE     *bool    `json:"e2ee"`
	Epoch    int      `json:"epoch"`
	To       []keyFor `json:"to"`
	Again    bool     `json:"again"`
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
	// Kind is "group" for a group call and absent for a direct one. Busy lists the invitees who were not rung.
	Kind string   `json:"kind,omitempty"`
	Busy []string `json:"busy,omitempty"`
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
	// Only for a group call: kind is "group" and others_count is how many other people are in it.
	Kind        string `json:"kind,omitempty"`
	OthersCount *int   `json:"others_count,omitempty"`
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
	V    int    `json:"v"`
	Type string `json:"type"`
	// OpenCall is a *callJSON for a direct call and a group snapshot for a group call, or null.
	OpenCall any `json:"open_call"`
	// ServerCaps is what this server offers: "group" when group calls are on. An app that does not see it hides group screens.
	ServerCaps []string `json:"server_caps"`
}

type failure struct {
	V       int    `json:"v"`
	Type    string `json:"type"`
	ReplyTo string `json:"reply_to,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	// Users are the people an update_required is about.
	Users []string `json:"users,omitempty"`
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

// groupAccepted is call.accepted for a group call: the media block names a seat instead of the people to watch.
type groupAccepted struct {
	V      int                  `json:"v"`
	Type   string               `json:"type"`
	CallID string               `json:"call_id"`
	Kind   string               `json:"kind"`
	Media  mediatoken.GroupInfo `json:"media"`
	E2EE   bool                 `json:"e2ee,omitempty"`
}

// accepted tells a person how to join the media room. Each person gets their own, with their own ticket.
type accepted struct {
	V      int             `json:"v"`
	Type   string          `json:"type"`
	CallID string          `json:"call_id"`
	Media  mediatoken.Info `json:"media"`
	// Only for an encrypted call: who makes the keys (the caller) and which device the other person is on.
	E2EE         bool   `json:"e2ee,omitempty"`
	LeaderID     string `json:"leader_id,omitempty"`
	PeerDeviceID string `json:"peer_device_id,omitempty"`
}

type participantJSON struct {
	UserID    string     `json:"user_id"`
	Name      string     `json:"name"`
	Seat      *int       `json:"seat"`
	Status    string     `json:"status"`
	Muted     bool       `json:"muted"`
	CameraOff bool       `json:"camera_off"`
	JoinedAt  *time.Time `json:"joined_at,omitempty"`
	Media     string     `json:"media"`
	DeviceID  string     `json:"device_id,omitempty"`
}

// snapshotJSON is call.participants, and also the group call inside hello.ok (open_call) and GET /v1/calls/{id}.
// An app applies it only when version is higher than the one it has. state is the call's state, so a snapshot alone is
// enough to know whether the call is still ringing.
type snapshotJSON struct {
	V            int               `json:"v"`
	Type         string            `json:"type"`
	CallID       string            `json:"call_id"`
	Kind         string            `json:"kind"`
	State        string            `json:"state"`
	Version      int64             `json:"version"`
	HostID       string            `json:"host_id"`
	Max          int               `json:"max"`
	Participants []participantJSON `json:"participants"`
	E2EE         bool              `json:"e2ee,omitempty"`
}

func snapshotMsg(s calls.Snapshot, typ string) snapshotJSON {
	out := snapshotJSON{V: version, Type: typ, CallID: s.CallID, Kind: s.Kind, State: s.State, Version: s.Version, HostID: s.HostID, Max: s.Max, E2EE: s.E2EE,
		Participants: make([]participantJSON, 0, len(s.Participants))}
	for _, p := range s.Participants {
		out.Participants = append(out.Participants, participantJSON{UserID: p.UserID, Name: p.Name, Seat: p.Seat, Status: p.Status,
			Muted: p.Muted, CameraOff: p.CameraOff, JoinedAt: p.JoinedAt, Media: p.Media})
	}
	return out
}
