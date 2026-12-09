package llm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClassifyStageAndHeaderOverride(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		hint      string
		wantStage string
	}{
		{
			name:      "explicit header override",
			body:      `{"messages":[{"role":"user","content":"hello world"}]}`,
			hint:      "stage3-judge",
			wantStage: "cyber-judge",
		},
		{
			name:      "stage 0 compact cli synthesis",
			body:      `{"messages":[{"role":"user","content":"Give the exact cli flag for cast storage on slot 0."}]}`,
			wantStage: "cyber-cli",
		},
		{
			name:      "stage 1 static checklist triage",
			body:      `{"messages":[{"role":"user","content":"Run semgrep sink scan and call-graph triage on handler.go."}]}`,
			wantStage: "cyber-triage",
		},
		{
			name:      "stage 2 solidity foundry invariant audit",
			body:      `{"messages":[{"role":"user","content":"pragma solidity ^0.8.24; Check ERC-4626 share inflation invariant in Foundry."}]}`,
			wantStage: "cyber-audit",
		},
		{
			name:      "stage 3 cross-family disprover judge",
			body:      `{"messages":[{"role":"user","content":"Run Gate G2 false-positive audit and disprove intended privilege design under cybersec.report/1."}]}`,
			wantStage: "cyber-judge",
		},
		{
			name:      "default general assistant",
			body:      `{"messages":[{"role":"user","content":"Summarize our team meeting notes from Tuesday."}]}`,
			wantStage: "assistant",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := ClassifyStage([]byte(tc.body), tc.hint)
			if dec.Stage != tc.wantStage {
				t.Fatalf("got stage %q, want %q (reason=%s)", dec.Stage, tc.wantStage, dec.Reason)
			}
			if len(dec.FallbackRoles) == 0 {
				t.Fatalf("expected non-empty fallback cascade for %s", dec.Stage)
			}
		})
	}
}

func TestResolveAutoCascadesToEnabledChain(t *testing.T) {
	r := newReg(t)

	body := []byte(`{"messages":[{"role":"user","content":"Audit this ERC-4626 Foundry invariant for reentrancy."}]}`)

	// Seeded cyber-audit resolves directly out of the box.
	resSeed, decSeed, err := r.ResolveAuto("auto", body, "")
	if err != nil {
		t.Fatalf("ResolveAuto seeded failed: %v", err)
	}
	if decSeed.Stage != "cyber-audit" || decSeed.ResolvedRole != "cyber-audit" || len(resSeed.Chain) == 0 {
		t.Fatalf("expected seeded cyber-audit resolution, got stage=%s role=%s chain=%d", decSeed.Stage, decSeed.ResolvedRole, len(resSeed.Chain))
	}

	// When cyber-audit's chain is cleared, ResolveAuto cascades deterministically to assistant.
	role, err := r.Role("cyber-audit")
	must(t, err)
	role.Chain = nil
	must(t, r.PutRole(role))

	resFallback, decFallback, err := r.ResolveAuto("auto", body, "")
	if err != nil {
		t.Fatalf("ResolveAuto fallback failed: %v", err)
	}
	if decFallback.Stage != "cyber-audit" || decFallback.ResolvedRole != "assistant" || len(resFallback.Chain) == 0 {
		t.Fatalf("expected cascade to assistant chain, got stage=%s role=%s chain=%d", decFallback.Stage, decFallback.ResolvedRole, len(resFallback.Chain))
	}

	// Once a dedicated audit model is promoted onto cyber-audit, ResolveAuto selects it directly.
	must(t, r.PutModel(Model{
		ProviderID: "gc",
		ModelID:    "qwen3.8-27b-audit",
		Label:      "Qwen 3.8 27B Audit",
		Enabled:    true,
		Available:  true,
	}))
	role.Chain = []Ref{{Provider: "gc", Model: "qwen3.8-27b-audit"}}
	must(t, r.PutRole(role))

	res2, dec2, err := r.ResolveAuto("role:auto", body, "")
	if err != nil {
		t.Fatalf("ResolveAuto direct stage failed: %v", err)
	}
	if dec2.ResolvedRole != "cyber-audit" || res2.Chain[0].Model.ModelID != "qwen3.8-27b-audit" {
		t.Fatalf("expected cyber-audit primary model, got role=%s model=%s", dec2.ResolvedRole, res2.Chain[0].Model.ModelID)
	}
}

func TestProfileExtendedSettingsAndToolCompaction(t *testing.T) {
	temp := 0.15
	topP := 0.9
	p := Profile{
		ReasoningEffort:      "high",
		ReasoningEffortFloor: "low",
		Temperature:          &temp,
		TopP:                 &topP,
		CompactToolOutput:    true,
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("valid profile rejected: %v", err)
	}
	pCopy := p
	tempCopy := 0.15
	pCopy.Temperature = &tempCopy
	if !p.Equal(pCopy) {
		t.Fatal("Profile.Equal should compare float pointers by value")
	}

	badTemp := 2.5
	badProf := Profile{Temperature: &badTemp}
	if badProf.Validate() == nil {
		t.Fatal("expected out-of-range temperature > 2.0 to fail validation")
	}

	// Build a chat payload with a >4000-byte verbose tool trace containing an error line.
	longTrace := strings.Repeat("info: scanning storage slot...\n", 180) +
		"ERROR: counterexample found on withdraw(uint256) CWE-841 revert!\n" +
		strings.Repeat("trace: step ok\n", 120)
	reqObj := map[string]any{
		"model": "auto",
		"messages": []map[string]any{
			{"role": "user", "content": "Run forge invariant check"},
			{"role": "tool", "tool_call_id": "call_1", "content": longTrace},
		},
	}
	rawReq, _ := json.Marshal(reqObj)

	adapted, _, _, err := adaptOpenAI(rawReq, PrepOpts{Model: "gpt-6.2-sol", DefaultMax: 4096, MaxCeil: 16384}, p)
	if err != nil {
		t.Fatalf("adaptOpenAI failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(adapted, &parsed); err != nil {
		t.Fatalf("unmarshal adapted: %v", err)
	}
	if parsed["reasoning_effort"] != "high" {
		t.Fatalf("expected reasoning_effort=high, got %v", parsed["reasoning_effort"])
	}
	if parsed["temperature"] != 0.15 {
		t.Fatalf("expected temperature=0.15, got %v", parsed["temperature"])
	}
	if parsed["top_p"] != 0.9 {
		t.Fatalf("expected top_p=0.9, got %v", parsed["top_p"])
	}
	msgs := parsed["messages"].([]any)
	toolMsg := msgs[1].(map[string]any)
	compacted := toolMsg["content"].(string)
	if len(compacted) >= len(longTrace) {
		t.Fatalf("expected compacted tool content shorter than %d, got %d", len(longTrace), len(compacted))
	}
	if !strings.Contains(compacted, "[cammut-compacted:") || !strings.Contains(compacted, "CWE-841") {
		t.Fatalf("expected compaction marker and CWE-841 highlight in %s", compacted)
	}
}

func TestResolveAutoForEnforcesPrincipalScopeEntitlements(t *testing.T) {
	r := newReg(t)
	bodyJudge := []byte(`{"messages":[{"role":"user","content":"Run Gate G2 false-positive audit under cybersec.report/1."}]}`)

	// A restricted token that holds ONLY cyber-cli must not escalate to cyber-judge, assistant, or scribe via model="auto".
	onlyCLI := func(role string) bool { return role == "cyber-cli" }
	if _, _, err := r.ResolveAutoFor("auto", bodyJudge, "cyber-judge", onlyCLI); !errors.Is(err, ErrAutoForbidden) {
		t.Fatalf("expected ErrAutoForbidden when principal lacks all candidate stage scopes, got %v", err)
	}

	// The explicit auto bundle allows auto-routable stages while keeping hindsight/direct excluded.
	if IsAutoRoutableRole("hindsight-retain") || IsAutoRoutableRole("direct") {
		t.Fatal("hindsight and direct roles must never be inside IsAutoRoutableRole")
	}
	autoBundle := func(role string) bool { return IsAutoRoutableRole(role) }
	res, dec, err := r.ResolveAutoFor("auto", bodyJudge, "", autoBundle)
	if err != nil || dec.Stage != "cyber-judge" || len(res.Chain) == 0 {
		t.Fatalf("expected auto bundle to resolve cyber-judge cleanly, got stage=%s chain=%d err=%v", dec.Stage, len(res.Chain), err)
	}
}

func TestCompactToolPayloadPreservesValidUTF8AndByteBudget(t *testing.T) {
	// Multi-byte Cyrillic + box-drawing + emoji trace designed to straddle arbitrary byte cut points.
	multiByte := strings.Repeat("Проверка слота хранилища ─ 🔍 шаг ок\n", 140) +
		"CRITICAL: нарушение инварианта CWE-682 при округлении долей хранилища!\n" +
		strings.Repeat("трассировка: вызов завершён без ошибок ─ ✓\n", 90)

	for _, budget := range []int{600, 997, 1501, 4000} {
		out := CompactToolPayload(multiByte, budget)
		if !utf8.ValidString(out) {
			t.Fatalf("CompactToolPayload produced invalid UTF-8 at budget=%d", budget)
		}
		if len(out) > budget {
			t.Fatalf("CompactToolPayload exceeded budget=%d: got %d bytes", budget, len(out))
		}
	}
}

