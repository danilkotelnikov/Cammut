package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cammut/internal/arxloit"
)

func TestLoopbackEnforcementAndBearerAuth(t *testing.T) {
	if err := checkLoopback("0.0.0.0:8766"); err == nil {
		t.Fatal("expected wildcard address to be rejected")
	}
	if err := checkLoopback("127.0.0.1:8766"); err != nil {
		t.Fatalf("expected 127.0.0.1 to be accepted: %v", err)
	}
	if _, err := bearerGuard("short", func() *mcp.Server { return nil }); err == nil {
		t.Fatal("expected short bearer secret to be rejected")
	}

	svc, err := arxloit.Default()
	if err != nil {
		t.Fatal(err)
	}
	const key = "test_secret_token_32_characters_ok"
	h, err := bearerGuard(key, func() *mcp.Server { return arxloit.NewMCPServer(svc) })
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	// Unauthenticated POST /mcp must return 401
	resp, err := http.Post(ts.URL+"/mcp", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer, got %d", resp.StatusCode)
	}

	// Authenticated MCP client lists all 5 arxloit tools
	cl := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+key)
			return http.DefaultTransport.RoundTrip(r)
		}),
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           cl,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("expected 5 arxloit tools, got %+v err=%v", tools, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
