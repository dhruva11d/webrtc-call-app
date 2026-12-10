package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTokens struct {
	mu        sync.Mutex
	tokens    map[string]string
	forgotten []string
}

func (f *fakeTokens) Token(_ context.Context, userID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens[userID], nil
}

func (f *fakeTokens) Forget(_ context.Context, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgotten = append(f.forgotten, token)
	return nil
}

type fakeSender struct {
	mu   sync.Mutex
	sent []string
	err  error
}

func (f *fakeSender) Send(_ context.Context, token string, _ Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, token)
	return f.err
}

func soon() Message {
	return Message{CallID: "c1", CallerName: "Meena", ExpiresAt: time.Now().Add(45 * time.Second)}
}

func TestOnlyAPersonWithAPhoneIsPushed(t *testing.T) {
	tokens, sender := &fakeTokens{tokens: map[string]string{"ravi": "tok-ravi"}}, &fakeSender{}
	r := &Ringer{Tokens: tokens, Sender: sender}
	r.Ring("ravi", soon())
	r.Ring("nobody", soon())
	r.Wait()
	if len(sender.sent) != 1 || sender.sent[0] != "tok-ravi" {
		t.Fatalf("only ravi has a phone, sent to %v", sender.sent)
	}
}

func TestADeadTokenIsRemovedButAFailedSendIsNot(t *testing.T) {
	tokens, sender := &fakeTokens{tokens: map[string]string{"ravi": "tok-ravi"}}, &fakeSender{err: errors.New("push: Firebase answered 500")}
	r := &Ringer{Tokens: tokens, Sender: sender}
	r.Ring("ravi", soon())
	r.Wait()
	if len(tokens.forgotten) != 0 {
		t.Fatalf("a Firebase outage must not unregister phones, forgot %v", tokens.forgotten)
	}
	sender.err = ErrTokenGone
	r.Ring("ravi", soon())
	r.Wait()
	if len(tokens.forgotten) != 1 || tokens.forgotten[0] != "tok-ravi" {
		t.Fatalf("a dead token must be removed, forgot %v", tokens.forgotten)
	}
}

func TestRingDoesNotWaitForFirebase(t *testing.T) {
	release := make(chan struct{})
	slow := senderFunc(func(ctx context.Context, _ string, _ Message) error { <-release; return nil })
	r := &Ringer{Tokens: &fakeTokens{tokens: map[string]string{"ravi": "t"}}, Sender: slow}
	started := time.Now()
	r.Ring("ravi", soon())
	if time.Since(started) > time.Second {
		t.Fatal("Ring must return at once, the caller is waiting for its answer")
	}
	close(release)
	r.Wait()
}

type senderFunc func(context.Context, string, Message) error

func (f senderFunc) Send(ctx context.Context, token string, m Message) error { return f(ctx, token, m) }

func fcmAt(srv *httptest.Server) *FCM {
	return &FCM{Project: "demo", Client: srv.Client(), URL: srv.URL}
}

func TestTheFCMRequestIsADataOnlyHighPriorityMessageThatExpiresWithTheRing(t *testing.T) {
	var path string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Write([]byte(`{"name":"projects/demo/messages/1"}`))
	}))
	defer srv.Close()

	if err := fcmAt(srv).Send(context.Background(), "tok-1", soon()); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/projects/demo/messages:send" {
		t.Fatalf("wrong path %q", path)
	}
	msg := got["message"].(map[string]any)
	if _, has := msg["notification"]; has {
		t.Fatal("a notification field would make Android show it itself and skip the app")
	}
	data := msg["data"].(map[string]any)
	if data["type"] != "incoming_call" || data["call_id"] != "c1" || data["caller_name"] != "Meena" {
		t.Fatalf("data: %v", data)
	}
	if _, err := time.Parse(time.RFC3339, data["expires_at"].(string)); err != nil {
		t.Fatalf("expires_at must be a time: %v", err)
	}
	android := msg["android"].(map[string]any)
	ttl := android["ttl"].(string)
	if android["priority"] != "HIGH" || !strings.HasSuffix(ttl, "s") || ttl == "0s" || len(ttl) > 3 {
		t.Fatalf("android: %v (ttl must be about the 45 s of the ring)", android)
	}
}

func TestFCMAnswersAreSortedIntoDeadTokenAndEverythingElse(t *testing.T) {
	cases := []struct {
		name, body string
		status     int
		gone       bool
	}{
		{"app removed", `{"error":{"status":"UNREGISTERED"}}`, 404, true},
		{"not a token", `{"error":{"status":"INVALID_ARGUMENT","details":[{"fieldViolations":[{"field":"message.token"}]}]}}`, 400, true},
		{"our own bad message", `{"error":{"status":"INVALID_ARGUMENT","details":[{"fieldViolations":[{"field":"message.data"}]}]}}`, 400, false},
		{"outage", `{"error":{"status":"UNAVAILABLE"}}`, 503, false},
		{"not allowed", `{"error":{"status":"PERMISSION_DENIED"}}`, 403, false},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			w.Write([]byte(c.body))
		}))
		err := fcmAt(srv).Send(context.Background(), "secret-token-value", soon())
		srv.Close()
		if errors.Is(err, ErrTokenGone) != c.gone || err == nil {
			t.Errorf("%s: got %v, want gone=%v", c.name, err, c.gone)
		}
		if err != nil && strings.Contains(err.Error(), "secret-token-value") {
			t.Errorf("%s: the error quotes the token", c.name)
		}
	}
}

func TestACallThatAlreadyExpiredIsNotPushed(t *testing.T) {
	f := &FCM{Project: "demo", Client: http.DefaultClient, URL: "http://127.0.0.1:1"}
	if err := f.Send(context.Background(), "t", Message{CallID: "c", ExpiresAt: time.Now().Add(-time.Second)}); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("want an expired error without any network use, got %v", err)
	}
}

// Needs the real key: CALL_FCM_KEY_FILE=D:\webrtc-call-app\db\firebase-key.json go test ./internal/push -run Live
// Firebase checks the request and the key but delivers nothing (validate_only), and a made-up token must come
// back as a dead token, which proves the key is accepted by Google.
func TestLiveFirebaseAcceptsTheKeyAndRecognisesAMadeUpToken(t *testing.T) {
	path := os.Getenv("CALL_FCM_KEY_FILE")
	if path == "" {
		t.Skip("set CALL_FCM_KEY_FILE to run against Firebase")
	}
	key, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFCM(key)
	if err != nil {
		t.Fatal(err)
	}
	f.ValidateOnly = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := f.Send(ctx, "this-is-not-a-real-registration-token", soon()); !errors.Is(err, ErrTokenGone) {
		t.Fatalf("want ErrTokenGone for a made-up token (anything else means the key or request was refused): %v", err)
	}
}

func TestACalledOffRingIsSentEvenThoughItsTimeHasPassed(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()

	if err := fcmAt(srv).Send(context.Background(), "tok-1", Message{CallID: "c1", CallerName: "Meena", Cancelled: true}); err != nil {
		t.Fatal(err)
	}
	msg := got["message"].(map[string]any)
	data := msg["data"].(map[string]any)
	if data["type"] != "cancel_call" || data["call_id"] != "c1" || data["caller_name"] != "Meena" || data["expires_at"] != nil {
		t.Fatalf("data: %v", data)
	}
	if android := msg["android"].(map[string]any); android["priority"] != "HIGH" || android["ttl"] != "86401s" {
		t.Fatalf("a missed call must still arrive tomorrow: %v", android)
	}
}
