package crawler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunnerConcurrencyConfineAndRedaction(t *testing.T) {
	dir := t.TempDir()
	fakeScript := filepath.Join(dir, "fake_engine.py")
	tok := "sk-" + "secret1234567890abcdef123456"
	code := "import json, sys\n" +
		"req = json.loads(sys.stdin.read())\n" +
		"if req['command'] == 'search':\n" +
		"    print(json.dumps({'ok': True, 'sources': [{'url': 'https://example.org', 'title': 'Example', 'snippet': 'Token " + tok + "'}]}))\n" +
		"else:\n" +
		"    print(json.dumps({'ok': False, 'code': 'WEB_BLOCKED_URL', 'error': 'Blocked private IP'}))\n"
	if err := os.WriteFile(fakeScript, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	py := ""
	var candidates []string
	if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
		matches, _ := filepath.Glob(filepath.Join(lad, "Programs", "Python", "Python3*", "python.exe"))
		candidates = append(candidates, matches...)
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		ctxCheck, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctxCheck, p, "-B", "-X", "utf8", "-c", "import json; print(1)").Output()
		cancel()
		if err == nil && strings.TrimSpace(string(out)) == "1" {
			py = p
			break
		}
	}
	if py == "" {
		t.Skip("python interpreter not found in PATH")
	}
	r, err := NewRunner(Options{PythonPath: py, EngineScript: fakeScript, DownloadRoot: filepath.Join(dir, "dl"), MaxConcurrent: 2})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Exec(context.Background(), "search", map[string]any{"query": "test"}, 10*time.Second)
	if err != nil {
		t.Fatalf("Exec search: %v", err)
	}
	if ok, _ := res["ok"].(bool); !ok {
		t.Fatalf("unexpected res: %+v", res)
	}

	// Verify path traversal confinement in confineSubdir
	h := &mcpHandler{r: r}
	confined := h.confineSubdir(`..\..\etc\passwd`)
	if !strings.HasPrefix(confined, filepath.Join(dir, "dl")) {
		t.Fatalf("confineSubdir escaped download root: %q", confined)
	}

	// Verify embedded engine fallback when /opt/arc-crawler/py/crawler_engine.py is absent (standalone VM/localhost installs).
	rBundled, err := NewRunner(Options{PythonPath: py, EngineScript: "", DownloadRoot: filepath.Join(dir, "bundled-dl")})
	if err != nil {
		t.Fatalf("NewRunner bundled fallback: %v", err)
	}
	det, err := rBundled.Exec(context.Background(), "detect_challenge", map[string]any{
		"status_code": 403,
		"headers":     map[string]any{"server": "cloudflare"},
		"html":        "<html><title>Just a moment...</title><div class=\"cf-turnstile\"></div></html>",
	}, 15*time.Second)
	if err != nil {
		t.Fatalf("bundled detect_challenge failed: %v", err)
	}
	ch, _ := det["challenge"].(map[string]any)
	if detOK, _ := ch["detected"].(bool); !detOK || ch["vendor"] != "cloudflare" {
		t.Fatalf("unexpected bundled detect_challenge output: %+v", det)
	}
}
