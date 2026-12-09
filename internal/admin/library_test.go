package admin

import (
	"net/http"
	"path/filepath"
	"testing"

	"cammut/internal/library"
	"cammut/internal/store"
)

func TestLibraryConsoleAPIAuthCSRFAndCRUD(t *testing.T) {
	lst, err := store.Open(filepath.Join(t.TempDir(), "lib_admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lst.Close() })
	libSvc, err := library.New(library.Options{DB: lst.DB(), RerankerURL: "http://127.0.0.1:1", TEIURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}

	a := newAPI(t, func(cfg *Config) {
		cfg.Library = libSvc
	})

	if a.req("GET", "/api/v1/library/status", nil, "").StatusCode != http.StatusUnauthorized {
		t.Fatal("library status must require admin session")
	}
	sess := a.login()
	if a.req("POST", "/api/v1/library/sim", map[string]any{"rule_key": "figures.test"}, sess, func(r *http.Request) {
		r.Header.Del("X-Requested-With")
	}).StatusCode != http.StatusForbidden {
		t.Fatal("library sim POST must enforce CSRF header")
	}

	fc := 1
	r := a.req("POST", "/api/v1/library/cards", map[string]any{
		"card": library.Card{
			ID: "doi:10.1038/s41586-024-07487-w", Campaign: "default", Concept: "c2_flow",
			Title: "Accurate structure prediction", Year: 2024, Venue: "Nature",
			RetractionCheck: "clean", FullTextRead: true, Verdict: "rely",
			ChainTree: library.ChainTree{HToM: 0.9, MToR: 0.9, RToFigSI: 0.95, FraudClean: &fc, Reproducible: 0.85},
		},
	}, sess)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("ingest card status=%d", r.StatusCode)
	}

	r = a.req("POST", "/api/v1/library/sim", map[string]any{
		"rule_key":  "figures.no-footer",
		"domain":    "figures",
		"root_cause": "Footer clutter",
		"directive": "Omit footers until requested.",
		"salience":  0.95,
		"validity":  1.0,
	}, sess)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("upsert sim status=%d", r.StatusCode)
	}

	var st library.StatusSummary
	r = a.req("GET", "/api/v1/library/status", nil, sess)
	decode(t, r, &st)
	if r.StatusCode != http.StatusOK || st.TotalCards != 1 || st.ActiveSIMRules != 1 {
		t.Fatalf("status: code=%d %+v", r.StatusCode, st)
	}
}
