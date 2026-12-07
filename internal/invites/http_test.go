package invites

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"call-app/internal/auth"
	"call-app/internal/db/dbtest"
)

func TestOverHTTP(t *testing.T) {
	pool := dbtest.Migrated(t)
	accounts, err := auth.NewService(pool, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	auth.Routes(mux, accounts)
	Routes(mux, NewService(pool), accounts.Require)
	server := httptest.NewServer(mux)
	defer server.Close()

	call := func(method, path, token, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	expect := func(what string, status int, body string, wantStatus int, wantInBody string) {
		t.Helper()
		if status != wantStatus || !strings.Contains(body, wantInBody) {
			t.Errorf("%s: got %d %q, want %d containing %q", what, status, body, wantStatus, wantInBody)
		}
	}

	const password = "correct horse battery"
	ravi, err := accounts.Register(t.Context(), "ravi", "Ravi", password)
	if err != nil {
		t.Fatal(err)
	}
	meena, err := accounts.Register(t.Context(), "meena", "Meena", password)
	if err != nil {
		t.Fatal(err)
	}

	st, body := call("POST", "/v1/invite", "", "")
	expect("no token", st, body, 401, "unauthorized")
	st, body = call("GET", "/v1/connections?access_token="+meena.AccessToken, "", "")
	expect("token in the URL", st, body, 401, "unauthorized")

	st, body = call("GET", "/v1/connections", meena.AccessToken, "")
	expect("nobody yet is an empty list, not null", st, body, 200, "[]")

	st, body = call("POST", "/v1/invite", ravi.AccessToken, "")
	expect("create", st, body, 201, `"code"`)
	var made struct{ Code string }
	if err := json.Unmarshal([]byte(body), &made); err != nil || made.Code == "" {
		t.Fatalf("no code in %q", body)
	}

	st, body = call("POST", "/v1/invite/redeem", ravi.AccessToken, `{"code":"`+made.Code+`"}`)
	expect("own code", st, body, 400, "own_code")
	st, body = call("POST", "/v1/invite/redeem", meena.AccessToken, `{"code":"AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AA"}`)
	expect("unknown code", st, body, 404, "invalid_code")
	st, body = call("POST", "/v1/invite/redeem", meena.AccessToken, `{"code":"`+made.Code+`"}`)
	expect("redeem", st, body, 200, `"already_connected":false`)
	if !strings.Contains(body, `"display_name":"Ravi"`) || strings.Contains(body, "username") {
		t.Errorf("the reply must name the person and nothing more: %s", body)
	}
	st, body = call("POST", "/v1/invite/redeem", meena.AccessToken, `{"code":"`+made.Code+`"}`)
	expect("redeem again", st, body, 200, `"already_connected":true`)

	st, body = call("GET", "/v1/connections", meena.AccessToken, "")
	expect("list", st, body, 200, `"display_name":"Ravi"`)

	st, body = call("DELETE", "/v1/connections/"+ravi.User.ID, meena.AccessToken, "")
	expect("remove", st, body, 204, "")
	st, body = call("DELETE", "/v1/connections/"+ravi.User.ID, meena.AccessToken, "")
	expect("remove again", st, body, 404, "not_found")
	st, body = call("GET", "/v1/connections", ravi.AccessToken, "")
	expect("ravi is cut off too", st, body, 200, "[]")
}
