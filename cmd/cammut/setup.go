package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/term"

	"cammut/internal/auth"
	"cammut/internal/llm"
	"cammut/internal/store"
	"cammut/internal/vault"
)

var (
	fqdnLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	tlsEmailRe  = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,63}$`)
)

func normalizeTLSEmail(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > 254 || !tlsEmailRe.MatchString(s) {
		return "", fmt.Errorf("invalid -tls-email %q (expected address such as ops@example.org)", raw)
	}
	return s, nil
}

func normalizeInstallDomain(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("custom domain is required in domain mode (for example cammut.example.org)")
	}
	for _, r := range s {
		if r <= 0x20 || r >= 0x7f || strings.ContainsRune(`{}"'\;$`+"`", r) {
			return "", fmt.Errorf("invalid characters in domain %q", raw)
		}
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "https://") {
		s = s[len("https://"):]
	} else if strings.HasPrefix(low, "http://") {
		return "", errors.New("custom domain mode requires HTTPS; omit http:// and enter your domain name")
	}
	s = strings.TrimSuffix(s, "/")
	if strings.ContainsAny(s, "/:@?#") {
		return "", fmt.Errorf("enter a bare domain name without path, port, query, or credentials (got %q)", raw)
	}
	host := strings.ToLower(s)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", errors.New("use -mode localhost for localhost deployments, or provide a routable FQDN for -mode domain")
	}
	if net.ParseIP(host) != nil {
		return "", errors.New("domain mode requires a DNS domain name (not a raw IP literal) so TLS certificates can be issued")
	}
	if len(host) > 253 || !strings.Contains(host, ".") {
		return "", fmt.Errorf("domain %q must be a fully qualified domain name (for example cammut.example.org)", raw)
	}
	labels := strings.Split(host, ".")
	for _, lb := range labels {
		if !fqdnLabelRe.MatchString(lb) {
			return "", fmt.Errorf("invalid DNS label %q in domain %q", lb, raw)
		}
	}
	if len(labels[len(labels)-1]) < 2 {
		return "", fmt.Errorf("invalid top-level domain in %q", raw)
	}
	return host, nil
}

func defaultInstallDir() string {
	if v := strings.TrimSpace(os.Getenv("CAMMUT_HOME")); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" {
			return filepath.Join(lad, "Cammut")
		}
	} else if os.Geteuid() == 0 {
		return "/var/lib/cammut"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cammut")
	}
	return "cammut-data"
}

func randomHexSecret(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func parseEnvMap(path string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func setupCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	mode := fs.String("mode", "", "deployment mode: localhost or domain")
	domain := fs.String("domain", "", "custom FQDN when -mode=domain (e.g. cammut.example.org)")
	tlsEmail := fs.String("tls-email", "", "optional Let's Encrypt ACME notification email when -mode=domain")
	dir := fs.String("dir", "", "installation data & config directory")
	listen := fs.String("listen", "127.0.0.1:7421", "gateway loopback listen address")
	adminListen := fs.String("admin-listen", "127.0.0.1:7422", "private SSH/local console loopback listen address")
	adminUser := fs.String("admin-user", "", "optional initial console admin username to create")
	tokenLabel := fs.String("token-label", "", "optional initial scoped MCP client token label to create")
	tokenScopes := fs.String("token-scopes", "memory/*,library/*,arxloit/*,arc-crawler/*,colab/*,hindsight/*,llm/role/auto", "comma-separated scopes for -token-label")
	nonInteractive := fs.Bool("non-interactive", false, "run without interactive prompts")
	forceInteractive := fs.Bool("interactive", false, "force interactive prompts (used by setup wizard)")
	binDirFlag := fs.String("bin-dir", "", "directory containing cammut and cammut-upstreams binaries")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if err := checkAdminListen(*adminListen); err != nil {
		return err
	}

	isTTY := *forceInteractive || (!*nonInteractive && term.IsTerminal(int(os.Stdin.Fd())))
	chosenMode := strings.ToLower(strings.TrimSpace(*mode))
	chosenDomain := strings.TrimSpace(*domain)
	chosenDir := strings.TrimSpace(*dir)
	chosenAdmin := strings.TrimSpace(*adminUser)
	chosenToken := strings.TrimSpace(*tokenLabel)

	if isTTY {
		fmt.Fprintln(out, "=== Cammut Setup Wizard ===")
		if chosenMode == "" {
			ans, err := readLine("Choose hosting mode — [1] Localhost (127.0.0.1) or [2] Custom Domain on this VM (HTTPS) [1]: ")
			if err != nil {
				return err
			}
			switch strings.ToLower(strings.TrimSpace(ans)) {
			case "", "1", "localhost", "local":
				chosenMode = "localhost"
			case "2", "domain", "vm", "custom":
				chosenMode = "domain"
			default:
				return fmt.Errorf("unknown mode selection %q (choose 1 for localhost or 2 for custom domain)", ans)
			}
		}
		if chosenMode == "domain" && chosenDomain == "" {
			ans, err := readLine("Enter your custom domain (for example cammut.example.org): ")
			if err != nil {
				return err
			}
			chosenDomain = ans
		}
		if chosenDir == "" {
			defDir := defaultInstallDir()
			ans, err := readLine(fmt.Sprintf("Data and configuration directory [%s]: ", defDir))
			if err != nil {
				return err
			}
			if strings.TrimSpace(ans) != "" {
				chosenDir = strings.TrimSpace(ans)
			} else {
				chosenDir = defDir
			}
		}
		if chosenAdmin == "" {
			ans, err := readLine("Initial console admin username (leave blank to skip): ")
			if err != nil {
				return err
			}
			chosenAdmin = strings.TrimSpace(ans)
		}
		if chosenToken == "" {
			ans, err := readLine("Create initial MCP agent token 'default-agent'? [Y/n]: ")
			if err != nil {
				return err
			}
			a := strings.ToLower(strings.TrimSpace(ans))
			if a == "" || a == "y" || a == "yes" {
				chosenToken = "default-agent"
			}
		}
	}

	if chosenMode == "" {
		if chosenDomain != "" {
			chosenMode = "domain"
		} else {
			chosenMode = "localhost"
		}
	}
	if chosenMode != "localhost" && chosenMode != "domain" {
		return fmt.Errorf("invalid -mode %q: must be 'localhost' or 'domain'", chosenMode)
	}
	if chosenDir == "" {
		chosenDir = defaultInstallDir()
	}
	absDir, err := filepath.Abs(chosenDir)
	if err != nil {
		return err
	}

	siteOrigin := "http://" + *listen
	cleanDomain := "localhost"
	cleanTLSEmail, err := normalizeTLSEmail(*tlsEmail)
	if err != nil {
		return err
	}
	if chosenMode == "domain" {
		cleanDomain, err = normalizeInstallDomain(chosenDomain)
		if err != nil {
			return err
		}
		siteOrigin = "https://" + cleanDomain
	}

	archiveDir := filepath.Join(absDir, "archive")
	downloadsDir := filepath.Join(absDir, "downloads")
	for _, sub := range []string{absDir, archiveDir, downloadsDir} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", sub, err)
		}
	}

	keyPath := filepath.Join(absDir, "vault.key")
	if _, err := os.Stat(keyPath); errors.Is(err, os.ErrNotExist) {
		if err := vault.InitKey(keyPath); err != nil {
			return fmt.Errorf("vault-init: %w", err)
		}
		fmt.Fprintf(out, "vault key created: %s\n", keyPath)
	} else if err != nil {
		return err
	} else {
		fmt.Fprintf(out, "vault key preserved: %s\n", keyPath)
	}

	envPath := filepath.Join(absDir, "cammut.env")
	prevEnv := parseEnvMap(envPath)
	crawlerKey := prevEnv["ARC_CRAWLER_UPSTREAM_KEY"]
	if len(crawlerKey) < 32 {
		if crawlerKey, err = randomHexSecret(32); err != nil {
			return err
		}
	}
	arxloitKey := prevEnv["ARXLOIT_UPSTREAM_KEY"]
	if len(arxloitKey) < 32 {
		if arxloitKey, err = randomHexSecret(32); err != nil {
			return err
		}
	}

	loginFlag := ""
	if chosenMode == "domain" {
		loginFlag = "-public-login"
	}
	dbPath := filepath.Join(absDir, "cammut.db")
	envLines := []string{
		"# Generated by cammut setup -- mode=" + chosenMode,
		"# Switch CAMMUT_LOGIN_FLAG to -public-login-github-only if an outer CDN hides real client IPs.",
		"CAMMUT_MODE=" + chosenMode,
		"CAMMUT_DOMAIN=" + cleanDomain,
		"CAMMUT_SITE_ORIGIN=" + siteOrigin,
		"CAMMUT_TLS_EMAIL=" + cleanTLSEmail,
		"CAMMUT_LOGIN_FLAG=" + loginFlag,
		"CAMMUT_DB=" + filepath.ToSlash(dbPath),
		"CAMMUT_VAULT_KEY=" + filepath.ToSlash(keyPath),
		"CAMMUT_ARCHIVE_DIR=" + filepath.ToSlash(archiveDir),
		"CAMMUT_LISTEN=" + *listen,
		"CAMMUT_ADMIN_LISTEN=" + *adminListen,
		"ARC_CRAWLER_UPSTREAM_KEY=" + crawlerKey,
		"ARXLOIT_UPSTREAM_KEY=" + arxloitKey,
	}
	if err := os.WriteFile(envPath, []byte(strings.Join(envLines, "\n")+"\n"), 0o600); err != nil {
		return fmt.Errorf("write cammut.env: %w", err)
	}

	keyBytes, err := vault.LoadKey(keyPath)
	if err != nil {
		return err
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	v, err := vault.New(keyBytes, st)
	if err != nil {
		return err
	}
	reg := llm.NewRegistry(st.DB())
	if err := reg.Seed(context.Background()); err != nil {
		return fmt.Errorf("seed llm registry: %w", err)
	}

	// Register built-in loopback MCP upstreams idempotently.
	existingUps, err := st.ListUpstreams()
	if err != nil {
		return err
	}
	haveUp := map[string]bool{}
	for _, u := range existingUps {
		haveUp[u.Name] = true
	}
	for _, defUp := range []store.Upstream{
		{Name: "arc-crawler", URL: "http://127.0.0.1:8766/mcp", BearerEnv: "ARC_CRAWLER_UPSTREAM_KEY", Enabled: true},
		{Name: "arxloit", URL: "http://127.0.0.1:8767/mcp", BearerEnv: "ARXLOIT_UPSTREAM_KEY", Enabled: true},
	} {
		if !haveUp[defUp.Name] {
			if err := st.AddUpstream(defUp); err != nil {
				return fmt.Errorf("register upstream %s: %w", defUp.Name, err)
			}
		}
	}

	var credBuf bytes.Buffer
	credOut := io.MultiWriter(out, &credBuf)
	wroteCreds := false

	if chosenAdmin != "" {
		a, err := auth.New(st, v, auth.NewHasher(1, 0))
		if err != nil {
			return err
		}
		pw := generatePassphrase()
		if enr, err := a.CreateUser(chosenAdmin, pw); err == nil {
			fmt.Fprintf(credOut, "created user %s\npassword: %s\n(shown once; store it in your password manager)\n", chosenAdmin, pw)
			printEnrollment(credOut, enr)
			wroteCreds = true
		} else {
			fmt.Fprintf(out, "admin user %s skipped (%v)\n", chosenAdmin, err)
		}
	}

	createdPlainToken := "<YOUR_CAMMUT_TOKEN>"
	if chosenToken != "" {
		haveTok := false
		if toks, err := st.ListTokens(); err == nil {
			for _, tk := range toks {
				if tk.Label == chosenToken && !tk.Revoked {
					haveTok = true
					break
				}
			}
		}
		if !haveTok {
			plain, tok, err := st.CreateTokenOpts(chosenToken, splitScopes(*tokenScopes), time.Time{}, "lazy")
			if err != nil {
				return fmt.Errorf("create token %s: %w", chosenToken, err)
			}
			createdPlainToken = plain
			fmt.Fprintf(credOut, "created MCP token %s (shown once): %s\n", tok.Label, plain)
			wroteCreds = true
		}
	}

	credFilePath := ""
	if wroteCreds {
		credFilePath = filepath.Join(absDir, "initial-credentials.txt")
		header := "# One-time Cammut bootstrap credentials (delete this file after copying into your password manager)\n" +
			"# Web console: " + siteOrigin + "/console/\n\n"
		if err := os.WriteFile(credFilePath, []byte(header+credBuf.String()), 0o600); err != nil {
			return fmt.Errorf("write initial-credentials.txt: %w", err)
		}
	}

	binDir := strings.TrimSpace(*binDirFlag)
	if binDir == "" {
		if exe, err := os.Executable(); err == nil {
			binDir = filepath.Dir(exe)
		} else {
			binDir = "/usr/local/bin"
		}
	}

	if err := writeLaunchersAndMCPConfig(absDir, binDir, chosenMode, cleanDomain, cleanTLSEmail, siteOrigin, *listen, *adminListen, createdPlainToken); err != nil {
		return err
	}

	fmt.Fprintf(out, "\nCammut setup complete (%s mode).\n", chosenMode)
	fmt.Fprintf(out, "  Config:      %s\n", envPath)
	if credFilePath != "" {
		fmt.Fprintf(out, "  Credentials: %s\n", credFilePath)
	}
	fmt.Fprintf(out, "  MCP door:    %s/mcp\n", siteOrigin)
	if chosenMode == "domain" {
		fmt.Fprintf(out, "  Web console: %s/console/ (or SSH tunnel http://cammut.localhost:%s/console/)\n", siteOrigin, portOnly(*adminListen))
		fmt.Fprintf(out, "  Caddy TLS:   %s\n", filepath.Join(absDir, "Caddyfile"))
		fmt.Fprintf(out, "  Systemd:     %s\n", filepath.Join(absDir, "systemd"))
	} else {
		fmt.Fprintf(out, "  Web console: http://cammut.localhost:%s/console/\n", portOnly(*adminListen))
	}
	return nil
}

func portOnly(addr string) string {
	if _, p, err := net.SplitHostPort(addr); err == nil && p != "" {
		return p
	}
	return "7422"
}

func writeLaunchersAndMCPConfig(absDir, binDir, mode, domain, tlsEmail, siteOrigin, listen, adminListen, bearerPlaceholder string) error {
	slashDir := filepath.ToSlash(absDir)
	slashBin := filepath.ToSlash(binDir)

	shScript := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
DIR=%q
BIN_DIR=%q
set -a
source "$DIR/cammut.env"
set +a
if [ -x "$BIN_DIR/cammut-upstreams" ]; then
  "$BIN_DIR/cammut-upstreams" -download-root "$DIR/downloads" &
  UP_PID=$!
  trap 'kill "$UP_PID" 2>/dev/null || true' EXIT
fi
EXTRA_FLAGS=()
if [ -n "${CAMMUT_LOGIN_FLAG:-}" ]; then
  EXTRA_FLAGS+=("$CAMMUT_LOGIN_FLAG")
fi
exec "$BIN_DIR/cammut" serve \
  -db "$CAMMUT_DB" \
  -vault-key "$CAMMUT_VAULT_KEY" \
  -archive-dir "$CAMMUT_ARCHIVE_DIR" \
  -listen "$CAMMUT_LISTEN" \
  -admin-listen "$CAMMUT_ADMIN_LISTEN" \
  -site-origin "$CAMMUT_SITE_ORIGIN" \
  "${EXTRA_FLAGS[@]}"
`, slashDir, slashBin)
	if err := os.WriteFile(filepath.Join(absDir, "start-cammut.sh"), []byte(shScript), 0o700); err != nil {
		return err
	}

	psScript := fmt.Sprintf(`$ErrorActionPreference = "Stop"
$Dir = %q
$BinDir = %q
Get-Content (Join-Path $Dir "cammut.env") | ForEach-Object {
  $line = $_.Trim()
  if ($line -and -not $line.StartsWith("#")) {
    $parts = $line.Split("=", 2)
    if ($parts.Length -eq 2) { [System.Environment]::SetEnvironmentVariable($parts[0], $parts[1], "Process") }
  }
}
$upExe = Join-Path $BinDir "cammut-upstreams.exe"
$upProc = $null
if (Test-Path $upExe) {
  $upProc = Start-Process -FilePath $upExe -ArgumentList @("-download-root", (Join-Path $Dir "downloads")) -PassThru -WindowStyle Hidden
}
$serveArgs = @("serve", "-db", $env:CAMMUT_DB, "-vault-key", $env:CAMMUT_VAULT_KEY, "-archive-dir", $env:CAMMUT_ARCHIVE_DIR, "-listen", $env:CAMMUT_LISTEN, "-admin-listen", $env:CAMMUT_ADMIN_LISTEN, "-site-origin", $env:CAMMUT_SITE_ORIGIN)
if ($env:CAMMUT_LOGIN_FLAG) { $serveArgs += $env:CAMMUT_LOGIN_FLAG }
try {
  & (Join-Path $BinDir "cammut.exe") @serveArgs
} finally {
  if ($upProc -and -not $upProc.HasExited) { Stop-Process -Id $upProc.Id -Force -ErrorAction SilentlyContinue }
}
`, absDir, binDir)
	if err := os.WriteFile(filepath.Join(absDir, "start-cammut.ps1"), []byte(psScript), 0o600); err != nil {
		return err
	}

	cmdScript := "@echo off\r\npowershell -NoProfile -ExecutionPolicy Bypass -File \"%~dp0start-cammut.ps1\"\r\n"
	if err := os.WriteFile(filepath.Join(absDir, "start-cammut.cmd"), []byte(cmdScript), 0o700); err != nil {
		return err
	}

	mcpObj := map[string]any{
		"mcpServers": map[string]any{
			"cammut": map[string]any{
				"httpUrl": siteOrigin + "/mcp",
				"headers": map[string]string{
					"Authorization": "Bearer " + bearerPlaceholder,
				},
			},
		},
	}
	mcpJSON, err := json.MarshalIndent(mcpObj, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(absDir, "mcp-client-config.json"), append(mcpJSON, '\n'), 0o600); err != nil {
		return err
	}

	if mode == "domain" {
		tlsLine := ""
		if tlsEmail != "" {
			tlsLine = "\ttls " + tlsEmail + "\n"
		}
		caddyfile := fmt.Sprintf(`# Automatic HTTPS reverse proxy for Cammut (%s)
# Private admin listener intentionally stays SSH-tunnel-only on loopback.
%s {
%s	encode zstd gzip
	header {
		Strict-Transport-Security "max-age=31536000; includeSubDomains"
		?X-Content-Type-Options "nosniff"
		?Referrer-Policy "no-referrer"
		?Cross-Origin-Opener-Policy "same-origin"
		?Permissions-Policy "camera=(), microphone=(), geolocation=(), payment=(), usb=()"
		-Server
	}
	reverse_proxy %s
}
`, domain, domain, tlsLine, listen)
		if err := os.WriteFile(filepath.Join(absDir, "Caddyfile"), []byte(caddyfile), 0o600); err != nil {
			return err
		}

		sysDir := filepath.Join(absDir, "systemd")
		if err := os.MkdirAll(sysDir, 0o700); err != nil {
			return err
		}
		cammutUnit := fmt.Sprintf(`[Unit]
Description=Cammut MCP and LLM Security Gateway
After=network-online.target cammut-upstreams.service
Wants=network-online.target cammut-upstreams.service

[Service]
Type=simple
EnvironmentFile=%s/cammut.env
ExecStart=%s/cammut serve -db ${CAMMUT_DB} -vault-key ${CAMMUT_VAULT_KEY} -archive-dir ${CAMMUT_ARCHIVE_DIR} -listen ${CAMMUT_LISTEN} -admin-listen ${CAMMUT_ADMIN_LISTEN} -site-origin ${CAMMUT_SITE_ORIGIN} ${CAMMUT_LOGIN_FLAG}
Restart=always
RestartSec=2
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ReadWritePaths=%s

[Install]
WantedBy=multi-user.target
`, slashDir, slashBin, slashDir)
		if err := os.WriteFile(filepath.Join(sysDir, "cammut.service"), []byte(cammutUnit), 0o644); err != nil {
			return err
		}

		upUnit := fmt.Sprintf(`[Unit]
Description=Cammut Built-in ArXloit and Arc Crawler Loopback Upstreams
After=network-online.target

[Service]
Type=simple
EnvironmentFile=%s/cammut.env
ExecStart=%s/cammut-upstreams -download-root %s/downloads
Restart=always
RestartSec=2
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ReadWritePaths=%s

[Install]
WantedBy=multi-user.target
`, slashDir, slashBin, slashDir, slashDir)
		if err := os.WriteFile(filepath.Join(sysDir, "cammut-upstreams.service"), []byte(upUnit), 0o644); err != nil {
			return err
		}

		composeOverride := fmt.Sprintf(`services:
  cammut:
    env_file: %s/cammut.env
    environment:
      CAMMUT_SITE_ORIGIN: %s
    volumes:
      - %s:/data
      - %s/vault.key:/etc/cammut/vault.key:ro
`, slashDir, siteOrigin, slashDir, slashDir)
		if err := os.WriteFile(filepath.Join(absDir, "compose.override.yaml"), []byte(composeOverride), 0o600); err != nil {
			return err
		}
	}
	return nil
}
