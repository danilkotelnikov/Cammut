package main

import (
	"io"
	"log/slog"
	"testing"
)

func TestExistingProviderKeyGetsItsPolicyBecauseTheRegistryIsSeededBeforeTheBackfill(t *testing.T) {
	parts, st, v := llmParts4Test(t)
	if err := v.Put("GENERALCOMPUTE_API_KEY", "legacy-key-value"); err != nil { // a secret from before the upgrade: no policy yet
		t.Fatal(err)
	}
	if err := v.Put("UNRELATED", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := buildLLM(st, parts, slog.New(slog.NewTextHandler(io.Discard, nil)), "127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	p, ok := v.Policy("GENERALCOMPUTE_API_KEY")
	if !ok || p.Purpose != "llm-provider-key" || len(p.Hosts) != 1 || p.Hosts[0] != "api.generalcompute.com" {
		t.Fatalf("the seeded provider must exist before the backfill reads it: %+v", p)
	}
	if p, _ := v.Policy("UNRELATED"); p.Purpose != "other" {
		t.Fatalf("an unreferenced secret is never transmitted: %+v", p)
	}
}
