package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/oauth2/google"
)

const (
	messagingScope = "https://www.googleapis.com/auth/firebase.messaging"
	fcmBase        = "https://fcm.googleapis.com"
	missedTTL      = 24 * time.Hour
)

// FCM sends through Firebase Cloud Messaging (HTTP v1) with a service account key.
type FCM struct {
	Project string
	Client  *http.Client
	URL     string
	// ValidateOnly makes Firebase check the request without delivering anything.
	ValidateOnly bool
}

// NewFCM reads the service account key (db/firebase-key.json). The key is never logged.
func NewFCM(key []byte) (*FCM, error) {
	var k struct {
		Project string `json:"project_id"`
	}
	if err := json.Unmarshal(key, &k); err != nil || k.Project == "" {
		return nil, errors.New("push: the Firebase key is not a service account file")
	}
	cfg, err := google.JWTConfigFromJSON(key, messagingScope)
	if err != nil {
		return nil, errors.New("push: the Firebase key is not usable")
	}
	// Background, not the startup context: the token is renewed for as long as the server runs.
	return &FCM{Project: k.Project, Client: cfg.Client(context.Background()), URL: fcmBase}, nil
}

func (f *FCM) Send(ctx context.Context, token string, m Message) error {
	data := map[string]string{"call_id": m.CallID, "caller_name": m.CallerName}
	var ttl time.Duration
	if m.Cancelled {
		// A missed call is still news to a phone that was switched off when it rang.
		data["type"], ttl = "cancel_call", missedTTL
	} else {
		// The same as the ring: a push that arrives after the call is over is dropped by Google.
		if ttl = time.Until(m.ExpiresAt); ttl <= 0 {
			return errors.New("push: the call has already expired")
		}
		data["type"], data["expires_at"] = "incoming_call", m.ExpiresAt.UTC().Format(time.RFC3339)
	}
	body, err := json.Marshal(map[string]any{
		"validate_only": f.ValidateOnly,
		"message": map[string]any{
			"token": token,
			// Data only: the app decides what to show, and it must run even when it is closed.
			"data":    data,
			"android": map[string]any{"priority": "HIGH", "ttl": fmt.Sprintf("%ds", int(ttl.Seconds())+1)},
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.URL+"/v1/projects/"+f.Project+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.Client.Do(req)
	if err != nil {
		// The URL holds no secret, but the transport error can quote one: say only that it failed.
		return errors.New("push: could not reach Firebase")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				Violations []struct {
					Field string `json:"field"`
				} `json:"fieldViolations"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	if e.Error.Status == "UNREGISTERED" {
		return ErrTokenGone
	}
	if e.Error.Status == "INVALID_ARGUMENT" {
		for _, d := range e.Error.Details {
			for _, v := range d.Violations {
				if v.Field == "message.token" {
					return ErrTokenGone
				}
			}
		}
	}
	return fmt.Errorf("push: Firebase answered %d %s", resp.StatusCode, e.Error.Status)
}
