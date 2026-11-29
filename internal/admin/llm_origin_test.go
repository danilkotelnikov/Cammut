package admin

import "testing"

func TestChangingOnlyThePortOfAProviderNeedsTheConfirmationToo(t *testing.T) {
	a := newLLMAPI(t)
	tok := a.login()
	add := map[string]any{"id": "ported", "kind": "openai", "base_url": "https://api.example.com:8443/v1", "confirm_host": "api.example.com", "secret_name": ""}
	if r := a.req("POST", "/api/v1/llm/providers", add, tok); r.StatusCode != 201 {
		t.Fatalf("%d", r.StatusCode)
	}
	patch := map[string]any{"base_url": "https://api.example.com:9443/v1"}
	if r := a.req("PATCH", "/api/v1/llm/providers/ported", patch, tok); r.StatusCode != 400 {
		t.Fatalf("a port change moves the key to another service: %d", r.StatusCode)
	}
	patch["confirm_host"] = "api.example.com"
	if r := a.req("PATCH", "/api/v1/llm/providers/ported", patch, tok); r.StatusCode != 204 {
		t.Fatalf("%d", r.StatusCode)
	}
	// a path-only change on the same origin needs nothing
	if r := a.req("PATCH", "/api/v1/llm/providers/ported", map[string]any{"base_url": "https://api.example.com:9443/v2"}, tok); r.StatusCode != 204 {
		t.Fatalf("%d", r.StatusCode)
	}
}
