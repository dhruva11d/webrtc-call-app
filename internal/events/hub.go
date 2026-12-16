// Package events carries call state to the phones: the WebSocket at /v1/events (PROTOCOL.md
// section 3), the sweeper that ends overdue calls, and GET /v1/calls/{id}.
//
// Postgres decides everything. Nothing here keeps call state, so a message that is lost or late is
// repaired by the next snapshot (PROTOCOL.md section 5), never by replaying history.
package events

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	closeReplaced  = 4001 // the same user connected from somewhere else
	closeSignedOut = 4401 // the login ended: sign in again
	closeSlow      = 4408 // the phone did not read what was sent to it
)

// Notifier is how the rest of the server reaches a phone.
type Notifier interface {
	Send(userID string, msg any)
}

// client is one open socket. Only its writer goroutine writes to it; everyone else queues.
type client struct {
	userID string
	conn   *websocket.Conn
	out    chan []byte
	done   chan struct{}
	// caps are what the app said in hello ("group"). Set before the client is added to the hub, never changed after.
	caps map[string]bool
	// deviceID is set for an app that can encrypt, with registered keys. Set like caps.
	deviceID string

	once sync.Once
	code int
	text string
}

func newClient(userID string, conn *websocket.Conn) *client {
	return &client{userID: userID, conn: conn, out: make(chan []byte, 16), done: make(chan struct{})}
}

func (c *client) close(code int, text string) {
	c.once.Do(func() {
		c.code, c.text = code, text
		close(c.done)
	})
}

// send queues a message. A phone that lets 16 pile up is cut off rather than allowed to hold memory
// or slow the sender down.
func (c *client) send(b []byte) {
	select {
	case c.out <- b:
	default:
		c.close(closeSlow, "too slow")
	}
}

func (c *client) writeLoop() {
	defer c.conn.Close()
	for {
		select {
		case b := <-c.out:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, b); err != nil {
				c.close(websocket.CloseAbnormalClosure, "write failed")
				return
			}
		case <-c.done:
			for {
				select {
				case b := <-c.out:
					c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
					if c.conn.WriteMessage(websocket.TextMessage, b) != nil {
						return
					}
					continue
				default:
				}
				break
			}
			c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(c.code, c.text), time.Now().Add(2*time.Second))
			return
		}
	}
}

// Hub knows which user has which open socket. The newest socket of a user wins.
type Hub struct {
	mu      sync.Mutex
	clients map[string]*client
}

func NewHub() *Hub { return &Hub{clients: map[string]*client{}} }

func (h *Hub) add(c *client) {
	h.mu.Lock()
	old := h.clients[c.userID]
	h.clients[c.userID] = c
	h.mu.Unlock()
	if old != nil {
		old.close(closeReplaced, "signed in on another connection")
	}
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	if h.clients[c.userID] == c {
		delete(h.clients, c.userID)
	}
	h.mu.Unlock()
}

// Send delivers a message if the user has a socket. A phone that is away misses it and is told the
// truth when it connects again.
func (h *Hub) Send(userID string, msg any) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	h.mu.Lock()
	c := h.clients[userID]
	h.mu.Unlock()
	if c != nil {
		c.send(b)
	}
}

// SendGroup is Send for a group message: an app that did not say it has the "group" capability is never sent one.
func (h *Hub) SendGroup(userID string, msg any) {
	h.mu.Lock()
	c := h.clients[userID]
	h.mu.Unlock()
	if c == nil || !c.caps["group"] {
		return
	}
	if b, err := json.Marshal(msg); err == nil {
		c.send(b)
	}
}

// SendE2EE is Send for a key message: only an app that can encrypt is ever sent one.
func (h *Hub) SendE2EE(userID string, msg any) {
	h.mu.Lock()
	c := h.clients[userID]
	h.mu.Unlock()
	if c == nil || !c.encrypts() {
		return
	}
	if b, err := json.Marshal(msg); err == nil {
		c.send(b)
	}
}

// Device is the encryption device of a person's open socket, or "".
func (h *Hub) Device(userID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.clients[userID]; c != nil {
		return c.deviceID
	}
	return ""
}

// Caps are the capabilities of a person's open socket; online is false when they have none.
func (h *Hub) Caps(userID string) (caps map[string]bool, online bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.clients[userID]; c != nil {
		return c.caps, true
	}
	return nil, false
}
