package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cammut/internal/store"
)

func TestSetupLocalhostAndIdempotency(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cammut-local")
	var out bytes.Buffer
	err := run([]string{
		"setup",
		"-mode", "localhost",
		"-dir", dir,
		"-admin-user", "operator",
		"-token-label", "local-agent",
		"-non-interactive",
	}, &out)
	if err != nil {
		t.Fatalf("setup localhost failed: %v\nout=%s", err, out.String())
	}

	envBytes, err := os.ReadFile(filepath.Join(dir, "cammut.env"))
	if err != nil {
		t.Fatalf("read cammut.env: %v", err)
	}
	envText := string(envBytes)
	for _, want := range []string{
		"CAMMUT_MODE=localhost",
		"CAMMUT_SITE_ORIGIN=http://127.0.0.1:7421",
		"CAMMUT_LISTEN=127.0.0.1:7421",
		"CAMMUT_ADMIN_LISTEN=127.0.0.1:7422",
		"ARC_CRAWLER_UPSTREAM_KEY=",
		"ARXLOIT_UPSTREAM_KEY=",
	} {
		if !strings.Contains(envText, want) {
			t.Fatalf("cammut.env missing %q:\n%s", want, envText)
		}
	}

	key1, err := os.ReadFile(filepath.Join(dir, "vault.key"))
	if err != nil || len(key1) == 0 {
		t.Fatalf("vault.key missing or empty: %v", err)
	}

	mcpBytes, err := os.ReadFile(filepath.Join(dir, "mcp-client-config.json"))
	if err != nil {
		t.Fatalf("read mcp-client-config.json: %v", err)
	}
	var mcpCfg map[string]any
	if err := json.Unmarshal(mcpBytes, &mcpCfg); err != nil {
		t.Fatalf("invalid mcp-client-config.json: %v", err)
	}
	if !strings.Contains(string(mcpBytes), "http://127.0.0.1:7421/mcp") {
		t.Fatalf("expected localhost MCP URL in config: %s", mcpBytes)
	}

	for _, script := range []string{"start-cammut.sh", "start-cammut.ps1", "start-cammut.cmd", "initial-credentials.txt"} {
		if _, err := os.Stat(filepath.Join(dir, script)); err != nil {
			t.Fatalf("expected %s: %v", script, err)
		}
	}
	credText, _ := os.ReadFile(filepath.Join(dir, "initial-credentials.txt"))
	if !strings.Contains(string(credText), "created user operator") || !strings.Contains(string(credText), "created MCP token local-agent") {
		t.Fatalf("expected one-time admin and token credentials persisted in initial-credentials.txt, got:\n%s", credText)
	}

	st, err := store.Open(filepath.Join(dir, "cammut.db"))
	if err != nil {
		t.Fatalf("open cammut.db: %v", err)
	}
	ups, err := st.ListUpstreams()
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	toks, err := st.ListTokens()
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(ups) < 2 {
		t.Fatalf("expected arxloit and arc-crawler upstreams registered, got %+v", ups)
	}
	if len(toks) != 1 || toks[0].Label != "local-agent" {
		t.Fatalf("expected local-agent token, got %+v", toks)
	}

	// Re-running setup idempotently must preserve vault.key and upstream bearer keys.
	var out2 bytes.Buffer
	if err := run([]string{"setup", "-mode", "localhost", "-dir", dir, "-non-interactive"}, &out2); err != nil {
		t.Fatalf("second setup failed: %v", err)
	}
	key2, _ := os.ReadFile(filepath.Join(dir, "vault.key"))
	if !bytes.Equal(key1, key2) {
		t.Fatal("idempotent setup overwrote vault.key")
	}
}

func TestSetupCustomDomainVMAndInjectionRejection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cammut-vm")
	var out bytes.Buffer
	err := run([]string{
		"install",
		"-mode", "domain",
		"-domain", "https://Cammut.VM-Host.Example.org/",
		"-tls-email", "ops@example.org",
		"-dir", dir,
		"-non-interactive",
	}, &out)
	if err != nil {
		t.Fatalf("install domain mode failed: %v\nout=%s", err, out.String())
	}

	envBytes, err := os.ReadFile(filepath.Join(dir, "cammut.env"))
	if err != nil {
		t.Fatal(err)
	}
	envText := string(envBytes)
	for _, want := range []string{
		"CAMMUT_MODE=domain",
		"CAMMUT_DOMAIN=cammut.vm-host.example.org",
		"CAMMUT_SITE_ORIGIN=https://cammut.vm-host.example.org",
		"CAMMUT_TLS_EMAIL=ops@example.org",
		"CAMMUT_LOGIN_FLAG=-public-login",
	} {
		if !strings.Contains(envText, want) {
			t.Fatalf("cammut.env missing %q:\n%s", want, envText)
		}
	}

	caddyBytes, err := os.ReadFile(filepath.Join(dir, "Caddyfile"))
	if err != nil {
		t.Fatalf("expected Caddyfile in domain mode: %v", err)
	}
	caddyText := string(caddyBytes)
	if !strings.Contains(caddyText, "cammut.vm-host.example.org {") || !strings.Contains(caddyText, "tls ops@example.org") || !strings.Contains(caddyText, "reverse_proxy 127.0.0.1:7421") {
		t.Fatalf("unexpected Caddyfile:\n%s", caddyText)
	}
	if err := run([]string{"setup", "-mode", "domain", "-domain", "cammut.example.org", "-tls-email", "evil@example.org\nrespond / 200", "-dir", t.TempDir(), "-non-interactive"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected newline injection in -tls-email to be rejected")
	}
	if strings.Contains(caddyText, "7422") {
		t.Fatalf("Caddyfile must never expose private SSH admin port 7422:\n%s", caddyText)
	}

	for _, unit := range []string{
		filepath.Join(dir, "systemd", "cammut.service"),
		filepath.Join(dir, "systemd", "cammut-upstreams.service"),
		filepath.Join(dir, "compose.override.yaml"),
	} {
		if _, err := os.Stat(unit); err != nil {
			t.Fatalf("expected %s in domain mode: %v", unit, err)
		}
	}

	// Reject malformed, loopback, IP-literal, path-bearing, or Caddyfile-injecting domains.
	badDomains := []string{
		"",
		"localhost",
		"127.0.0.1",
		"203.0.113.10",
		"singlelabel",
		"cammut.example.org/console",
		"cammut.example.org:8443",
		"user:pass@cammut.example.org",
		"evil.example.org {\nrespond / 200\n}",
		"-flag.example.org",
	}
	for _, bad := range badDomains {
		var errOut bytes.Buffer
		if err := run([]string{"setup", "-mode", "domain", "-domain", bad, "-dir", t.TempDir(), "-non-interactive"}, &errOut); err == nil {
			t.Fatalf("expected invalid domain %q to be rejected", bad)
		}
	}
}

func TestSetupInteractiveWizardPromptsForDomain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cammut-wizard")
	answers := []string{
		"2",                          // [2] Custom Domain on a VM
		"gateway.selfhost.example",   // Domain
		dir,                          // Data directory
		"operator",                   // Initial admin username
		"y",                          // Create initial agent token
	}
	idx := 0
	origReadLine := readLine
	readLine = func(prompt string) (string, error) {
		if idx >= len(answers) {
			return "", nil
		}
		a := answers[idx]
		idx++
		return a, nil
	}
	defer func() { readLine = origReadLine }()

	var out bytes.Buffer
	if err := run([]string{"setup", "-interactive"}, &out); err != nil {
		t.Fatalf("interactive setup failed: %v\nout=%s", err, out.String())
	}
	envBytes, err := os.ReadFile(filepath.Join(dir, "cammut.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envBytes), "CAMMUT_SITE_ORIGIN=https://gateway.selfhost.example") {
		t.Fatalf("interactive wizard did not persist custom domain:\n%s", envBytes)
	}
	if !strings.Contains(out.String(), "created user operator") {
		t.Fatalf("interactive wizard did not create operator user:\n%s", out.String())
	}
}
