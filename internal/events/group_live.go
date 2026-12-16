package events

import (
	"context"
	"errors"
	"log"
	"time"

	"call-app/internal/calls"
	"call-app/internal/mediatoken"
)

// What the media server sees of a running group call and only passes on: who is speaking, and which layers each
// publisher should send. Nothing of it is stored.

type speaking struct {
	V      int    `json:"v"`
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	// Seq rises with every message, also across a server restart: an app ignores one older than it has seen.
	Seq      int64    `json:"seq"`
	Dominant *string  `json:"dominant"`
	Active   []string `json:"active"`
}

type mediaLayers struct {
	V      int      `json:"v"`
	Type   string   `json:"type"`
	CallID string   `json:"call_id"`
	Need   []string `json:"need"`
}

// liveEvent is a speaker change, or with to set, the layers one publisher should send. Names are publisher names.
type liveEvent struct {
	room, to, dominant string
	active, need       []string
}

// GroupSpeaking and GroupLayers are called by the media server; they queue and return.
func (s *Server) GroupSpeaking(room, dominant string, active []string) {
	s.queueLive(liveEvent{room: room, dominant: dominant, active: active})
}

func (s *Server) GroupLayers(room, name string, need []string) {
	s.queueLive(liveEvent{room: room, to: name, need: need})
}

func (s *Server) queueLive(ev liveEvent) {
	select {
	case s.live <- ev:
	default:
		log.Printf("events: live queue is full, dropped a message")
	}
}

func (s *Server) applyLive(ev liveEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	callID, users, err := s.Calls.JoinedByRoom(ctx, ev.room)
	switch {
	case errors.Is(err, calls.ErrNotFound):
		return // a lab room, or the call has just ended
	case err != nil:
		log.Printf("events: could not load the people of a media room: %v", err)
		return
	}
	ids := map[string]string{}
	for _, u := range users {
		ids[mediatoken.Name(u)] = u
	}
	if ev.to != "" {
		if id, ok := ids[ev.to]; ok {
			s.Hub.SendGroup(id, mediaLayers{V: version, Type: "media.layers", CallID: callID, Need: ev.need})
		}
		return
	}
	m := speaking{V: version, Type: "call.speaking", CallID: callID, Seq: time.Now().UnixMilli(), Active: []string{}}
	if id, ok := ids[ev.dominant]; ok {
		m.Dominant = &id
	}
	for _, name := range ev.active {
		if id, ok := ids[name]; ok {
			m.Active = append(m.Active, id)
		}
	}
	for _, id := range users {
		s.Hub.SendGroup(id, m)
	}
}
