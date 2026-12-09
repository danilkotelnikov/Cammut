package library

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func openTestLibrary(t *testing.T, rerankURL string) *Service {
	t.Helper()
	p := filepath.Join(t.TempDir(), "lib.db")
	db, err := sql.Open("sqlite", "file:"+p+"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	svc, err := New(Options{DB: db, RerankerURL: rerankURL})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func intPtr(v int) *int { return &v }

func TestZeroAuthorityBiasFraudGateAndONNXRerank(t *testing.T) {
	// Fake ONNX reranker server returning high raw relevance even for a fraudulent paper, proving fraud_clean=0 gates it to 0.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/info" {
			_ = json.NewEncoder(w).Encode(map[string]any{"model_id": "student", "version": "cammut-rerank-sort 1.0"})
			return
		}
		var body struct {
			Texts []string `json:"texts"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		type item struct {
			Index int     `json:"index"`
			Score float64 `json:"score"`
		}
		out := make([]item, len(body.Texts))
		for i := range body.Texts {
			out[i] = item{Index: i, Score: 0.92}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer ts.Close()

	svc := openTestLibrary(t, ts.URL)

	// Identical forensic chain across "Nature" and "arXiv preprint" MUST receive identical tree score (0.00 prestige weight).
	ct := ChainTree{HToM: 0.9, MToR: 0.85, RToFigSI: 0.95, FraudClean: intPtr(1), Reproducible: 0.8}
	lo1, s1, err := ComputeTreeScore(ct)
	if err != nil {
		t.Fatal(err)
	}
	cards := []Card{
		{
			ID: "doi:10.1038/test-nature", Campaign: "default", Concept: "c2_flow",
			Title: "SE(3) flow matching in Nature", Year: 2025, Venue: "Nature",
			RetractionCheck: "clean", FullTextRead: true, Verdict: "rely",
			ChainTree: ct,
		},
		{
			ID: "arxiv:2603.99999", Campaign: "default", Concept: "c2_flow",
			Title: "SE(3) flow matching preprint", Year: 2026, Venue: "arXiv preprint",
			RetractionCheck: "clean", FullTextRead: true, Verdict: "rely",
			ChainTree: ct,
		},
		{
			ID: "doi:10.1038/fraud-retracted", Campaign: "default", Concept: "c2_flow",
			Title: "Retracted circular benchmark SE(3) flow matching", Year: 2025, Venue: "Science",
			RetractionCheck: "retracted", FullTextRead: true, Verdict: "reject",
			ChainTree: ChainTree{HToM: 0.95, MToR: 0.95, RToFigSI: 0.95, FraudClean: intPtr(0), Reproducible: 0.95},
		},
	}
	// Add 14 more cards across both classes so 2-fold Platt calibration activates cleanly.
	for i := 0; i < 14; i++ {
		good := i%2 == 0
		fc := 1
		v := "rely"
		hm := 0.88
		if !good {
			v = "background"
			hm = 0.25
		}
		cards = append(cards, Card{
			ID: fmt.Sprintf("arxiv:2601.000%d", i), Campaign: "default", Concept: "c2_flow",
			Title: fmt.Sprintf("Study %d on Riemannian flow transport", i), Year: 2026, Venue: "ICLR",
			RetractionCheck: "clean", FullTextRead: true, Verdict: v,
			ChainTree: ChainTree{HToM: hm, MToR: hm, RToFigSI: hm, FraudClean: &fc, Reproducible: hm},
		})
	}

	n, _, cal, err := svc.IngestCards(cards)
	if err != nil || n != len(cards) {
		t.Fatalf("ingest cards: n=%d err=%v", n, err)
	}
	if !cal.Calibrated {
		t.Fatalf("expected 2-fold Platt calibration to activate: %+v", cal)
	}

	got, err := svc.ListCards(SearchQuery{Campaign: "default", Query: "SE(3) flow"})
	if err != nil || len(got) < 3 {
		t.Fatalf("list cards: len=%d err=%v", len(got), err)
	}
	byID := map[string]Card{}
	for _, c := range got {
		byID[c.ID] = c
	}
	if byID["doi:10.1038/test-nature"].TreeScore != s1 || byID["arxiv:2603.99999"].TreeScore != s1 || byID["doi:10.1038/test-nature"].RawLogOdds != lo1 {
		t.Fatalf("venue prestige leaked into tree score: nature=%+v arxiv=%+v", byID["doi:10.1038/test-nature"], byID["arxiv:2603.99999"])
	}
	if byID["doi:10.1038/fraud-retracted"].PosteriorQ != 0.0 {
		t.Fatalf("fraud_clean=0 card was not zero-gated: %+v", byID["doi:10.1038/fraud-retracted"])
	}

	rr, err := svc.Rerank("SE(3) flow matching", "default", "", 10, false)
	if err != nil || rr.RerankerEngine != "cammuteur-r1-onnx" {
		t.Fatalf("rerank: engine=%q err=%v", rr.RerankerEngine, err)
	}
	for _, item := range rr.Items {
		if item.ID == "doi:10.1038/fraud-retracted" && item.CombinedScore != 0.0 {
			t.Fatalf("fraudulent paper received non-zero combined score: %+v", item)
		}
	}
}

func TestSIMInPlaceSupersessionAndCampaignQuotas(t *testing.T) {
	svc := openTestLibrary(t, "http://127.0.0.1:1")

	r1, err := svc.UpsertSIM(SimEntry{
		RuleKey: "figures.footer-policy", Domain: "figures",
		RootCause: "Footer provenance chrome cluttered scientific plates",
		Directive: "Omit footers until explicitly requested by the owner.",
		Salience:  0.95, Validity: 1.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.UpsertSIM(SimEntry{
		RuleKey: "figures.footer-policy", Domain: "figures",
		RootCause: "Footer and middle-dot delimiters reduced visual clarity",
		Directive: "Omit all footers, U+00B7 middle-dots, and PDB source badges on canvas.",
		Salience:  1.0, Validity: 1.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Supersedes != r1.ID {
		t.Fatalf("expected r2 to supersede %s, got %s", r1.ID, r2.Supersedes)
	}

	active, err := svc.QuerySIM("figures", "", false, 10)
	if err != nil || len(active) != 1 || active[0].ID != r2.ID {
		t.Fatalf("expected exactly 1 active SIM rule (%s), got %+v err=%v", r2.ID, active, err)
	}

	// Below-threshold SIM rule must be rejected
	if _, err := svc.UpsertSIM(SimEntry{
		RuleKey: "routine.step", Domain: "figures", RootCause: "transient", Directive: "skip",
		Salience: 0.4, Validity: 0.5,
	}); err == nil {
		t.Fatal("expected low-score SIM entry to be rejected")
	}

	// Figure archetype validation + campaign status check
	if _, err := svc.IngestFigures([]FigureRecord{{
		Campaign: "default", PaperID: "doi:10.1038/s41586-024-07487-w", FigureNum: "Fig. 1",
		Archetype: "network_arch", PanelLayout: "3-column pipeline", VisualTraits: "Clean white ground", WhatWorks: "Clear tensor shapes",
	}}); err != nil {
		t.Fatal(err)
	}
	rep, err := svc.CampaignStatus("default", 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rep.TotalFigures != 1 || rep.ArchetypeCounts["network_arch"] != 1 {
		t.Fatalf("unexpected figure counts: %+v", rep)
	}
}
