package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func llmDo(t *testing.T, db, key string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(append([]string{"llm"}, append(args, "-db", db, "-key", key)...), &out)
	return out.String(), err
}

func withHost(t *testing.T, answer string) {
	t.Helper()
	old := readLine
	t.Cleanup(func() { readLine = old })
	readLine = func(string) (string, error) { return answer, nil }
}

const cliKey = "nvapi-CLI-SECRET-VALUE-123"

func TestProviderAddTakesTheKeyFromTheHiddenPromptAndPinsItToTheConfirmedHost(t *testing.T) {
	db, key := setup(t)
	withPasswords(t, cliKey)
	// there is no key flag, on purpose
	if _, err := llmDo(t, db, key, "provider", "add", "-id", "x", "-key-value", cliKey); err == nil {
		t.Fatal("a key flag must not exist")
	}
	// a wrong host confirmation saves nothing, not even the key
	withHost(t, "somewhere.else")
	if _, err := llmDo(t, db, key, "provider", "add", "-id", "nvidia-nim", "-preset", "nvidia-nim"); err == nil {
		t.Fatal("wrong host")
	}
	_, _, v := openAuth(t, db, key)
	if ms, _ := v.Meta(); len(ms) != 0 {
		t.Fatalf("nothing may be stored: %+v", ms)
	}
	withHost(t, "integrate.api.nvidia.com")
	out, err := llmDo(t, db, key, "provider", "add", "-id", "nvidia-nim", "-preset", "nvidia-nim")
	if err != nil || strings.Contains(out, "CLI-SECRET") {
		t.Fatalf("%q %v", out, err)
	}
	pol, ok := v.Policy("NVIDIA_API_KEY")
	if !ok || pol.Purpose != "llm-provider-key" || len(pol.Hosts) != 1 || pol.Hosts[0] != "integrate.api.nvidia.com" {
		t.Fatalf("%+v", pol)
	}
	out, _ = llmDo(t, db, key, "provider", "list")
	if !strings.Contains(out, "nvidia-nim") || !strings.Contains(out, "integrate.api.nvidia.com") || !strings.Contains(out, "30") || !strings.Contains(out, "stored") || strings.Contains(out, "CLI-SECRET") {
		t.Fatalf("%s", out)
	}
	// limits are editable
	if _, err := llmDo(t, db, key, "provider", "set", "-id", "nvidia-nim", "-rpm", "20", "-concurrency", "1"); err != nil {
		t.Fatal(err)
	}
	out, _ = llmDo(t, db, key, "provider", "list")
	if !strings.Contains(out, "20") {
		t.Fatalf("%s", out)
	}
	if out, err = llmDo(t, db, key, "presets"); err != nil || !strings.Contains(out, "gemini") || !strings.Contains(out, "generativelanguage.googleapis.com/v1beta/openai/") || strings.Contains(strings.ToLower(out), "vertex") {
		t.Fatalf("%s %v", out, err)
	}
}

func TestEndToEndFromDiscoveryToAQualifiedHindsightRole(t *testing.T) {
	db, key := setup(t)
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.Method == "GET" {
			io.WriteString(w, `{"data":[{"id":"alpha"},{"id":"beta"}]}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		reply := "PONG"
		if strings.Contains(string(body), "json_object") {
			reply = `{\"ok\":true,\"word\":\"pong\"}`
		}
		io.WriteString(w, `{"id":"c","choices":[{"index":0,"message":{"role":"assistant","content":"`+reply+`"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer srv.Close()
	host := strings.Split(strings.TrimPrefix(srv.URL, "http://"), ":")[0]
	withPasswords(t, cliKey)
	withHost(t, host)
	if out, err := llmDo(t, db, key, "provider", "add", "-id", "local", "-kind", "openai", "-url", srv.URL, "-private"); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	if out, err := llmDo(t, db, key, "provider", "discover", "-id", "local"); err != nil || !strings.Contains(out, "found 2, added 2") {
		t.Fatalf("%s %v", out, err)
	}
	if out, _ := llmDo(t, db, key, "model", "list", "-provider", "local"); !strings.Contains(out, "local/alpha") || !strings.Contains(out, "unknown") {
		t.Fatalf("a discovered model is disabled with an unknown price: %s", out)
	}
	if _, err := llmDo(t, db, key, "model", "enable", "-provider", "local", "-id", "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := llmDo(t, db, key, "model", "price", "-provider", "local", "-id", "alpha", "-in", "0.5"); err == nil {
		t.Fatal("one price alone must be refused")
	}
	if out, err := llmDo(t, db, key, "model", "price", "-provider", "local", "-id", "alpha", "-in", "0", "-out", "0"); err != nil || !strings.Contains(out, "0/0") {
		t.Fatalf("%s %v", out, err)
	}
	out, err := llmDo(t, db, key, "test", "-provider", "local", "-model", "alpha")
	if err != nil || !strings.Contains(out, "ok ") || !strings.Contains(out, "tokens=3+1") {
		t.Fatalf("%s %v", out, err)
	}
	if gotAuth != "Bearer "+cliKey {
		t.Fatal("the vault key goes to the provider")
	}
	// qualify prints a verdict per capability and never the prompt or the answer
	out, err = llmDo(t, db, key, "qualify", "-provider", "local", "-model", "alpha", "-long-chars", "3000", "-only", "plain_chat,json_object")
	if err != nil || !strings.Contains(out, "PASS  plain_chat") || !strings.Contains(out, "PASS  json_object") || strings.Contains(out, "PONG") || strings.Contains(out, "CLI-SECRET") {
		t.Fatalf("%s %v", out, err)
	}
	if !strings.Contains(out, "hindsight-retain") || strings.Contains(out, "hindsight-reflect") {
		t.Fatalf("it qualifies for retain/consolidate (plain + json_object) but not reflect: %s", out)
	}
	// reflect needs tool modes the model has not passed: refused, then forced on purpose
	if _, err := llmDo(t, db, key, "role", "set", "-role", "hindsight-reflect", "-chain", "local/alpha"); err == nil || !strings.Contains(err.Error(), "has not passed qualification") {
		t.Fatalf("%v", err)
	}
	if _, err := llmDo(t, db, key, "role", "set", "-role", "hindsight-retain", "-chain", "local/alpha,gc/minimax-m2.7", "-budget", "2.5", "-rpm", "10"); err != nil {
		t.Fatalf("a qualified model is accepted: %v", err)
	}
	if out, err = llmDo(t, db, key, "role", "set", "-role", "hindsight-reflect", "-chain", "local/alpha", "-force"); err != nil || !strings.Contains(out, "no restart") {
		t.Fatalf("%s %v", out, err)
	}
	out, _ = llmDo(t, db, key, "role", "list")
	if !strings.Contains(out, "hindsight-retain") || !strings.Contains(out, "local/alpha,gc/minimax-m2.7") || !strings.Contains(out, "$2.5") {
		t.Fatalf("%s", out)
	}
	// a provider named by a chain cannot be removed
	if _, err := llmDo(t, db, key, "provider", "rm", "-id", "local"); err == nil || !strings.Contains(err.Error(), "hindsight-") {
		t.Fatalf("%v", err)
	}
	if out, err = llmDo(t, db, key, "usage", "-days", "1"); err != nil || !strings.Contains(out, "direct") {
		t.Fatalf("%s %v", out, err)
	}
	if out, err = llmDo(t, db, key, "test", "-role", "hindsight-retain"); err != nil || !strings.Contains(out, "served by local/alpha") {
		t.Fatalf("%s %v", out, err)
	}
}
