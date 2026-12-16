package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"

	"call-app/internal/auth"
	"call-app/internal/calls"
)

const (
	maxEnvelope = 1024
	maxEpoch    = 1<<31 - 1
)

// keyFor is one envelope of call.key.send. The server cannot open it and keeps no copy.
type keyFor struct {
	DeviceID string          `json:"device_id"`
	Envelope json.RawMessage `json:"envelope"`
}

type keyNeeded struct {
	V        int    `json:"v"`
	Type     string `json:"type"`
	CallID   string `json:"call_id"`
	DeviceID string `json:"device_id"`
	UserID   string `json:"user_id"`
}

type keyDelivery struct {
	V          int             `json:"v"`
	Type       string          `json:"type"`
	CallID     string          `json:"call_id"`
	Epoch      int             `json:"epoch"`
	FromDevice string          `json:"from_device"`
	FromUserID string          `json:"from_user_id"`
	Envelope   json.RawMessage `json:"envelope"`
}

// encrypts says whether this socket's app can encrypt: it said so, with a device whose public keys it registered.
func (c *client) encrypts() bool { return c.deviceID != "" }

// encryptNew decides, once, whether a new call is encrypted: the flag is on, the caller's app asks for it and every
// person being called has an app that can (decision E-4). Somebody who is away is judged by having registered keys.
func (s *Server) encryptNew(ctx context.Context, c *client, m inbound, people []string) bool {
	if !s.E2EE || !c.encrypts() || (m.E2EE != nil && !*m.E2EE) {
		return false
	}
	for _, id := range people {
		if _, online := s.Hub.Caps(id); online {
			if s.Hub.Device(id) == "" {
				return false
			}
			continue
		}
		has, err := s.Calls.HasDeviceKey(ctx, id)
		if err != nil {
			log.Printf("events: device key check failed: %v", err)
		}
		if !has {
			return false
		}
	}
	return true
}

// mayEnter refuses an app that cannot encrypt a call that is encrypted.
func (s *Server) mayEnter(ctx context.Context, c *client, id auth.Identity, m inbound) bool {
	if c.encrypts() {
		return true
	}
	on, err := s.Calls.IsEncrypted(ctx, m.CallID, id.UserID)
	switch {
	case err != nil:
		log.Printf("events: encryption check failed: %v", err)
		c.sendJSON(fail(m.ID, "internal", ""))
		return false
	case on:
		c.sendJSON(fail(m.ID, "e2ee_required", ""))
		return false
	}
	return true
}

// keyCall is the common start of the two key messages.
func (s *Server) keyCall(ctx context.Context, c *client, id auth.Identity, m inbound) (calls.KeyCall, bool) {
	if !c.encrypts() {
		c.sendJSON(fail(m.ID, "e2ee_required", ""))
		return calls.KeyCall{}, false
	}
	k, err := s.Calls.KeyCall(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return calls.KeyCall{}, false
	}
	return k, true
}

// keyRequest tells whoever can answer that a device wants the call key: the key leader, or, when the request is
// repeated (again) or the leader cannot be reached, everybody else in the call.
func (s *Server) keyRequest(ctx context.Context, c *client, id auth.Identity, m inbound) {
	k, ok := s.keyCall(ctx, c, id, m)
	if !ok {
		return
	}
	if !s.keyAskLimit.Allow(id.UserID) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return
	}
	var ask []string
	if !m.Again && k.Leader != id.UserID && slices.Contains(k.Joined, k.Leader) && s.Hub.Device(k.Leader) != "" {
		ask = []string{k.Leader}
	} else {
		for _, u := range k.Joined {
			if u != id.UserID && s.Hub.Device(u) != "" {
				ask = append(ask, u)
			}
		}
	}
	if len(ask) == 0 {
		c.sendJSON(fail(m.ID, "key_unavailable", ""))
		return
	}
	need := keyNeeded{V: version, Type: "call.key.needed", CallID: m.CallID, DeviceID: c.deviceID, UserID: id.UserID}
	for _, u := range ask {
		s.Hub.SendE2EE(u, need)
	}
}

// keySend passes envelopes on. It checks sizes and that both ends are in the call, and nothing of the content.
func (s *Server) keySend(ctx context.Context, c *client, id auth.Identity, m inbound) {
	k, ok := s.keyCall(ctx, c, id, m)
	if !ok {
		return
	}
	if len(m.To) == 0 || len(m.To) > calls.GroupMax || m.Epoch < 0 || m.Epoch > maxEpoch {
		c.sendJSON(fail(m.ID, "bad_request", ""))
		return
	}
	for _, to := range m.To {
		if len(to.Envelope) == 0 || len(to.Envelope) > maxEnvelope {
			c.sendJSON(fail(m.ID, "bad_request", "an envelope is at most 1 KB"))
			return
		}
	}
	if !s.keySendLimit.Allow(id.UserID) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return
	}
	byDevice := map[string]string{}
	for _, u := range k.Joined {
		if d := s.Hub.Device(u); d != "" {
			byDevice[d] = u
		}
	}
	for _, to := range m.To {
		// A device that is gone is skipped: it asks again when it is back.
		user, there := byDevice[to.DeviceID]
		if !there || to.DeviceID == c.deviceID {
			continue
		}
		s.Hub.SendE2EE(user, keyDelivery{V: version, Type: "call.key", CallID: m.CallID, Epoch: m.Epoch,
			FromDevice: c.deviceID, FromUserID: id.UserID, Envelope: to.Envelope})
		detail := fmt.Sprintf("from=%s to=%s epoch=%d", c.deviceID, to.DeviceID, m.Epoch)
		if err := s.Calls.RecordKeyRelay(ctx, m.CallID, id.UserID, detail); err != nil {
			log.Printf("events: could not record a key relay: %v", err)
		}
	}
}

// withDevices adds to a snapshot of an encrypted call which device each joined person is on.
func withDevices(m snapshotJSON, device func(string) string) snapshotJSON {
	if !m.E2EE {
		return m
	}
	for i := range m.Participants {
		if m.Participants[i].Status == "joined" {
			m.Participants[i].DeviceID = device(m.Participants[i].UserID)
		}
	}
	return m
}
