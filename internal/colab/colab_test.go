package colab

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cammut/internal/store"
	"cammut/internal/upstream"
	"cammut/internal/vault"
)

func TestRuntimeProxyURLValidation(t *testing.T) {
	valid := []string{
		"https://m-s-abc123.us-west1.prod.colab.dev",
		"https://8080-m-s-use1d11-3lv4gklcge72e-d.us-east1.prod.r.colab.dev",
		"https://8080-gpu-a100-s-xyz.us-central1.colab.googleusercontent.com",
		"https://colab.research.google.com/tun/m/proxy",
	}
	for _, u := range valid {
		if _, err := validateRuntimeProxyURL(u, false); err != nil {
			t.Fatalf("expected %q to pass, got %v", u, err)
		}
	}

	invalid := []string{
		"",
		"http://m-s-abc123.prod.colab.dev",
		"https://127.0.0.1:8443",
		"https://169.254.169.254",
		"https://evil.example.com",
		"https://prod.colab.dev",
		"https://user:pass@m-s-abc.prod.colab.dev",
		"https://m-s-abc.prod.colab.dev:8443",
		"https://m-s-abc.prod.colab.dev?token=leak",
		"https://m-s-abc.prod.colab.dev#frag",
		"https://M-S-ABC.prod.colab.dev",
	}
	for _, u := range invalid {
		if _, err := validateRuntimeProxyURL(u, false); err == nil {
			t.Fatalf("expected %q to be rejected", u)
		}
	}
}

func TestMultiAccountFlowFailoverAndJupyterExecution(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "colab.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := vault.New(bytes.Repeat([]byte{9}, vault.KeySize), st)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	type fakeAssign struct {
		endpoint string
		accel    string
		variant  int
		shape    int
	}
	activeByAcct := map[string][]fakeAssign{
		"tok-acct1": {},
		"tok-acct2": {},
	}
	files := map[string]string{}

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = r.ParseForm()
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				code := r.Form.Get("code")
				switch code {
				case "code-one":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"access_token":  "tok-acct1",
						"refresh_token": "ref-secret-one",
						"expires_in":    3600,
						"scope":         oauthScopes,
					})
				case "code-two":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"access_token":  "tok-acct2",
						"refresh_token": "ref-secret-two",
						"expires_in":    3600,
						"scope":         oauthScopes,
					})
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			case "refresh_token":
				switch r.Form.Get("refresh_token") {
				case "ref-secret-one":
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-acct1", "expires_in": 3600})
				case "ref-secret-two":
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-acct2", "expires_in": 3600})
				default:
					w.WriteHeader(http.StatusUnauthorized)
				}
			}

		case r.URL.Path == "/userinfo":
			switch r.Header.Get("Authorization") {
			case "Bearer tok-acct1":
				_ = json.NewEncoder(w).Encode(map[string]any{"sub": "sub-1", "email": "pro1@example.com"})
			case "Bearer tok-acct2":
				_ = json.NewEncoder(w).Encode(map[string]any{"sub": "sub-2", "email": "pro2@example.com"})
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}

		case r.URL.Path == "/tun/m/ccu-info":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Lock()
			cnt := len(activeByAcct[tok])
			mu.Unlock()
			bal := 480.5
			if tok == "tok-acct2" {
				bal = 320.0
			}
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"paidComputeUnitsBalance": bal,
				"consumptionRateHourly":   11.7,
				"assignmentsCount":        cnt,
			})

		case r.URL.Path == "/tun/m/assignments":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Lock()
			list := append([]fakeAssign{}, activeByAcct[tok]...)
			mu.Unlock()
			var out []map[string]any
			for _, a := range list {
				out = append(out, map[string]any{
					"endpoint":     a.endpoint,
					"accelerator":  a.accel,
					"variant":      a.variant,
					"machineShape": a.shape,
					"runtimeProxyInfo": map[string]any{
						"token":                 "proxy-secret-tok",
						"tokenExpiresInSeconds": 3600,
						"url":                   srv.URL,
					},
				})
			}
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{"assignments": out})

		case r.URL.Path == "/tun/m/assign":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			accel := r.URL.Query().Get("accelerator")
			// Google Colab rejects shape=hm on G4 and H100 with HTTP 400.
			if (accel == "G4" || accel == "H100") && r.URL.Query().Get("shape") == "hm" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, ")]}'\n")
				_ = json.NewEncoder(w).Encode(map[string]any{"token": "xsrf-assign-1"})
				return
			}
			if r.Header.Get("X-Goog-Colab-Token") != "xsrf-assign-1" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			// Simulate acct1 hitting quota limit (HTTP 412) on H100 so auto-pool fails over to acct2!
			if tok == "tok-acct1" && accel == "H100" {
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = io.WriteString(w, "TooManyAssignments")
				return
			}
			ep := "m-s-" + strings.ToLower(accel) + "-99"
			if accel == "" {
				ep = "m-s-cpu-01"
			}
			vCode := 0
			switch r.URL.Query().Get("variant") {
			case "GPU":
				vCode = 1
			case "TPU":
				vCode = 2
			}
			shape := 0
			if r.URL.Query().Get("shape") == "hm" {
				shape = 1
			}
			mu.Lock()
			activeByAcct[tok] = append(activeByAcct[tok], fakeAssign{endpoint: ep, accel: accel, variant: vCode, shape: shape})
			mu.Unlock()
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"endpoint":     ep,
				"accelerator":  accel,
				"variant":      vCode,
				"machineShape": shape,
				"runtimeProxyInfo": map[string]any{
					"token":                 "proxy-secret-tok",
					"tokenExpiresInSeconds": 3600,
					"url":                   srv.URL,
				},
			})

		case strings.HasPrefix(r.URL.Path, "/tun/m/unassign/"):
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			ep := strings.TrimPrefix(r.URL.Path, "/tun/m/unassign/")
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, ")]}'\n")
				_ = json.NewEncoder(w).Encode(map[string]any{"token": "xsrf-unassign-1"})
				return
			}
			if r.Header.Get("X-Goog-Colab-Token") != "xsrf-unassign-1" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			mu.Lock()
			var kept []fakeAssign
			for _, a := range activeByAcct[tok] {
				if a.endpoint != ep {
					kept = append(kept, a)
				}
			}
			activeByAcct[tok] = kept
			mu.Unlock()
			_, _ = io.WriteString(w, ")]}'\n{}")

		case r.URL.Path == "/api/kernels":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "proxy-secret-tok" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode([]any{})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "kern-001"})

		case r.URL.Path == "/api/kernels/kern-001":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "kern-001"})

		case r.URL.Path == "/api/kernels/kern-001/channels":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "proxy-secret-tok" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			serveFakeJupyterWS(t, w, r)

		case strings.HasPrefix(r.URL.Path, "/api/contents/"):
			rel := strings.TrimPrefix(r.URL.Path, "/api/contents/")
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case http.MethodPut:
				var body struct {
					Content string `json:"content"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				rawBytes, _ := base64.StdEncoding.DecodeString(body.Content)
				files[rel] = string(rawBytes)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"name": filepath.Base(rel), "path": rel, "type": "file", "size": len(rawBytes)})
			case http.MethodGet:
				if rel == "content" {
					var list []map[string]any
					for k, val := range files {
						list = append(list, map[string]any{"name": filepath.Base(k), "path": k, "type": "file", "size": len(val)})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"name": "content", "path": "content", "type": "directory", "content": list})
					return
				}
				val, ok := files[rel]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"name": filepath.Base(rel), "path": rel, "type": "file", "format": "text", "content": val})
			case http.MethodDelete:
				delete(files, rel)
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc := New(Options{
		Store:                st,
		Vault:                v,
		TokenURL:             srv.URL + "/token",
		UserInfoURL:          srv.URL + "/userinfo",
		ColabBaseURL:         srv.URL,
		TLS:                  srv.Client().Transport.(*http.Transport).TLSClientConfig,
		AllowLoopbackRuntime: true,
	})

	ctx := context.Background()

	// 1. Enroll Account 1 and verify user-binding check (COLAB-01).
	s1, err := svc.StartAuth(101, "pro-alpha")
	if err != nil || !strings.Contains(s1.AuthURL, "sdk.cloud.google.com") {
		t.Fatalf("StartAuth: %+v %v", s1, err)
	}
	if _, err := svc.CompleteAuth(ctx, 999, s1.State, "code-one", ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected wrong user to fail with ErrUnauthorized, got %v", err)
	}
	// State is single-use: re-issue for user 101 and paste a full callback URL containing ?code=code-one
	s1, _ = svc.StartAuth(101, "pro-alpha")
	a1, err := svc.CompleteAuth(ctx, 101, s1.State, "https://sdk.cloud.google.com/applicationdefaultauthcode.html?code=code-one&scope=openid", "")
	if err != nil || a1.Email != "pro1@example.com" || a1.Label != "pro-alpha" {
		t.Fatalf("CompleteAuth acct1: %+v %v", a1, err)
	}

	// 2. Enroll Account 2.
	s2, _ := svc.StartAuth(101, "pro-beta")
	a2, err := svc.CompleteAuth(ctx, 101, s2.State, "code-two", "")
	if err != nil || a2.Email != "pro2@example.com" {
		t.Fatalf("CompleteAuth acct2: %+v %v", a2, err)
	}

	// 3. Verify Status aggregates CCU and never leaks refresh/access/proxy secrets.
	status, err := svc.Status(ctx)
	if err != nil || status.Pool.TotalAccounts != 2 || status.Pool.OnlineAccounts != 2 {
		t.Fatalf("Status: %+v %v", status, err)
	}
	rawStatus, _ := json.Marshal(status)
	for _, secret := range []string{"ref-secret-one", "ref-secret-two", "tok-acct1", "tok-acct2", "proxy-secret-tok"} {
		if strings.Contains(string(rawStatus), secret) {
			t.Fatalf("status leaked secret %q", secret)
		}
	}

	// 4. Auto-allocate H100 High-RAM: acct1 has higher CCU (480.5) so it is tried first, returns 412, and automatically fails over to acct2!
	sess, err := svc.Assign(ctx, AssignRequest{
		Session: "train-h100",
		Account: "auto",
		GPU:     "H100",
		HighMem: true,
	})
	if err != nil {
		t.Fatalf("Assign H100 with failover: %v", err)
	}
	if sess.AccountID != a2.ID || sess.Hardware != "H100" {
		t.Fatalf("expected failover onto %s with H100, got %+v", a2.ID, sess)
	}

	// 5. Execute Python code (exercises both text JSON frame and binary nbufs frame decoding).
	execRes, err := svc.ExecCode(ctx, "train-h100", "print('hello-h100')", nil, 15*time.Second)
	if err != nil || !execRes.OK || !strings.Contains(execRes.Stdout, "hello-h100") || execRes.DisplayText != "42" {
		t.Fatalf("ExecCode: %+v %v", execRes, err)
	}

	// 6. Execute Shell command via ExecShell.
	shRes, err := svc.ExecShell(ctx, "train-h100", "echo gpu-ready", "/content", nil, 15*time.Second)
	if err != nil || !shRes.OK || shRes.ExitCode != 0 || strings.TrimSpace(shRes.Stdout) != "gpu-ready" {
		t.Fatalf("ExecShell: %+v %v", shRes, err)
	}

	// 7. File write / ls / read / rm on /content.
	if _, err := svc.WriteFile(ctx, "train-h100", "metrics.json", `{"loss":0.12}`, false); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	entries, err := svc.ListFiles(ctx, "train-h100", "/content")
	if err != nil || len(entries) != 1 || entries[0].Name != "metrics.json" {
		t.Fatalf("ListFiles: %+v %v", entries, err)
	}
	gotContent, err := svc.ReadFile(ctx, "train-h100", "/content/metrics.json", false)
	if err != nil || gotContent != `{"loss":0.12}` {
		t.Fatalf("ReadFile: %q %v", gotContent, err)
	}
	if err := svc.RemoveFile(ctx, "train-h100", "metrics.json"); err != nil {
		t.Fatalf("RemoveFile: %v", err)
	}

	// 8. Verify in-process MCP server via upstream.Manager.SetLocalWithTimeout("colab", ...).
	mgr := upstream.NewManager(func(string) string { return "" })
	mgr.SetLocalWithTimeout("colab", 5*time.Minute, Connector(NewMCPServer(svc)))
	mcpEntries, errs := mgr.Entries(ctx, nil)
	if len(errs) != 0 || len(mcpEntries) != 11 {
		t.Fatalf("MCP entries: count=%d errs=%v", len(mcpEntries), errs)
	}
	callRes, err := mgr.Call(ctx, "colab", "colab_run", json.RawMessage(`{"code":"print('oneshot-g4')","gpu":"G4"}`))
	if err != nil || callRes.IsError {
		t.Fatalf("MCP colab_run: %+v %v", callRes, err)
	}

	// 9. Stop train-h100 and verify sessions list is empty (oneshot-g4 auto-stopped too!).
	stopped, err := svc.StopSession(ctx, "train-h100", "", false)
	if err != nil || len(stopped) != 1 {
		t.Fatalf("StopSession: %v %v", stopped, err)
	}
	after, _ := svc.Status(ctx)
	if after.Pool.ActiveSessions != 0 {
		t.Fatalf("expected 0 active sessions after cleanup, got %d", after.Pool.ActiveSessions)
	}
}

func serveFakeJupyterWS(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Fatal("ResponseWriter does not support hijacking")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	key := r.Header.Get("Sec-WebSocket-Key")
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()

	payload, err := readServerWSFrame(rw.Reader)
	if err != nil {
		return
	}
	var req jupyterMsg
	if err := json.Unmarshal(payload, &req); err != nil {
		return
	}
	var content struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(req.Content, &content)

	outText := "hello-h100\n"
	if strings.Contains(content.Code, "__CAMMUT_EXIT_") {
		idx := strings.Index(content.Code, `"__CAMMUT_EXIT_`)
		marker := ""
		if idx >= 0 {
			rest := content.Code[idx+1:]
			if end := strings.IndexByte(rest, '"'); end >= 0 {
				marker = rest[:end]
			}
		}
		outText = "gpu-ready\n" + marker + "0\n"
	} else if strings.Contains(content.Code, "oneshot-g4") {
		outText = "oneshot-g4\n"
	}

	// Frame 1: text JSON stream stdout
	writeServerWSFrame(conn, 0x1, mustJSON(map[string]any{
		"channel":       "iopub",
		"header":        map[string]any{"msg_id": "m1", "msg_type": "stream"},
		"parent_header": map[string]any{"msg_id": req.Header.MsgID},
		"content":       map[string]any{"name": "stdout", "text": outText},
	}))

	// Frame 2: binary Default-protocol execute_result (tests binary nbufs parser!)
	envBytes := mustJSON(map[string]any{
		"channel":       "iopub",
		"header":        map[string]any{"msg_id": "m2", "msg_type": "execute_result"},
		"parent_header": map[string]any{"msg_id": req.Header.MsgID},
		"content":       map[string]any{"data": map[string]any{"text/plain": "42"}},
	})
	binBuf := make([]byte, 8+len(envBytes))
	binary.BigEndian.PutUint32(binBuf[0:4], 1)
	binary.BigEndian.PutUint32(binBuf[4:8], 8)
	copy(binBuf[8:], envBytes)
	writeServerWSFrame(conn, 0x2, binBuf)

	// Frame 3: status idle
	writeServerWSFrame(conn, 0x1, mustJSON(map[string]any{
		"channel":       "iopub",
		"header":        map[string]any{"msg_id": "m3", "msg_type": "status"},
		"parent_header": map[string]any{"msg_id": req.Header.MsgID},
		"content":       map[string]any{"execution_state": "idle"},
	}))

	// Frame 4: shell execute_reply
	writeServerWSFrame(conn, 0x1, mustJSON(map[string]any{
		"channel":       "shell",
		"header":        map[string]any{"msg_id": "m4", "msg_type": "execute_reply"},
		"parent_header": map[string]any{"msg_id": req.Header.MsgID},
		"content":       map[string]any{"status": "ok"},
	}))
}

func readServerWSFrame(r *bufio.Reader) ([]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	masked := (h[1] & 0x80) != 0
	length := int(h[1] & 0x7f)
	if length == 126 {
		var ext [2]byte
		_, _ = io.ReadFull(r, ext[:])
		length = int(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		_, _ = io.ReadFull(r, ext[:])
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if masked {
		_, _ = io.ReadFull(r, mask[:])
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	if masked {
		for i := range data {
			data[i] ^= mask[i&3]
		}
	}
	return data, nil
}

func writeServerWSFrame(w io.Writer, opcode byte, payload []byte) {
	var hdr [10]byte
	hdr[0] = 0x80 | opcode
	n := len(payload)
	pos := 2
	if n < 126 {
		hdr[1] = byte(n)
	} else {
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		pos = 4
	}
	_, _ = w.Write(hdr[:pos])
	_, _ = w.Write(payload)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestExtractColabZoneAndRegionSOCKS5Prober(t *testing.T) {
	if z := extractColabZone("gpu-g4-s-euw4a0-1ava3i2px35k5", ""); z != "europe-west4-a" {
		t.Fatalf("expected europe-west4-a, got %q", z)
	}
	if z := extractColabZone("gpu-a100-hm-euw4a0-mho0qell32tb", ""); z != "europe-west4-a" {
		t.Fatalf("expected europe-west4-a for High-RAM A100 -hm- slug, got %q", z)
	}
	if z := extractColabZone("gpu-a100-s-usc1c0-i6zcokasi57i", ""); z != "us-central1-c" {
		t.Fatalf("expected us-central1-c for Standard A100 -s- slug, got %q", z)
	}
	if z := extractColabZone("gpu-l4-s-ass1a1-1o8c51d722gfc", ""); z != "asia-southeast1-a" {
		t.Fatalf("expected asia-southeast1-a, got %q", z)
	}
	if z := extractColabZone("m-s-xyz", "https://8080-m-s-xyz.us-east1.prod.r.colab.dev"); z != "us-east1" {
		t.Fatalf("expected us-east1, got %q", z)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "regions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := vault.New(bytes.Repeat([]byte{7}, vault.KeySize), st)
	if err != nil {
		t.Fatal(err)
	}

	// Start a local SOCKS5 proxy that marks connections coming through it via its source TCP addr.
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()

	var viaProxyMu sync.Mutex
	proxiedClientAddrs := map[string]bool{}

	go func() {
		for {
			c, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(client net.Conn) {
				defer client.Close()
				var greet [4]byte
				if _, err := io.ReadFull(client, greet[:2]); err != nil {
					return
				}
				nMethods := int(greet[1])
				methods := make([]byte, nMethods)
				if _, err := io.ReadFull(client, methods); err != nil {
					return
				}
				// Require username/password (0x02).
				_, _ = client.Write([]byte{0x05, 0x02})
				var ver [2]byte
				if _, err := io.ReadFull(client, ver[:]); err != nil {
					return
				}
				ulen := int(ver[1])
				ubuf := make([]byte, ulen+1)
				if _, err := io.ReadFull(client, ubuf); err != nil {
					return
				}
				uname := string(ubuf[:ulen])
				plen := int(ubuf[ulen])
				pbuf := make([]byte, plen)
				if _, err := io.ReadFull(client, pbuf); err != nil {
					return
				}
				if uname != "euuser" || string(pbuf) != "eusecret" {
					_, _ = client.Write([]byte{0x01, 0x01})
					return
				}
				_, _ = client.Write([]byte{0x01, 0x00})

				var hdr [4]byte
				if _, err := io.ReadFull(client, hdr[:]); err != nil {
					return
				}
				var host string
				switch hdr[3] {
				case 0x01:
					var ipb [4]byte
					_, _ = io.ReadFull(client, ipb[:])
					host = net.IP(ipb[:]).String()
				case 0x03:
					var dl [1]byte
					_, _ = io.ReadFull(client, dl[:])
					hb := make([]byte, int(dl[0]))
					_, _ = io.ReadFull(client, hb)
					host = string(hb)
				}
				var pb [2]byte
				_, _ = io.ReadFull(client, pb[:])
				port := binary.BigEndian.Uint16(pb[:])

				up, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
				if err != nil {
					_, _ = client.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				viaProxyMu.Lock()
				proxiedClientAddrs[up.LocalAddr().String()] = true
				viaProxyMu.Unlock()

				_, _ = client.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
				go func() { _, _ = io.Copy(up, client) }()
				_, _ = io.Copy(client, up)
			}(c)
		}
	}()

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok-eu",
				"refresh_token": "ref-eu",
				"expires_in":    3600,
				"scope":         oauthScopes,
			})
		case r.URL.Path == "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"sub": "sub-eu", "email": "eu@example.com"})
		case r.URL.Path == "/tun/m/ccu-info":
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"paidComputeUnitsBalance": 2499.8,
				"consumptionRateHourly":   0.0,
				"assignmentsCount":        0,
				"eligibleGpus":            []string{"T4", "L4", "G4", "A100", "H100"},
			})
		case r.URL.Path == "/tun/m/assignments":
			_, _ = io.WriteString(w, ")]}'\n{\"assignments\":[]}")
		case r.URL.Path == "/tun/m/assign":
			viaProxyMu.Lock()
			isEU := proxiedClientAddrs[r.RemoteAddr]
			viaProxyMu.Unlock()
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, ")]}'\n{\"token\":\"xsrf-1\"}")
				return
			}
			// Direct US route hits 503 on G4; EU regional proxy route succeeds with euw4a0!
			if !isEU {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, ")]}'\n")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"endpoint":     "gpu-g4-s-euw4a0-blackwell96",
				"accelerator":  "G4",
				"variant":      1,
				"machineShape": 0,
				"runtimeProxyInfo": map[string]any{
					"token":                 "proxy-tok",
					"tokenExpiresInSeconds": 3600,
					"url":                   srv.URL,
				},
			})
		}
	}))
	defer srv.Close()

	svc := New(Options{
		Store:                st,
		Vault:                v,
		TokenURL:             srv.URL + "/token",
		UserInfoURL:          srv.URL + "/userinfo",
		ColabBaseURL:         srv.URL,
		TLS:                  srv.Client().Transport.(*http.Transport).TLSClientConfig,
		AllowLoopbackRuntime: true,
	})
	ctx := context.Background()
	authStart, _ := svc.StartAuth(1, "Compute-1")
	_, err = svc.CompleteAuth(ctx, 1, authStart.State, "code-eu", "")
	if err != nil {
		t.Fatalf("CompleteAuth: %v", err)
	}

	rv, err := svc.UpsertRegion("eu-west", "Europe West", "socks5://euuser:eusecret@"+proxyLn.Addr().String())
	if err != nil {
		t.Fatalf("UpsertRegion: %v", err)
	}
	if !rv.HasAuth || strings.Contains(rv.Host, "eusecret") {
		t.Fatalf("unexpected RegionView: %+v", rv)
	}
	regionsRaw, _ := json.Marshal(mustRegions(t, svc))
	if strings.Contains(string(regionsRaw), "eusecret") {
		t.Fatalf("ListRegions leaked proxy password: %s", string(regionsRaw))
	}

	probeRes, err := svc.ProbeGPUs(ctx, ProbeRequest{
		GPUs:      []string{"G4"},
		KeepFirst: true,
		Session:   "g4-hunt",
	})
	if err != nil {
		t.Fatalf("ProbeGPUs: %v", err)
	}
	if probeRes.Claimed == nil || probeRes.Claimed.Zone != "europe-west4-a" || probeRes.Claimed.Accelerator != "G4" {
		t.Fatalf("expected G4 claimed in europe-west4-a after region swap, got %+v", probeRes)
	}
	if len(probeRes.Attempts) != 2 || probeRes.Attempts[0].OK || !probeRes.Attempts[1].OK || probeRes.Attempts[1].Region != "eu-west" {
		t.Fatalf("expected direct=fail then eu-west=ok, got %+v", probeRes.Attempts)
	}

	// Once working APAC routes (eu-east, ap-tok) are configured, auto routing pins strictly to them in priority order.
	if _, err := svc.UpsertRegion("ap-tok", "APAC Tokyo", "socks5://127.0.0.1:3131"); err != nil {
		t.Fatalf("UpsertRegion ap-tok: %v", err)
	}
	if _, err := svc.UpsertRegion("eu-east", "APAC Singapore", "socks5://127.0.0.1:3130"); err != nil {
		t.Fatalf("UpsertRegion eu-east: %v", err)
	}
	routes, err := svc.resolveRegionRoutes("auto")
	if err != nil || len(routes) != 2 || routes[0].id != "eu-east" || routes[1].id != "ap-tok" {
		t.Fatalf("expected auto routes pinned to [eu-east, ap-tok], got %+v err=%v", routes, err)
	}
}

func mustRegions(t *testing.T, svc *Service) []RegionView {
	t.Helper()
	r, err := svc.ListRegions()
	if err != nil {
		t.Fatal(err)
	}
	return r
}
