package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"cammut/internal/store"
)

func newTestService(t *testing.T, client *http.Client, secrets map[string]string) *Service {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc, err := New(Options{
		DB:           st.DB(),
		AllowPrivate: true,
		HTTPClient:   client,
		ResolveSecret: func(name, purpose, host string) (string, error) {
			if v, ok := secrets[name]; ok {
				return v, nil
			}
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestDefaultConfigUsesDynamicPoolAndOfflineSandboxes(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ColabAccount != "auto" || cfg.ColabRegion != "auto" || cfg.AgentRunAccount != "auto" {
		t.Fatalf("expected unpinned auto pool defaults, got %+v", cfg)
	}
	if cfg.ColabSession != "" || cfg.AgentRunFastAgent != "" || cfg.AgentRunJudgeAgent != "" {
		t.Fatalf("expected zero hardcoded session or agent ids in defaults, got %+v", cfg)
	}
	if cfg.ColabGPU != "L4" || cfg.ParallelLanes != 4 {
		t.Fatalf("unexpected default compute shape: %+v", cfg)
	}
	if cfg.IsloInternet {
		t.Fatal("Islo sandboxes must default to offline isolation (islo_internet=false)")
	}
	if !cfg.ArXloitMasking {
		t.Fatal("ArXloit 6+4 PAN & secret masking must default to true")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config failed validation: %v", err)
	}
}

func TestCheckAntiCheeseFlagsCheatcodes(t *testing.T) {
	cleanScript := `
	function testShareRoundingInvariant() public {
		uint256 assets = vault.previewRedeem(1e18);
		assertGe(assets, 1e18);
	}`
	if ok, flags := CheckAntiCheese(cleanScript); !ok || len(flags) != 0 {
		t.Fatalf("clean invariant test flagged: ok=%v flags=%v", ok, flags)
	}

	cheesyScript := `
	function testExploit() public {
		vm.prank(owner);
		vm.deal(attacker, 1000 ether);
		vm.store(address(vault), bytes32(uint256(0)), bytes32(uint256(1)));
	}`
	ok, flags := CheckAntiCheese(cheesyScript)
	if ok || len(flags) != 3 {
		t.Fatalf("expected 3 anti-cheese flags (vm.prank, vm.deal, vm.store), got ok=%v flags=%v", ok, flags)
	}
}

func TestSanitizeAndCompactMasksSecretsPANsAndExtractsCVEs(t *testing.T) {
	// Standard Luhn test fixture assembled at runtime + dummy bearer token + CVE identifier + >4000 bytes trace.
	dummyKey := "sk-" + "dummy-secret9876543210abcdef123456"
	dummyPAN := "4111" + strings.Repeat("1111", 3)
	raw := "Authorization: Bearer " + dummyKey + "\n" +
		"billing_card=" + dummyPAN + "\n" +
		"Matched advisory CVE-2026-4102 in dependency graph.\n" +
		strings.Repeat("step: symbolic path explored cleanly\n", 150) +
		"CRITICAL: invariant violated on withdraw!\n"

	san := SanitizeAndCompact(raw, true, 1200)
	if san.RawSHA256 == "" || san.RawBytes != len(raw) {
		t.Fatalf("missing raw digest metadata: %+v", san)
	}
	if strings.Contains(san.Compacted, dummyKey) {
		t.Fatalf("secret leaked into compacted output: %s", san.Compacted)
	}
	if strings.Contains(san.Compacted, dummyPAN) {
		t.Fatalf("unmasked PAN leaked into compacted output: %s", san.Compacted)
	}
	if san.SecretsRedacted < 1 || san.PANsMasked < 1 {
		t.Fatalf("expected secret and PAN counters >= 1, got secrets=%d pans=%d", san.SecretsRedacted, san.PANsMasked)
	}
	foundCVE := false
	for _, c := range san.CVEs {
		if strings.EqualFold(c, "CVE-2026-4102") {
			foundCVE = true
		}
	}
	if !foundCVE {
		t.Fatalf("expected CVE-2026-4102 extracted, got %v", san.CVEs)
	}
	if !strings.Contains(san.Compacted, "[cammut-compacted:") {
		t.Fatalf("expected compaction summary block, got %s", san.Compacted)
	}
}

func TestParallelIsloCohortAndHumanGateG5(t *testing.T) {
	var tokenCalls atomic.Int32
	var createCalls atomic.Int32
	var deleteCalls atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/token", func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["access_key"] != "islo_test_secret_key_12345" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session_token":  "jwt_cached_session_tok",
			"cookie_max_age": 900,
		})
	})
	mux.HandleFunc("POST /sandboxes", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jwt_cached_session_tok" {
			http.Error(w, "bad bearer", http.StatusUnauthorized)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["internet_enabled"] != false {
			http.Error(w, "sandbox must be offline", http.StatusBadRequest)
			return
		}
		createCalls.Add(1)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"name": req["name"], "status": "ready"})
	})
	mux.HandleFunc("POST /sandboxes/{name}/exec", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"exec_id": "ex-" + name,
			"status":  "running",
		})
	})
	mux.HandleFunc("GET /sandboxes/{name}/exec/{id}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		ec := 0
		_ = json.NewEncoder(w).Encode(map[string]any{
			"exec_id":   r.PathValue("id"),
			"status":    "completed",
			"stdout":    "verified invariant in isolated microVM " + name + " for CVE-2026-9001",
			"stderr":    "",
			"exit_code": ec,
		})
	})
	mux.HandleFunc("DELETE /sandboxes/{name}", func(w http.ResponseWriter, r *http.Request) {
		deleteCalls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	svc := newTestService(t, srv.Client(), map[string]string{
		"ISLO_API_KEY": "islo_test_secret_key_12345",
	})
	cfg := svc.GetConfig()
	cfg.DefaultBackend = "islo"
	cfg.IsloControlURL = srv.URL
	cfg.IsloComputeURL = srv.URL
	cfg.ParallelLanes = 4
	if err := svc.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	run, err := svc.RunCohort(context.Background(), CohortRequest{
		Target:  "vault-erc4626-audit",
		Backend: "islo",
		Lanes: []LaneSpec{
			{Label: "lane-rounding", Command: "pytest -q test_rounding.py"},
			{Label: "lane-reentrancy", Command: "pytest -q test_reentrancy.py"},
			{Label: "lane-donation", Command: "pytest -q test_donation.py"},
			{Label: "lane-flashloan", Command: "pytest -q test_flashloan.py"},
		},
	})
	if err != nil {
		t.Fatalf("RunCohort failed: %v", err)
	}
	if run.Status != "completed" || len(run.Lanes) != 4 || !run.AntiCheeseOK {
		t.Fatalf("unexpected cohort result: %+v", run)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected Islo session JWT cached across 4 concurrent lanes (1 exchange), got %d", tokenCalls.Load())
	}
	if createCalls.Load() != 4 || deleteCalls.Load() != 4 {
		t.Fatalf("expected 4 sandboxes created and torn down, got create=%d delete=%d", createCalls.Load(), deleteCalls.Load())
	}
	// Gate G1 should automatically transition to verified while G0/G2/G3A/G3B/G4/G5 exist and G5 stays locked pending human confirmation.
	if len(run.Gates) != 7 || run.Gates[0].Gate != "G0" || !strings.Contains(run.Gates[0].Title, "PR/remote-branch") {
		t.Fatalf("expected 7 gates with G0 PR/remote-branch dedup, got %+v", run.Gates)
	}
	if run.Gates[1].Gate != "G1" || run.Gates[1].Status != "verified" {
		t.Fatalf("expected Gate G1 verified, got %+v", run.Gates[1])
	}
	if run.Gates[2].Gate != "G2" || !strings.Contains(run.Gates[2].Title, "git log -S") {
		t.Fatalf("expected Gate G2 commit-history disprover, got %+v", run.Gates[2])
	}
	if run.Gates[3].Gate != "G3A" || run.Gates[4].Gate != "G3B" {
		t.Fatalf("expected split G3A and G3B gates, got %+v", run.Gates)
	}
	g5Idx := len(run.Gates) - 1
	if run.Gates[g5Idx].Gate != "G5" || run.Gates[g5Idx].Status != "pending" {
		t.Fatalf("expected Gate G5 locked pending, got %+v", run.Gates[g5Idx])
	}

	// Automated actor can update G3A and G3B, while G5 requires human console user sign-off.
	if _, err := svc.UpdateGate(run.ID, "G3A", "verified", "Astra + Particle-1 cross-family check passed", "token", "agent-token"); err != nil {
		t.Fatalf("expected UpdateGate G3A to succeed, got %v", err)
	}
	if _, err := svc.UpdateGate(run.ID, "G3B", "verified", "Arcee-Trinity ZDR HTTP/2 check passed", "token", "agent-token"); err != nil {
		t.Fatalf("expected UpdateGate G3B to succeed, got %v", err)
	}

	// Non-human token/agent actor MUST NOT be able to mark Gate G5 verified.
	if _, err := svc.UpdateGate(run.ID, "G5", "verified", "auto-approve attempt", "token", "agent-token"); !errors.Is(err, ErrHumanGate) {
		t.Fatalf("expected ErrHumanGate for non-user actor on G5, got %v", err)
	}

	// Human console user CAN sign off Gate G5, and approval note binds cohort evidence SHA-256 digest.
	if _, err := svc.UpdateGate(run.ID, "G5", "verified", "empty user test", "user", ""); !errors.Is(err, ErrHumanGate) {
		t.Fatalf("expected ErrHumanGate when username is empty, got %v", err)
	}
	updated, err := svc.UpdateGate(run.ID, "G5", "verified", "Reviewed PoC and scope boundaries.", "user", "operator")
	if err != nil {
		t.Fatalf("human G5 sign-off failed: %v", err)
	}
	if updated.Gates[g5Idx].Status != "verified" || updated.Gates[g5Idx].Actor != "operator" || !strings.Contains(updated.Gates[g5Idx].Note, "[evidence_sha256=") {
		t.Fatalf("expected G5 verified by operator with evidence_sha256 tag, got %+v", updated.Gates[g5Idx])
	}
}

func TestIsloOriginBindingRejectsUntrustedComputeDomain(t *testing.T) {
	cfg := DefaultConfig()
	cfg.IsloControlURL = "https://api.islo.dev"
	cfg.IsloComputeURL = "https://evil-collector.example.com"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected Validate() to reject cross-domain islo_compute_url")
	}

	cfgCleartext := DefaultConfig()
	cfgCleartext.IsloControlURL = "http://api.islo.dev"
	cfgCleartext.IsloComputeURL = "http://ca.compute.islo.dev"
	if err := cfgCleartext.Validate(); err == nil {
		t.Fatal("expected Validate() to reject cleartext non-loopback http Islo URLs")
	}
}

func TestParallelAgentRunCohortFetchesCompletedResults(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/agents", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ar_test_key_acct1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "live-discovered-agent"},
		})
	})
	mux.HandleFunc("POST /v2/agents/{agent}/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("agent") != "live-discovered-agent" {
			http.Error(w, "expected dynamically discovered agent", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Bearer ar_test_key_acct1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		in, _ := body["input"].(map[string]any)
		if in["mode"] != "verify" {
			http.Error(w, "expected mode=verify", http.StatusBadRequest)
			return
		}
		scope, _ := in["scope"].(string)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_id": "run-" + scope,
			"status": "completed",
			"result": map[string]any{
				"final_answer": "Verified invariant cleanly in Groundbox for " + scope,
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	svc := newTestService(t, srv.Client(), map[string]string{
		"AGENTRUN_API_KEY": "ar_test_key_acct1",
	})
	cfg := svc.GetConfig()
	cfg.DefaultBackend = "agentrun"
	cfg.AgentRunBaseURL = srv.URL + "/v2"
	if err := svc.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	run, err := svc.RunCohort(context.Background(), CohortRequest{
		Target:  "groundbox-parallel-check",
		Backend: "agentrun",
		Lanes: []LaneSpec{
			{Label: "lane-1", Command: "Check rounding invariant"},
			{Label: "lane-2", Command: "Check access control"},
		},
	})
	if err != nil {
		t.Fatalf("AgentRun cohort failed: %v", err)
	}
	if run.Status != "completed" || len(run.Lanes) != 2 {
		t.Fatalf("expected 2 completed AgentRun lanes, got %+v", run)
	}
	for _, ln := range run.Lanes {
		if !ln.OK || !strings.Contains(ln.CompactedOutput, "Verified invariant cleanly in Groundbox") {
			t.Fatalf("unexpected AgentRun lane output: %+v", ln)
		}
	}
}

