package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ErrAutoForbidden indicates that a caller lacks scope for every candidate stage role of an automated routing call.
var ErrAutoForbidden = errors.New("token lacks scope for automated routing stage")

// IsAutoRoutableRole defines the explicit stage bundle authorized by scope "llm/role/auto" (excluding hindsight/direct).
func IsAutoRoutableRole(role string) bool {
	switch role {
	case "cyber-cli", "cyber-triage", "cyber-audit", "cyber-judge", "judge", "assistant", "scribe":
		return true
	default:
		return false
	}
}

// StageDecision explains how an automated routing call ("auto" or "role:auto") selected its stage role.
type StageDecision struct {
	Stage         string   `json:"stage"`
	ResolvedRole  string   `json:"resolved_role"`
	Reason        string   `json:"reason"`
	EstTokens     int      `json:"est_tokens"`
	FallbackRoles []string `json:"fallback_roles"`
}

func normalizeStageHint(hint string) string {
	switch strings.ToLower(strings.TrimSpace(hint)) {
	case "cli", "stage0", "stage0-cli", "cyber-cli":
		return "cyber-cli"
	case "triage", "stage1", "stage1-triage", "cyber-triage":
		return "cyber-triage"
	case "audit", "stage2", "stage2-audit", "cyber-audit":
		return "cyber-audit"
	case "judge", "disprover", "stage3", "stage3-judge", "cyber-judge":
		return "cyber-judge"
	case "assistant", "general":
		return "assistant"
	default:
		return ""
	}
}

func fallbackCascade(stage string) []string {
	switch stage {
	case "cyber-judge":
		return []string{"cyber-judge", "judge", "cyber-audit", "assistant", "scribe"}
	case "cyber-audit":
		return []string{"cyber-audit", "assistant", "scribe"}
	case "cyber-triage":
		return []string{"cyber-triage", "cyber-audit", "scribe", "assistant"}
	case "cyber-cli":
		return []string{"cyber-cli", "cyber-triage", "scribe", "assistant"}
	default:
		return []string{"assistant", "scribe"}
	}
}

func extractPromptText(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		System   any `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return strings.ToLower(string(body))
	}
	var b strings.Builder
	appendAny := func(v any) {
		switch x := v.(type) {
		case string:
			b.WriteString(x)
			b.WriteByte('\n')
		case []any:
			for _, it := range x {
				if m, ok := it.(map[string]any); ok {
					if t, ok := m["text"].(string); ok {
						b.WriteString(t)
						b.WriteByte('\n')
					}
					if c, ok := m["content"].(string); ok {
						b.WriteString(c)
						b.WriteByte('\n')
					}
				}
			}
		}
	}
	appendAny(payload.System)
	for _, msg := range payload.Messages {
		appendAny(msg.Content)
	}
	return strings.ToLower(b.String())
}

func containsAnyKeyword(text string, words ...string) (string, bool) {
	for _, w := range words {
		if strings.Contains(text, w) {
			return w, true
		}
	}
	return "", false
}

// ClassifyStage deterministically maps a chat/messages request body and optional header hint to a stage role.
func ClassifyStage(body []byte, stageHint string) StageDecision {
	est := len(body)/3 + 1
	if h := normalizeStageHint(stageHint); h != "" {
		return StageDecision{
			Stage:         h,
			Reason:        "explicit stage header override (" + h + ")",
			EstTokens:     est,
			FallbackRoles: fallbackCascade(h),
		}
	}
	text := extractPromptText(body)
	if text == "" {
		return StageDecision{
			Stage:         "assistant",
			Reason:        "default general routing chain",
			EstTokens:     est,
			FallbackRoles: fallbackCascade("assistant"),
		}
	}
	if kw, ok := containsAnyKeyword(text,
		"gate g2", "gate g3", "disprove", "disprover", "cross-family", "cybersec.report/1",
		"arc.audit/1", "combine-winners", "false-positive audit", "second opinion", "arbitrat",
	); ok {
		return StageDecision{
			Stage:         "cyber-judge",
			Reason:        fmt.Sprintf("stage-3 verification/disprover signal (%q)", kw),
			EstTokens:     est,
			FallbackRoles: fallbackCascade("cyber-judge"),
		}
	}
	if kw, ok := containsAnyKeyword(text,
		"pragma solidity", "foundry", "forge test", "anvil", "reentrancy", "erc-4626", "erc4626",
		"flash loan", "flash-loan", "invariant", "cwe-", "vulnerability", "taint", "slither",
		"aderyn", "halmos", "echidna", "medusa", "immunefi", "solodit", "storage-slot", "clickjacking",
	); ok {
		return StageDecision{
			Stage:         "cyber-audit",
			Reason:        fmt.Sprintf("stage-2 deep vulnerability/invariant signal (%q)", kw),
			EstTokens:     est,
			FallbackRoles: fallbackCascade("cyber-audit"),
		}
	}
	if kw, ok := containsAnyKeyword(text,
		"triage", "ast slice", "sink scan", "call-graph", "pentestingchecklist", "checklist state",
		"pre-filter", "semgrep", "codeql", "joern", "dep_audit", "static_audit",
	); ok {
		return StageDecision{
			Stage:         "cyber-triage",
			Reason:        fmt.Sprintf("stage-1 static/checklist triage signal (%q)", kw),
			EstTokens:     est,
			FallbackRoles: fallbackCascade("cyber-triage"),
		}
	}
	if est < 3500 {
		if kw, ok := containsAnyKeyword(text,
			"cli flag", "command flag", "nmap", "nuclei", "subfinder", "cast call", "cast storage",
			"bash command", "shell flag", "exact cli", "ghidra headless",
		); ok {
			return StageDecision{
				Stage:         "cyber-cli",
				Reason:        fmt.Sprintf("stage-0 compact CLI synthesis signal (%q, ~%d tok)", kw, est),
				EstTokens:     est,
				FallbackRoles: fallbackCascade("cyber-cli"),
			}
		}
	}
	if est >= 10000 && strings.Contains(text, "```") {
		return StageDecision{
			Stage:         "cyber-audit",
			Reason:        fmt.Sprintf("large multi-block code payload (~%d tok)", est),
			EstTokens:     est,
			FallbackRoles: fallbackCascade("cyber-audit"),
		}
	}
	return StageDecision{
		Stage:         "assistant",
		Reason:        fmt.Sprintf("general assistant workload (~%d tok)", est),
		EstTokens:     est,
		FallbackRoles: fallbackCascade("assistant"),
	}
}

// ResolveAuto resolves "auto" or "role:auto" (or any other spec) using stage classification and deterministic role cascade.
func (r *Registry) ResolveAuto(spec string, body []byte, stageHint string) (Resolved, StageDecision, error) {
	return r.ResolveAutoFor(spec, body, stageHint, nil)
}

// ResolveAutoFor resolves "auto" or "role:auto" while filtering candidate stage roles through an optional principal entitlement predicate.
func (r *Registry) ResolveAutoFor(spec string, body []byte, stageHint string, allowRole func(string) bool) (Resolved, StageDecision, error) {
	if spec != "auto" && spec != "role:auto" {
		res, err := r.Resolve(spec)
		return res, StageDecision{Stage: res.Role, ResolvedRole: res.Role, EstTokens: len(body)/3 + 1}, err
	}
	dec := ClassifyStage(body, stageHint)
	allowedCount := 0
	for _, roleName := range dec.FallbackRoles {
		if allowRole != nil && !allowRole(roleName) {
			continue
		}
		allowedCount++
		res, err := r.Resolve("role:" + roleName)
		if err == nil && len(res.Chain) > 0 {
			dec.ResolvedRole = roleName
			return res, dec, nil
		}
	}
	if allowRole != nil && allowedCount == 0 {
		return Resolved{}, dec, fmt.Errorf("%w: stage %s requires role scope", ErrAutoForbidden, dec.Stage)
	}
	return Resolved{}, dec, fmt.Errorf("%w: automated router found no enabled model across %v", ErrNoRoute, dec.FallbackRoles)
}

func utf8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func utf8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// CompactToolPayload shortens verbose scanner/test traces on valid UTF-8 rune boundaries while keeping high-signal error/revert lines and a SHA-256 digest within maxChars bytes.
func CompactToolPayload(text string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 4000
	}
	text = strings.ToValidUTF8(text, "\uFFFD")
	if len(text) <= maxChars {
		return text
	}
	sum := sha256.Sum256([]byte(text))
	digest := hex.EncodeToString(sum[:16])

	lines := strings.Split(text, "\n")
	var highlights []string
	maxHighlightLine := 180
	if maxChars < 1200 {
		maxHighlightLine = maxChars / 10
		if maxHighlightLine < 40 {
			maxHighlightLine = 40
		}
	}
	for _, ln := range lines {
		low := strings.ToLower(ln)
		if strings.Contains(low, "error") || strings.Contains(low, "revert") ||
			strings.Contains(low, "fail") || strings.Contains(low, "panic") ||
			strings.Contains(low, "vulnerability") || strings.Contains(low, "counterexample") ||
			strings.Contains(low, "cwe-") || strings.Contains(low, "high") || strings.Contains(low, "critical") {
			trimmed := strings.TrimSpace(ln)
			if len(trimmed) > maxHighlightLine {
				trimmed = utf8Prefix(trimmed, maxHighlightLine) + "…"
			}
			highlights = append(highlights, trimmed)
			if len(highlights) >= 10 {
				break
			}
		}
	}

	var mid strings.Builder
	mid.WriteString(fmt.Sprintf("\n\n[cammut-compacted: %d bytes total, sha256_128=%s, lines=%d]\n", len(text), digest, len(lines)))
	if len(highlights) > 0 {
		mid.WriteString("[profiler-highlights]\n")
		for _, h := range highlights {
			if mid.Len()+len(h)+16 > maxChars*45/100 {
				break
			}
			mid.WriteString("  • ")
			mid.WriteString(h)
			mid.WriteByte('\n')
		}
	}
	mid.WriteString("\n[tail]\n")
	midStr := mid.String()
	if len(midStr) >= maxChars {
		return utf8Prefix(midStr, maxChars)
	}
	rem := maxChars - len(midStr)
	headBudget := rem * 60 / 100
	tailBudget := rem - headBudget
	if headBudget+tailBudget >= len(text) {
		return text
	}
	return utf8Prefix(text, headBudget) + midStr + utf8Suffix(text, tailBudget)
}
