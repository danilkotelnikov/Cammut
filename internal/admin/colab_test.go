package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"cammut/internal/colab"
	"cammut/internal/store"
	"cammut/internal/vault"
)

func TestColabConsoleAPIFlowAndGuards(t *testing.T) {
	var fakeGoogle *httptest.Server
	fakeGoogle = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok-admin-1",
				"refresh_token": "ref-admin-secret",
				"expires_in":    3600,
				"scope":         "openid https://www.googleapis.com/auth/colaboratory",
			})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"sub": "u-admin", "email": "owner@example.com"})
		case "/tun/m/ccu-info":
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{"paidComputeUnitsBalance": 500.0, "consumptionRateHourly": 2.0, "assignmentsCount": 0})
		case "/tun/m/assignments":
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{"assignments": []any{}})
		case "/tun/m/assign":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, ")]}'\n{\"token\":\"xsrf-1\"}")
				return
			}
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"endpoint":    "m-s-a100-1",
				"accelerator": "A100",
				"variant":     1,
				"runtimeProxyInfo": map[string]any{
					"token":                 "proxy-1",
					"tokenExpiresInSeconds": 3600,
					"url":                   fakeGoogle.URL,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeGoogle.Close()

	cst, err := store.Open(filepath.Join(t.TempDir(), "colab_admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cst.Close() })
	cv, err := vault.New(bytes.Repeat([]byte{4}, vault.KeySize), cst)
	if err != nil {
		t.Fatal(err)
	}
	a := newAPI(t, func(cfg *Config) {
		cfg.Colab = colab.New(colab.Options{
			Store:                cst,
			Vault:                cv,
			TokenURL:             fakeGoogle.URL + "/token",
			UserInfoURL:          fakeGoogle.URL + "/userinfo",
			ColabBaseURL:         fakeGoogle.URL,
			TLS:                  fakeGoogle.Client().Transport.(*http.Transport).TLSClientConfig,
			AllowLoopbackRuntime: true,
		})
	})

	if a.req("GET", "/api/v1/colab/status", nil, "").StatusCode != http.StatusUnauthorized {
		t.Fatal("colab status must require admin session")
	}
	sessCookie := a.login()
	if a.req("POST", "/api/v1/colab/auth/start", map[string]any{"label": "pro1"}, sessCookie, func(r *http.Request) {
		r.Header.Del("X-Requested-With")
	}).StatusCode != http.StatusForbidden {
		t.Fatal("colab auth start must enforce CSRF header")
	}

	var startResp colab.AuthStartResponse
	r := a.req("POST", "/api/v1/colab/auth/start", map[string]any{"label": "pro1"}, sessCookie)
	decode(t, r, &startResp)
	if r.StatusCode != http.StatusOK || startResp.State == "" || !strings.Contains(startResp.AuthURL, "accounts.google.com") {
		t.Fatalf("auth start: %d %+v", r.StatusCode, startResp)
	}

	var completeResp struct {
		Account colab.AccountView `json:"account"`
	}
	r = a.req("POST", "/api/v1/colab/auth/complete", map[string]any{"state": startResp.State, "code": "oauth-code-123"}, sessCookie)
	decode(t, r, &completeResp)
	if r.StatusCode != http.StatusCreated || completeResp.Account.Email != "owner@example.com" {
		t.Fatalf("auth complete: %d %+v", r.StatusCode, completeResp)
	}

	var sessCreated struct {
		Session colab.SessionView `json:"session"`
	}
	r = a.req("POST", "/api/v1/colab/sessions", map[string]any{"session": "bench-a100", "gpu": "A100"}, sessCookie)
	decode(t, r, &sessCreated)
	if r.StatusCode != http.StatusCreated || sessCreated.Session.Hardware != "A100" {
		t.Fatalf("session create: %d %+v", r.StatusCode, sessCreated)
	}

	if a.req("DELETE", "/api/v1/colab/accounts/"+completeResp.Account.ID, nil, sessCookie).StatusCode != http.StatusNoContent {
		t.Fatal("account delete failed")
	}
}
