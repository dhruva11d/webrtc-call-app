package events

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"call-app/internal/bwe"
	"call-app/internal/calls"
	"call-app/internal/mediatoken"
	"call-app/internal/roomauth"
	"call-app/internal/rtc"
	"call-app/internal/simulcast"
)

// MediaOptions configure the media server that runs inside the call server.
type MediaOptions struct {
	Secret      string // SFU_ROOM_SECRET: signs and checks every ticket
	SFUURL      string // where phones reach the media server
	UDPPort     int
	PublicIP    string
	ViewerPorts string
	LogDir      string
}

type roomCloser struct{}

func (roomCloser) CloseRoom(room string) int { return simulcast.CloseRoom(room) }

func (roomCloser) SetSeats(room string, version int64, seats map[string]int) {
	simulcast.SetSeats(room, version, seats)
}

// MountMedia puts the SFU on mux and joins it to the call service in both directions: the call service
// issues tickets and closes the rooms of finished calls, and the SFU reports who is sending media.
// It refuses an empty secret, because an SFU without one lets anyone publish. The returned closer is
// also what the sweeper needs.
func MountMedia(mux *http.ServeMux, s *Server, o MediaOptions, ctx context.Context) (RoomCloser, error) {
	if o.Secret == "" {
		return nil, fmt.Errorf("a media secret is required")
	}
	issuer, err := mediatoken.New(o.Secret, o.SFUURL)
	if err != nil {
		return nil, err
	}
	checker, err := roomauth.New(o.Secret)
	if err != nil {
		return nil, err
	}
	if err := bwe.SetViewerPorts(o.ViewerPorts); err != nil {
		return nil, err
	}
	bwe.PublicIP = o.PublicIP
	simulcast.SetRoomCapacity(2) // 1:1 rooms; a group room is bounded by its seats
	simulcast.Routes(mux, rtc.NewAPI(rtc.Options{UDPPort: o.UDPPort, PublicIP: o.PublicIP}), checker, o.LogDir, false)

	s.Media, s.Rooms, s.MediaObserved = issuer, roomCloser{}, true
	if s.Calls != nil {
		s.Calls.AwaitMedia = true
	}
	simulcast.OnGroupEvents(s.GroupSpeaking, s.GroupLayers)
	simulcast.StartPresence(ctx, simulcast.DefaultSilence, s.Presence)
	go s.RunPresence(ctx)
	log.Printf("media: served by this process, tickets point phones to %s, %d publishers per 1:1 room and %d per group room", o.SFUURL, 2, calls.GroupMax)
	return roomCloser{}, nil
}
