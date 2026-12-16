package events

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/httpapi"
	"call-app/internal/mediatoken"
	"call-app/internal/push"
)

// validate:allow M07 every write goes through one goroutine per socket (client.writeLoop); the only other write is the refusal in hello, before that goroutine exists
// validate:allow M08 a timed-out read always ends the socket here, so nothing reads after it

// maxMessage is the limit of PROTOCOL.md rule 6.
const maxMessage = 8 << 10

// Authenticator is the part of auth.Service the socket needs.
type Authenticator interface {
	Authenticate(ctx context.Context, access string) (auth.Identity, error)
	StillSignedIn(ctx context.Context, id auth.Identity) (bool, error)
}

// MediaIssuer makes the ticket one person needs to join the media room of a call.
type MediaIssuer interface {
	For(room, userID, peerID string) mediatoken.Info
	ForGroup(room, userID string, seat int) mediatoken.GroupInfo
}

// Pusher reaches the callee's phone when its app is closed; push.Ringer, or a fake in tests.
type Pusher interface {
	Ring(calleeID string, m push.Message)
}

// RoomCloser ends the media of a finished call: simulcast.CloseRoom, or a fake in tests.
type RoomCloser interface {
	CloseRoom(room string) int
}

type Server struct {
	Auth  Authenticator
	Calls *calls.Store
	Hub   *Hub
	// Media is optional: without it a call is answered with call.state only, as before P3.
	Media MediaIssuer
	// Rooms is optional: with it, a call that ends has its media room closed.
	Rooms RoomCloser
	// Push is optional: with it, a new call also rings the callee's phone through Firebase.
	Push Pusher
	// MediaObserved is true when the SFU reports media presence itself (Presence). A phone's own
	// media.state is then only acknowledged, so it cannot overrule what the SFU sees.
	MediaObserved bool
	// GroupCalls turns group calls on: hello.ok then lists "group" in server_caps (docs/group-call/06 section 1).
	GroupCalls bool
	// GroupMinAppVersion is the oldest registered app version that may be invited into a group call; "" means no check.
	GroupMinAppVersion string
	// E2EE makes new calls end-to-end encrypted when everyone in them can (docs/group-call/16).
	E2EE bool
	// LinkKey signs join links (calls.NewLinkKey); without it there are none. PublicWebURL is the web app's address,
	// used to write a link a person can tap.
	LinkKey      []byte
	PublicWebURL string

	presence chan presenceEvent
	live     chan liveEvent

	// HelloWithin is how long a new socket has to say hello. IdleAfter is how long it may stay silent:
	// phones ping every 15 s, so two missed pings close it.
	HelloWithin time.Duration
	IdleAfter   time.Duration

	// WebOrigins are the web pages, besides the server's own address, that may open a socket (for
	// example the page on Vercel). Each is exactly scheme://host. A socket still needs a valid login.
	WebOrigins []string

	upgrader        websocket.Upgrader
	limit           *httpapi.Limiter
	inviteLimit     *httpapi.Limiter
	groupStartLimit *httpapi.Limiter
	joinLimit       *httpapi.Limiter
	linkResetLimit  *httpapi.Limiter
	keyAskLimit     *httpapi.Limiter
	keySendLimit    *httpapi.Limiter
}

func NewServer(a Authenticator, store *calls.Store, hub *Hub) *Server {
	s := &Server{
		Auth: a, Calls: store, Hub: hub,
		HelloWithin: 5 * time.Second,
		IdleAfter:   35 * time.Second,
		upgrader:    websocket.Upgrader{ReadBufferSize: 1024, WriteBufferSize: 1024},
		limit:       httpapi.NewLimiter(60, 10*time.Second),
		inviteLimit: httpapi.NewLimiter(10, time.Minute), groupStartLimit: httpapi.NewLimiter(5, time.Minute),
		joinLimit: httpapi.NewLimiter(10, time.Minute), linkResetLimit: httpapi.NewLimiter(6, time.Minute),
		keyAskLimit: httpapi.NewLimiter(6, time.Minute), keySendLimit: httpapi.NewLimiter(20, time.Minute),
		presence: make(chan presenceEvent, 1024),
		live:     make(chan liveEvent, 1024),
	}
	s.upgrader.CheckOrigin = s.originAllowed
	return s
}

// originAllowed accepts what the library's default accepts (no Origin, as from the phone app, or the
// server's own address) and, besides that, only the pages listed in WebOrigins.
func (s *Server) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if u, err := url.Parse(origin); err == nil && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, allowed := range s.WebOrigins {
		if strings.EqualFold(origin, allowed) {
			return true
		}
	}
	return false
}

// ServeHTTP is GET /v1/events.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade has already answered
	}
	conn.SetReadLimit(maxMessage)

	id, caps, device, ok := s.hello(conn)
	if !ok {
		conn.Close()
		return
	}
	c := newClient(id.UserID, conn)
	c.caps, c.deviceID = caps, device
	go c.writeLoop()
	defer func() {
		s.Hub.remove(c)
		c.close(websocket.CloseNormalClosure, "")
	}()

	// Register before taking the snapshot: nothing that happens in between can be missed.
	s.Hub.add(c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	open, err := s.Calls.Open(ctx, id.UserID)
	cancel()
	if err != nil {
		log.Printf("events: snapshot for a user failed: %v", err)
		c.sendJSON(fail("", "internal", ""))
		c.close(websocket.CloseInternalServerErr, "")
		return
	}
	ok2 := helloOK{V: version, Type: "hello.ok", ServerCaps: []string{}}
	if s.GroupCalls {
		ok2.ServerCaps = []string{"group"}
	}
	if s.E2EE {
		ok2.ServerCaps = append(ok2.ServerCaps, "e2ee")
	}
	if open != nil {
		ok2.OpenCall = viewJSON(*open)
	} else if s.GroupCalls && caps["group"] {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		snap, err := s.Calls.OpenGroup(ctx, id.UserID)
		cancel()
		if err != nil {
			log.Printf("events: group snapshot for a user failed: %v", err)
			c.sendJSON(fail("", "internal", ""))
			c.close(websocket.CloseInternalServerErr, "")
			return
		}
		if snap != nil {
			ok2.OpenCall = withDevices(snapshotMsg(*snap, "call.participants"), s.Hub.Device)
		}
	}
	c.sendJSON(ok2)

	for {
		conn.SetReadDeadline(time.Now().Add(s.IdleAfter))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if !s.dispatch(c, id, data) {
			return
		}
	}
}

// hello reads the first message, which must be a valid hello. It answers a refusal itself.
func (s *Server) hello(conn *websocket.Conn) (auth.Identity, map[string]bool, string, bool) {
	conn.SetReadDeadline(time.Now().Add(s.HelloWithin))
	_, data, err := conn.ReadMessage()
	if err != nil {
		return auth.Identity{}, nil, "", false
	}
	var m inbound
	switch {
	case json.Unmarshal(data, &m) != nil || m.Type != "hello":
		refuse(conn, fail("", "bad_request", "the first message must be hello"), websocket.ClosePolicyViolation)
	case m.V != version:
		refuse(conn, fail("", "bad_version", ""), websocket.ClosePolicyViolation)
	default:
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		id, err := s.Auth.Authenticate(ctx, m.AccessToken)
		switch {
		case err == nil:
			caps := map[string]bool{}
			for _, name := range m.Caps {
				caps[name] = true
			}
			device := ""
			if caps["e2ee"] {
				// A device id nobody registered keys for is ignored: nobody could send that app a call key.
				own, err := s.Calls.OwnsDevice(ctx, id.UserID, m.DeviceID)
				if err != nil {
					log.Printf("events: device check failed: %v", err)
				}
				if own {
					device = strings.ToLower(m.DeviceID)
				}
			}
			return id, caps, device, true
		case errors.Is(err, auth.ErrUnauthorized):
			refuse(conn, fail("", "unauthorized", ""), closeSignedOut)
		default:
			log.Printf("events: hello failed: %v", err)
			refuse(conn, fail("", "internal", ""), websocket.CloseInternalServerErr)
		}
	}
	return auth.Identity{}, nil, "", false
}

func refuse(conn *websocket.Conn, f failure, code int) {
	b, _ := json.Marshal(f)
	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	conn.WriteMessage(websocket.TextMessage, b)
	conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(2*time.Second))
}

func (c *client) sendJSON(v any) {
	if b, err := json.Marshal(v); err == nil {
		c.send(b)
	}
}

// dispatch handles one message. It returns false when the socket must end.
func (s *Server) dispatch(c *client, id auth.Identity, data []byte) bool {
	var m inbound
	if err := json.Unmarshal(data, &m); err != nil {
		c.sendJSON(fail("", "bad_request", "not valid JSON"))
		return true
	}
	if m.V != version {
		c.sendJSON(fail(m.ID, "bad_version", ""))
		c.close(websocket.ClosePolicyViolation, "bad version")
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Asked every message, so a logout, a password change or an account deletion ends the socket at the
	// next ping at the latest, wherever the call is.
	alive, err := s.Auth.StillSignedIn(ctx, id)
	if err != nil {
		log.Printf("events: session check failed: %v", err)
		c.sendJSON(fail(m.ID, "internal", ""))
		return true
	}
	if !alive {
		c.sendJSON(fail(m.ID, "unauthorized", ""))
		c.close(closeSignedOut, "signed out")
		return false
	}
	if !s.limit.Allow(id.UserID) {
		c.sendJSON(fail(m.ID, "rate_limited", ""))
		return true
	}
	if len(m.ID) > 64 {
		c.sendJSON(fail("", "bad_request", "id is longer than 64 characters"))
		return true
	}

	switch m.Type {
	case "ping":
		c.sendJSON(struct {
			V    int    `json:"v"`
			Type string `json:"type"`
		}{version, "pong"})
	case "call.start":
		if len(m.ToUserIDs) > 0 {
			s.startGroup(ctx, c, id, m)
		} else {
			s.start(ctx, c, id, m)
		}
	case "call.received":
		s.received(ctx, c, id, m)
	case "call.invite":
		s.inviteGroup(ctx, c, id, m)
	case "call.leave":
		s.leave(ctx, c, id, m)
	case "call.remove":
		s.removeFromGroup(ctx, c, id, m)
	case "call.end_all":
		s.endGroupForAll(ctx, c, id, m)
	case "call.link":
		s.groupLink(ctx, c, id, m)
	case "call.join":
		s.joinByLink(ctx, c, id, m)
	case "call.key.request":
		s.keyRequest(ctx, c, id, m)
	case "call.key.send":
		s.keySend(ctx, c, id, m)
	case "call.accept":
		if !s.mayEnter(ctx, c, id, m) {
			return true
		}
		if s.isGroup(ctx, id.UserID, m.CallID) {
			s.answerGroup(ctx, c, id, m, s.Calls.AcceptGroup)
		} else if call, ok := s.transition(ctx, c, id, m, s.Calls.Accept); ok && call.Changed && call.State == calls.StateConnecting {
			s.sendMedia(c, call, id.UserID)
			s.sendMediaTo(call, peerOf(call, id.UserID))
		}
	case "call.media":
		if s.mayEnter(ctx, c, id, m) {
			s.renewMedia(ctx, c, id, m)
		}
	case "call.decline":
		if s.isGroup(ctx, id.UserID, m.CallID) {
			s.answerGroup(ctx, c, id, m, s.Calls.DeclineGroup)
		} else {
			s.transition(ctx, c, id, m, s.Calls.Decline)
		}
	case "call.cancel":
		// Changed to ended: the ring was cancelled, or its time ran out as this arrived.
		if s.isGroup(ctx, id.UserID, m.CallID) {
			s.cancelGroup(ctx, c, id, m)
		} else if call, ok := s.transition(ctx, c, id, m, s.Calls.Cancel); ok && call.Changed && call.State == calls.StateEnded {
			stopRinging(ctx, s.Calls, s.Push, call)
		}
	case "call.end":
		if s.isGroup(ctx, id.UserID, m.CallID) {
			c.sendJSON(fail(m.ID, "wrong_kind", "a group call is left with call.leave"))
		} else {
			s.transition(ctx, c, id, m, s.Calls.End)
		}
	case "media.state":
		// In a group call only the media server says who is sending: the phone's report is acknowledged and no more.
		if s.isGroup(ctx, id.UserID, m.CallID) {
			s.received(ctx, c, id, m)
			return true
		}
		s.transition(ctx, c, id, m, func(ctx context.Context, callID, userID string) (calls.Call, error) {
			if s.MediaObserved {
				v, err := s.Calls.Get(ctx, callID, userID)
				return v.Call, err
			}
			return s.Calls.MediaState(ctx, callID, userID, m.State)
		})
	case "peer.state":
		s.peerState(ctx, c, id, m)
	case "hello":
		c.sendJSON(fail(m.ID, "bad_request", "already signed in on this socket"))
	default:
		c.sendJSON(fail(m.ID, "unknown_type", ""))
	}
	return true
}

func (s *Server) start(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if m.ID == "" {
		c.sendJSON(fail("", "bad_request", "call.start needs an id: it is what makes a retry safe"))
		return
	}
	call, err := s.Calls.Start(ctx, m.ID, id.UserID, m.ToUserID, calls.Encrypted(s.encryptNew(ctx, c, m, []string{m.ToUserID})))
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	c.sendJSON(stateOf(call, m.ID))
	if call.State != calls.StateRinging {
		return // busy: the person who is busy is not disturbed
	}
	// Sent again on a retry too: the phone treats the same call_id as the same call.
	v, err := s.Calls.Get(ctx, call.ID, call.CalleeID)
	if err != nil {
		log.Printf("events: could not load a call to ring: %v", err)
		return
	}
	s.Hub.Send(call.CalleeID, incoming{V: version, Type: "call.incoming", CallID: v.ID,
		From: person{ID: v.PeerID, DisplayName: v.PeerName}, ExpiresAt: *v.Deadline})
	// Only for a call that is new: a retried request must not ring the phone twice.
	if s.Push != nil && call.Changed {
		s.Push.Ring(call.CalleeID, push.Message{CallID: v.ID, CallerName: v.PeerName, ExpiresAt: *v.Deadline})
	}
}

// stopRinging tells the phone of a call that was never answered to stop ringing.
func stopRinging(ctx context.Context, store *calls.Store, p Pusher, call calls.Call) {
	if p == nil {
		return
	}
	v, err := store.Get(ctx, call.ID, call.CalleeID)
	if err != nil {
		log.Printf("events: could not load a call to stop ringing: %v", err)
		return
	}
	p.Ring(call.CalleeID, push.Message{CallID: v.ID, CallerName: v.PeerName, Cancelled: true})
}

func (s *Server) received(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if s.isGroup(ctx, id.UserID, m.CallID) {
		snap, err := s.Calls.Snapshot(ctx, m.CallID, id.UserID)
		if err != nil {
			s.reject(c, m.ID, err)
			return
		}
		c.sendJSON(groupState(calls.GroupCall{ID: snap.CallID, State: snap.State}, m.ID))
		return
	}
	v, err := s.Calls.Get(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	if v.Role == "callee" && v.State == calls.StateRinging {
		s.Hub.Send(v.CallerID, ringing{V: version, Type: "call.ringing", CallID: v.ID})
	}
	c.sendJSON(stateOf(v.Call, m.ID))
}

// transition applies a request and answers with the call as it really is. The other person is told
// only if the call actually moved, so a retried request does not ring or flash anything twice.
func (s *Server) transition(ctx context.Context, c *client, id auth.Identity, m inbound,
	apply func(ctx context.Context, callID, userID string) (calls.Call, error)) (calls.Call, bool) {
	call, err := apply(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return calls.Call{}, false
	}
	c.sendJSON(stateOf(call, m.ID))
	if call.Changed {
		s.Hub.Send(peerOf(call, id.UserID), stateOf(call, ""))
		s.closeIfEnded(call)
	}
	return call, true
}

// A ticket is made only for a person in a call that is being connected or running, so asking for one
// for a call that has ended, or somebody else's, gets nothing.
func (s *Server) mediaFor(call calls.Call, userID string) (accepted, bool) {
	if s.Media == nil {
		return accepted{}, false
	}
	switch call.State {
	case calls.StateConnecting, calls.StateActive, calls.StateReconnecting:
		a := accepted{V: version, Type: "call.accepted", CallID: call.ID, Media: s.Media.For(call.MediaRoom, userID, peerOf(call, userID))}
		if call.E2EE {
			// No ticket for a connection that could only send this call unencrypted.
			if s.Hub.Device(userID) == "" {
				return accepted{}, false
			}
			a.E2EE, a.LeaderID, a.PeerDeviceID = true, call.CallerID, s.Hub.Device(peerOf(call, userID))
		}
		return a, true
	}
	return accepted{}, false
}

func (s *Server) sendMedia(c *client, call calls.Call, userID string) {
	if a, ok := s.mediaFor(call, userID); ok {
		c.sendJSON(a)
	}
}

func (s *Server) sendMediaTo(call calls.Call, userID string) {
	if a, ok := s.mediaFor(call, userID); ok {
		s.Hub.Send(userID, a)
	}
}

// renewMedia gives a new ticket to a person whose first one expired, for example after the phone
// changed network in a long call and has to join the media room again.
func (s *Server) renewMedia(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if s.isGroup(ctx, id.UserID, m.CallID) {
		s.renewGroupMedia(ctx, c, id, m)
		return
	}
	v, err := s.Calls.Get(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	if _, ok := s.mediaFor(v.Call, id.UserID); !ok {
		c.sendJSON(stateOf(v.Call, m.ID))
		return
	}
	s.sendMedia(c, v.Call, id.UserID)
}

func (s *Server) peerState(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if s.isGroup(ctx, id.UserID, m.CallID) {
		s.groupPeerState(ctx, c, id, m)
		return
	}
	v, err := s.Calls.Get(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	switch v.State {
	case calls.StateConnecting, calls.StateActive, calls.StateReconnecting:
		s.Hub.Send(v.PeerID, peerState{V: version, Type: "peer.state", CallID: v.ID, Muted: m.Muted, CameraOff: m.CameraOff})
	}
}

// leave is call.leave: a joined person leaves a group call. A 1:1 call is ended with call.end, so it is wrong_kind.
func (s *Server) leave(ctx context.Context, c *client, id auth.Identity, m inbound) {
	if !s.GroupCalls {
		c.sendJSON(fail(m.ID, "unavailable", "group calls are not available"))
		return
	}
	if k, err := s.Calls.KindFor(ctx, m.CallID, id.UserID); err == nil && k == "direct" {
		c.sendJSON(fail(m.ID, "wrong_kind", "a 1:1 call is ended with call.end"))
		return
	}
	s.answerGroup(ctx, c, id, m, s.Calls.Leave)
}

// cancelGroup is call.cancel on a group call: the host calls off a ring nobody answered. Once somebody has answered
// there is nothing to cancel, so the request is bad_request and call.leave is the way out.
func (s *Server) cancelGroup(ctx context.Context, c *client, id auth.Identity, m inbound) {
	snap, err := s.Calls.Snapshot(ctx, m.CallID, id.UserID)
	if err != nil {
		s.reject(c, m.ID, err)
		return
	}
	if snap.State != calls.StateRinging || snap.HostID != id.UserID {
		c.sendJSON(fail(m.ID, "bad_request", "only the host can cancel a call nobody has answered"))
		return
	}
	s.answerGroup(ctx, c, id, m, s.Calls.Leave)
}

func peerOf(c calls.Call, me string) string {
	if c.CallerID == me {
		return c.CalleeID
	}
	return c.CallerID
}

// reject turns an error from the call service into the error message of the protocol.
func (s *Server) reject(c *client, replyTo string, err error) {
	switch {
	case errors.Is(err, calls.ErrNotFound):
		c.sendJSON(fail(replyTo, "not_found", ""))
	case errors.Is(err, calls.ErrNotConnected), errors.Is(err, calls.ErrSelfCall):
		c.sendJSON(fail(replyTo, "not_connected", ""))
	case errors.Is(err, calls.ErrCallerBusy):
		c.sendJSON(fail(replyTo, "caller_busy", ""))
	case errors.Is(err, calls.ErrInvalid):
		c.sendJSON(fail(replyTo, "bad_request", ""))
	case errors.Is(err, calls.ErrCallFull):
		c.sendJSON(fail(replyTo, "call_full", ""))
	case errors.Is(err, calls.ErrServerBusy):
		c.sendJSON(fail(replyTo, "server_busy", ""))
	case errors.Is(err, calls.ErrWrongKind):
		c.sendJSON(fail(replyTo, "wrong_kind", ""))
	case errors.Is(err, calls.ErrNotHost):
		c.sendJSON(fail(replyTo, "not_host", ""))
	case errors.Is(err, calls.ErrRemoved):
		c.sendJSON(fail(replyTo, "removed", ""))
	case errors.Is(err, calls.ErrE2EERequired):
		c.sendJSON(fail(replyTo, "e2ee_required", ""))
	case errors.Is(err, calls.ErrLinkInvalid):
		c.sendJSON(fail(replyTo, "link_invalid", ""))
	default:
		log.Printf("events: request failed: %v", err)
		c.sendJSON(fail(replyTo, "internal", ""))
	}
}

func (s *Server) closeIfEnded(call calls.Call) {
	if call.State == calls.StateEnded && s.Rooms != nil && call.MediaRoom != "" {
		s.Rooms.CloseRoom(call.MediaRoom)
	}
}

type presenceEvent struct {
	room, user string
	up         bool
}

// Presence is what the SFU calls when a publisher's media starts or stops. It never blocks the SFU: the
// event is queued for RunPresence, which applies events one at a time, in order.
func (s *Server) Presence(room, user string, up bool) {
	select {
	case s.presence <- presenceEvent{room, user, up}:
	default:
		log.Printf("events: presence queue is full, dropped an event")
	}
}

// RunPresence applies queued presence events until ctx ends.
func (s *Server) RunPresence(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.presence:
			s.applyPresence(ev)
		case ev := <-s.live:
			s.applyLive(ev)
		}
	}
}

func (s *Server) applyPresence(ev presenceEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	call, err := s.Calls.MediaByRoom(ctx, ev.room, ev.user, ev.up)
	switch {
	case errors.Is(err, calls.ErrNotFound):
		s.applyGroupPresence(ctx, ev)
		return
	case err != nil:
		log.Printf("events: presence failed: %v", err)
		return
	}
	if call.Changed {
		s.Hub.Send(call.CallerID, stateOf(call, ""))
		s.Hub.Send(call.CalleeID, stateOf(call, ""))
	}
}
