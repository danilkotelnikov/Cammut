// Package library implements Cammut's Library-1M scientific card and figure store (cammut.library_1m/2),
// zero-authority-bias forensic tree-decision scoring with 2-fold Platt calibration (cammut.decision/1),
// Cammuteur-R1 ONNX cross-encoder reranking, and Google Gemini CRSI Self-Improvement Memory (cammut.sim/1).
package library

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	ErrBadInput = errors.New("bad input")
	ErrNotFound = errors.New("not found")
)

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadInput, fmt.Sprintf(format, a...))
}

var (
	campaignRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	conceptRe  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,80}$`)
	ruleKeyRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{1,95}$`)

	AllowedArchetypes = []string{
		"plots",
		"renders_3d",
		"schematics_math",
		"facility_bio_art",
		"network_arch",
	}
	archetypeSet = map[string]bool{
		"plots":            true,
		"renders_3d":       true,
		"schematics_math":  true,
		"facility_bio_art": true,
		"network_arch":     true,
	}
	verdictSet = map[string]bool{
		"rely":                true,
		"use-with-conditions": true,
		"background":          true,
		"reject":              true,
	}
	secretRe = []*regexp.Regexp{
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`),
		regexp.MustCompile(`\bghp_[A-Za-z0-9]{16,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{16,}\b`),
		regexp.MustCompile(`\bcmt_[0-9a-fA-F]{24,}\b`),
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]{12,}\b`),
	}
)

func redact(s string) string {
	out := s
	for _, re := range secretRe {
		out = re.ReplaceAllString(out, "[REDACTED:R007]")
	}
	return out
}

const libraryDDL = `
CREATE TABLE IF NOT EXISTS lib_cards(
  seq INTEGER PRIMARY KEY,
  id TEXT NOT NULL,
  campaign TEXT NOT NULL,
  concept TEXT NOT NULL,
  title TEXT NOT NULL,
  year INTEGER NOT NULL DEFAULT 0,
  venue TEXT NOT NULL DEFAULT '',
  retraction_checked TEXT NOT NULL DEFAULT '',
  full_text_read INTEGER NOT NULL DEFAULT 1,
  claims_json TEXT NOT NULL DEFAULT '[]',
  figures_json TEXT NOT NULL DEFAULT '[]',
  additional_files_json TEXT NOT NULL DEFAULT '[]',
  verdict TEXT NOT NULL CHECK(verdict IN ('rely','use-with-conditions','background','reject')),
  reason TEXT NOT NULL DEFAULT '',
  h_to_m REAL NOT NULL,
  m_to_r REAL NOT NULL,
  r_to_fig_si REAL NOT NULL,
  fraud_clean INTEGER NOT NULL CHECK(fraud_clean IN (0, 1)),
  reproducible REAL NOT NULL,
  raw_log_odds REAL NOT NULL,
  tree_score REAL NOT NULL,
  posterior_q REAL NOT NULL,
  sha256 TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE(campaign, id)
);
CREATE INDEX IF NOT EXISTS lib_cards_campaign_concept ON lib_cards(campaign, concept, verdict);
CREATE VIRTUAL TABLE IF NOT EXISTS lib_cards_fts USING fts5(
  title, claims_json, figures_json, reason, concept,
  content='lib_cards', content_rowid='seq', tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS lib_cards_ai AFTER INSERT ON lib_cards BEGIN
  INSERT INTO lib_cards_fts(rowid, title, claims_json, figures_json, reason, concept)
  VALUES (new.seq, new.title, new.claims_json, new.figures_json, new.reason, new.concept);
END;
CREATE TRIGGER IF NOT EXISTS lib_cards_ad AFTER DELETE ON lib_cards BEGIN
  INSERT INTO lib_cards_fts(lib_cards_fts, rowid, title, claims_json, figures_json, reason, concept)
  VALUES ('delete', old.seq, old.title, old.claims_json, old.figures_json, old.reason, old.concept);
END;
CREATE TRIGGER IF NOT EXISTS lib_cards_au AFTER UPDATE ON lib_cards BEGIN
  INSERT INTO lib_cards_fts(lib_cards_fts, rowid, title, claims_json, figures_json, reason, concept)
  VALUES ('delete', old.seq, old.title, old.claims_json, old.figures_json, old.reason, old.concept);
  INSERT INTO lib_cards_fts(rowid, title, claims_json, figures_json, reason, concept)
  VALUES (new.seq, new.title, new.claims_json, new.figures_json, new.reason, new.concept);
END;

CREATE TABLE IF NOT EXISTS lib_figures(
  seq INTEGER PRIMARY KEY,
  fig_id TEXT NOT NULL,
  campaign TEXT NOT NULL,
  paper_id TEXT NOT NULL,
  figure_num TEXT NOT NULL,
  archetype TEXT NOT NULL CHECK(archetype IN ('plots','renders_3d','schematics_math','facility_bio_art','network_arch')),
  panel_layout TEXT NOT NULL DEFAULT '',
  visual_traits TEXT NOT NULL DEFAULT '',
  what_works TEXT NOT NULL DEFAULT '',
  linked_claim TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL DEFAULT '',
  license TEXT NOT NULL DEFAULT '',
  sha256 TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE(campaign, fig_id)
);
CREATE INDEX IF NOT EXISTS lib_figures_campaign_arch ON lib_figures(campaign, archetype);
CREATE VIRTUAL TABLE IF NOT EXISTS lib_figures_fts USING fts5(
  paper_id, archetype, panel_layout, visual_traits, what_works, linked_claim,
  content='lib_figures', content_rowid='seq', tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS lib_figures_ai AFTER INSERT ON lib_figures BEGIN
  INSERT INTO lib_figures_fts(rowid, paper_id, archetype, panel_layout, visual_traits, what_works, linked_claim)
  VALUES (new.seq, new.paper_id, new.archetype, new.panel_layout, new.visual_traits, new.what_works, new.linked_claim);
END;
CREATE TRIGGER IF NOT EXISTS lib_figures_ad AFTER DELETE ON lib_figures BEGIN
  INSERT INTO lib_figures_fts(lib_figures_fts, rowid, paper_id, archetype, panel_layout, visual_traits, what_works, linked_claim)
  VALUES ('delete', old.seq, old.paper_id, old.archetype, old.panel_layout, old.visual_traits, old.what_works, old.linked_claim);
END;
CREATE TRIGGER IF NOT EXISTS lib_figures_au AFTER UPDATE ON lib_figures BEGIN
  INSERT INTO lib_figures_fts(lib_figures_fts, rowid, paper_id, archetype, panel_layout, visual_traits, what_works, linked_claim)
  VALUES ('delete', old.seq, old.paper_id, old.archetype, old.panel_layout, old.visual_traits, old.what_works, old.linked_claim);
  INSERT INTO lib_figures_fts(rowid, paper_id, archetype, panel_layout, visual_traits, what_works, linked_claim)
  VALUES (new.seq, new.paper_id, new.archetype, new.panel_layout, new.visual_traits, new.what_works, new.linked_claim);
END;

CREATE TABLE IF NOT EXISTS lib_sim(
  seq INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  rule_key TEXT NOT NULL,
  domain TEXT NOT NULL,
  root_cause TEXT NOT NULL,
  directive TEXT NOT NULL,
  evidence_hash TEXT NOT NULL DEFAULT '',
  salience REAL NOT NULL,
  validity REAL NOT NULL,
  score REAL NOT NULL,
  status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','superseded','retracted')),
  supersedes TEXT NOT NULL DEFAULT '',
  superseded_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS lib_sim_active_key ON lib_sim(rule_key) WHERE status='active';
CREATE INDEX IF NOT EXISTS lib_sim_domain ON lib_sim(domain, status, updated_at);
`

type ChainTree struct {
	HToM         float64 `json:"h_to_m"`
	MToR         float64 `json:"m_to_r"`
	RToFigSI     float64 `json:"r_to_fig_si"`
	FraudClean   *int    `json:"fraud_clean"`
	Reproducible float64 `json:"reproducible"`
}

type Card struct {
	ID              string          `json:"id"`
	Campaign        string          `json:"campaign"`
	Concept         string          `json:"concept"`
	Title           string          `json:"title"`
	Year            int             `json:"year"`
	Venue           string          `json:"venue"` // bibliographic display only; exact 0.00 weight in scoring
	RetractionCheck string          `json:"retraction_checked"`
	FullTextRead    bool            `json:"full_text_read"`
	Claims          json.RawMessage `json:"claims,omitempty"`
	Figures         json.RawMessage `json:"figures,omitempty"`
	AdditionalFiles json.RawMessage `json:"additional_files,omitempty"`
	Verdict         string          `json:"verdict"`
	Reason          string          `json:"reason"`
	ChainTree       ChainTree       `json:"chain_tree"`
	RawLogOdds      float64         `json:"raw_log_odds"`
	TreeScore       float64         `json:"tree_score"`
	PosteriorQ      float64         `json:"posterior_q"`
	SHA256          string          `json:"sha256"`
	UpdatedAt       string          `json:"updated_at,omitempty"`
}

type FigureRecord struct {
	FigID        string `json:"id"`
	Campaign     string `json:"campaign"`
	PaperID      string `json:"paper_id"`
	FigureNum    string `json:"figure_num"`
	Archetype    string `json:"archetype"`
	PanelLayout  string `json:"panel_layout"`
	VisualTraits string `json:"visual_traits"`
	WhatWorks    string `json:"what_works"`
	LinkedClaim  string `json:"linked_claim"`
	SourceURL    string `json:"source_url,omitempty"`
	License      string `json:"license,omitempty"`
	SHA256       string `json:"sha256"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

type SimEntry struct {
	ID           string  `json:"id"`
	RuleKey      string  `json:"rule_key"`
	Domain       string  `json:"domain"`
	RootCause    string  `json:"root_cause"`
	Directive    string  `json:"directive"`
	EvidenceHash string  `json:"evidence_hash"`
	Salience     float64 `json:"salience"`
	Validity     float64 `json:"validity"`
	Score        float64 `json:"score"`
	Status       string  `json:"status"`
	Supersedes   string  `json:"supersedes,omitempty"`
	SupersededBy string  `json:"superseded_by,omitempty"`
	UpdatedAt    string  `json:"updated_at"`
}

type Options struct {
	DB          *sql.DB
	RerankerURL string // e.g. http://127.0.0.1:18081
	TEIURL      string // e.g. http://127.0.0.1:18080
	JudgeFn     JudgeFunc
	HTTPClient  *http.Client
	Now         func() time.Time
}

type JudgeFunc func(query string, top []RankedCard) (string, error)

type Service struct {
	db          *sql.DB
	rerankerURL string
	teiURL      string
	judge       JudgeFunc
	http        *http.Client
	now         func() time.Time
}

func New(opts Options) (*Service, error) {
	if opts.DB == nil {
		return nil, errors.New("library: nil database")
	}
	if _, err := opts.DB.Exec(libraryDDL); err != nil {
		return nil, fmt.Errorf("library schema: %w", err)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	hc := opts.HTTPClient
	if hc == nil {
		tr := &http.Transport{
			Proxy:                 nil, // never leak loopback reranker/TEI requests through environment proxies
			ResponseHeaderTimeout: 5 * time.Second,
			IdleConnTimeout:       30 * time.Second,
			MaxIdleConnsPerHost:   4,
		}
		hc = &http.Client{
			Timeout:   6 * time.Second,
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	rerank := strings.TrimRight(strings.TrimSpace(opts.RerankerURL), "/")
	if rerank == "" {
		rerank = "http://127.0.0.1:18081"
	}
	tei := strings.TrimRight(strings.TrimSpace(opts.TEIURL), "/")
	if tei == "" {
		tei = "http://127.0.0.1:18080"
	}
	return &Service{
		db:          opts.DB,
		rerankerURL: rerank,
		teiURL:      tei,
		judge:       opts.JudgeFn,
		http:        hc,
		now:         now,
	}, nil
}

func (s *Service) SetJudge(fn JudgeFunc) { s.judge = fn }

func sigmoid(x float64) float64 {
	if x >= 0 {
		z := math.Exp(-x)
		return 1.0 / (1.0 + z)
	}
	z := math.Exp(x)
	return z / (1.0 + z)
}

func inUnit(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0) && x >= 0.0 && x <= 1.0
}

// ComputeTreeScore evaluates the zero-authority-bias forensic hypothesis->methods->results->fig/SI chain.
// Journal, publisher, author, or book prestige receives exact weight 0.00.
// FraudClean == 0 forces raw_log_odds = -20 and tree_score = 0.0 unconditionally.
func ComputeTreeScore(ct ChainTree) (rawLogOdds float64, treeScore float64, err error) {
	if ct.FraudClean == nil || (*ct.FraudClean != 0 && *ct.FraudClean != 1) {
		return 0, 0, bad("chain_tree.fraud_clean is required and must be 0 or 1")
	}
	if !inUnit(ct.HToM) || !inUnit(ct.MToR) || !inUnit(ct.RToFigSI) || !inUnit(ct.Reproducible) {
		return 0, 0, bad("chain_tree probabilities (h_to_m, m_to_r, r_to_fig_si, reproducible) must lie in [0, 1]")
	}
	if *ct.FraudClean == 0 {
		return -20.0, 0.0, nil
	}
	lo := -2.20 + 1.65*ct.HToM + 1.85*ct.MToR + 1.35*ct.RToFigSI + 0.95*ct.Reproducible
	return math.Round(lo*1e6) / 1e6, math.Round(sigmoid(lo)*1e6) / 1e6, nil
}

func normalizeJSONSlice(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "[]"
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "[]"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return redact(string(b))
}

func hashHex(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// IngestCards validates and upserts one or more scientific source cards, then recalibrates 2-fold Platt posteriors.
func (s *Service) IngestCards(in []Card) (stored int, campaign string, cal CalibrationStats, err error) {
	if len(in) == 0 {
		return 0, "", CalibrationStats{}, bad("at least one card is required")
	}
	if len(in) > 500 {
		return 0, "", CalibrationStats{}, bad("at most 500 cards per call")
	}
	now := s.now().Unix()
	campaigns := map[string]bool{}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, "", CalibrationStats{}, err
	}
	defer tx.Rollback()

	for _, c := range in {
		c.ID = strings.TrimSpace(c.ID)
		c.Campaign = strings.TrimSpace(c.Campaign)
		if c.Campaign == "" {
			c.Campaign = "default"
		}
		c.Concept = strings.TrimSpace(c.Concept)
		c.Title = redact(strings.TrimSpace(c.Title))
		c.Venue = redact(strings.TrimSpace(c.Venue))
		c.RetractionCheck = redact(strings.TrimSpace(c.RetractionCheck))
		c.Verdict = strings.TrimSpace(c.Verdict)
		c.Reason = redact(strings.TrimSpace(c.Reason))

		if c.ID == "" || len(c.ID) > 160 {
			return 0, "", CalibrationStats{}, bad("card id %q must be 1..160 chars", c.ID)
		}
		if !campaignRe.MatchString(c.Campaign) {
			return 0, "", CalibrationStats{}, bad("invalid campaign %q", c.Campaign)
		}
		if !conceptRe.MatchString(c.Concept) {
			return 0, "", CalibrationStats{}, bad("invalid concept %q", c.Concept)
		}
		if c.Title == "" {
			return 0, "", CalibrationStats{}, bad("card %q: title is required", c.ID)
		}
		if !verdictSet[c.Verdict] {
			return 0, "", CalibrationStats{}, bad("card %q: verdict must be rely, use-with-conditions, background, or reject", c.ID)
		}
		lo, ts, err := ComputeTreeScore(c.ChainTree)
		if err != nil {
			return 0, "", CalibrationStats{}, fmt.Errorf("card %q: %w", c.ID, err)
		}
		if *c.ChainTree.FraudClean == 0 && c.Verdict == "rely" {
			return 0, "", CalibrationStats{}, bad("card %q: fraud_clean=0 cannot carry verdict 'rely'", c.ID)
		}
		if c.Verdict == "rely" && strings.TrimSpace(c.RetractionCheck) == "" {
			return 0, "", CalibrationStats{}, bad("card %q: retraction_checked is required for verdict 'rely'", c.ID)
		}

		claims := normalizeJSONSlice(c.Claims)
		figs := normalizeJSONSlice(c.Figures)
		addFiles := normalizeJSONSlice(c.AdditionalFiles)
		sha := hashHex(c.Campaign, c.ID, c.Concept, c.Title, claims, figs, addFiles, c.Verdict, fmt.Sprintf("%.6f", lo))
		ft := 0
		if c.FullTextRead {
			ft = 1
		}

		if _, err := tx.Exec(`INSERT INTO lib_cards(
			id, campaign, concept, title, year, venue, retraction_checked, full_text_read,
			claims_json, figures_json, additional_files_json, verdict, reason,
			h_to_m, m_to_r, r_to_fig_si, fraud_clean, reproducible, raw_log_odds, tree_score, posterior_q,
			sha256, created_at, updated_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(campaign, id) DO UPDATE SET
			concept=excluded.concept, title=excluded.title, year=excluded.year, venue=excluded.venue,
			retraction_checked=excluded.retraction_checked, full_text_read=excluded.full_text_read,
			claims_json=excluded.claims_json, figures_json=excluded.figures_json,
			additional_files_json=excluded.additional_files_json, verdict=excluded.verdict, reason=excluded.reason,
			h_to_m=excluded.h_to_m, m_to_r=excluded.m_to_r, r_to_fig_si=excluded.r_to_fig_si,
			fraud_clean=excluded.fraud_clean, reproducible=excluded.reproducible,
			raw_log_odds=excluded.raw_log_odds, tree_score=excluded.tree_score, posterior_q=excluded.posterior_q,
			sha256=excluded.sha256, updated_at=excluded.updated_at`,
			c.ID, c.Campaign, c.Concept, c.Title, c.Year, c.Venue, c.RetractionCheck, ft,
			claims, figs, addFiles, c.Verdict, c.Reason,
			c.ChainTree.HToM, c.ChainTree.MToR, c.ChainTree.RToFigSI, *c.ChainTree.FraudClean, c.ChainTree.Reproducible,
			lo, ts, ts, sha, now, now,
		); err != nil {
			return 0, "", CalibrationStats{}, err
		}
		stored++
		campaigns[c.Campaign] = true
		campaign = c.Campaign
	}
	if err := tx.Commit(); err != nil {
		return 0, "", CalibrationStats{}, err
	}

	// Recalibrate 2-fold out-of-fold Platt posteriors per affected campaign outside the write transaction.
	for camp := range campaigns {
		var cerr error
		cal, cerr = s.RecalibrateCampaign(camp)
		if cerr != nil {
			return stored, campaign, cal, cerr
		}
	}
	return stored, campaign, cal, nil
}

// IngestFigures validates and upserts one or more SOTA distilled figure records.
func (s *Service) IngestFigures(in []FigureRecord) (int, error) {
	if len(in) == 0 {
		return 0, bad("at least one figure record is required")
	}
	if len(in) > 600 {
		return 0, bad("at most 600 figure records per call")
	}
	now := s.now().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stored := 0
	for _, f := range in {
		f.Campaign = strings.TrimSpace(f.Campaign)
		if f.Campaign == "" {
			f.Campaign = "default"
		}
		f.PaperID = strings.TrimSpace(f.PaperID)
		f.FigureNum = strings.TrimSpace(f.FigureNum)
		f.Archetype = strings.TrimSpace(f.Archetype)
		f.FigID = strings.TrimSpace(f.FigID)
		if f.FigID == "" && f.PaperID != "" && f.FigureNum != "" {
			f.FigID = f.PaperID + "#" + f.FigureNum + ":" + f.Archetype
		}
		if f.FigID == "" || f.PaperID == "" || f.FigureNum == "" {
			return 0, bad("figure record requires paper_id and figure_num")
		}
		if !campaignRe.MatchString(f.Campaign) {
			return 0, bad("invalid campaign %q", f.Campaign)
		}
		if !archetypeSet[f.Archetype] {
			return 0, bad("figure %q: archetype %q must be one of %v", f.FigID, f.Archetype, AllowedArchetypes)
		}
		f.PanelLayout = redact(strings.TrimSpace(f.PanelLayout))
		f.VisualTraits = redact(strings.TrimSpace(f.VisualTraits))
		f.WhatWorks = redact(strings.TrimSpace(f.WhatWorks))
		f.LinkedClaim = redact(strings.TrimSpace(f.LinkedClaim))
		f.SourceURL = redact(strings.TrimSpace(f.SourceURL))
		f.License = redact(strings.TrimSpace(f.License))
		sha := hashHex(f.Campaign, f.FigID, f.PaperID, f.FigureNum, f.Archetype, f.VisualTraits, f.WhatWorks, f.LinkedClaim)

		if _, err := tx.Exec(`INSERT INTO lib_figures(
			fig_id, campaign, paper_id, figure_num, archetype, panel_layout, visual_traits,
			what_works, linked_claim, source_url, license, sha256, created_at, updated_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(campaign, fig_id) DO UPDATE SET
			paper_id=excluded.paper_id, figure_num=excluded.figure_num, archetype=excluded.archetype,
			panel_layout=excluded.panel_layout, visual_traits=excluded.visual_traits, what_works=excluded.what_works,
			linked_claim=excluded.linked_claim, source_url=excluded.source_url, license=excluded.license,
			sha256=excluded.sha256, updated_at=excluded.updated_at`,
			f.FigID, f.Campaign, f.PaperID, f.FigureNum, f.Archetype, f.PanelLayout, f.VisualTraits,
			f.WhatWorks, f.LinkedClaim, f.SourceURL, f.License, sha, now, now,
		); err != nil {
			return 0, err
		}
		stored++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return stored, nil
}

// UpsertSIM stores a root-cause-keyed CRSI Self-Improvement Memory rule (cammut.sim/1) and silently supersedes any prior active rule on the same rule_key.
func (s *Service) UpsertSIM(in SimEntry) (SimEntry, error) {
	in.RuleKey = strings.TrimSpace(in.RuleKey)
	in.Domain = strings.TrimSpace(in.Domain)
	in.RootCause = redact(strings.TrimSpace(in.RootCause))
	in.Directive = redact(strings.TrimSpace(in.Directive))
	in.EvidenceHash = strings.TrimSpace(in.EvidenceHash)

	if !ruleKeyRe.MatchString(in.RuleKey) {
		return SimEntry{}, bad("rule_key %q must match %s", in.RuleKey, ruleKeyRe)
	}
	if !campaignRe.MatchString(in.Domain) {
		return SimEntry{}, bad("domain %q must match %s", in.Domain, campaignRe)
	}
	if in.RootCause == "" || in.Directive == "" {
		return SimEntry{}, bad("root_cause and directive are required")
	}
	if !inUnit(in.Salience) || !inUnit(in.Validity) {
		return SimEntry{}, bad("salience and validity must lie in [0, 1]")
	}
	score := math.Round(in.Salience*in.Validity*1e4) / 1e4
	if score < 0.60 || in.Validity < 0.60 {
		return SimEntry{}, bad("cammut.sim/1 requires salience*validity >= 0.60 and validity >= 0.60 (got C=%.2f, V=%.2f)", score, in.Validity)
	}

	now := s.now()
	ts := now.Unix()
	newID := "sim_" + hashHex(in.RuleKey, in.Directive, fmt.Sprintf("%d", now.UnixNano()))[:20]

	tx, err := s.db.Begin()
	if err != nil {
		return SimEntry{}, err
	}
	defer tx.Rollback()

	var prevID string
	_ = tx.QueryRow(`SELECT id FROM lib_sim WHERE rule_key=? AND status='active'`, in.RuleKey).Scan(&prevID)
	if prevID != "" {
		if _, err := tx.Exec(`UPDATE lib_sim SET status='superseded', superseded_by=?, updated_at=? WHERE id=?`, newID, ts, prevID); err != nil {
			return SimEntry{}, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO lib_sim(
		id, rule_key, domain, root_cause, directive, evidence_hash, salience, validity, score,
		status, supersedes, superseded_by, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,'active',?,'',?,?)`,
		newID, in.RuleKey, in.Domain, in.RootCause, in.Directive, in.EvidenceHash,
		in.Salience, in.Validity, score, prevID, ts, ts,
	); err != nil {
		return SimEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return SimEntry{}, err
	}

	in.ID = newID
	in.Score = score
	in.Status = "active"
	in.Supersedes = prevID
	in.UpdatedAt = now.UTC().Format(time.RFC3339)
	return in, nil
}

func (s *Service) QuerySIM(domain, query string, includeSuperseded bool, limit int) ([]SimEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	conds := []string{"1=1"}
	var args []any
	if !includeSuperseded {
		conds = append(conds, "status='active'")
	}
	if d := strings.TrimSpace(domain); d != "" {
		conds = append(conds, "domain=?")
		args = append(args, d)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		conds = append(conds, "(lower(rule_key) LIKE ? OR lower(root_cause) LIKE ? OR lower(directive) LIKE ?)")
		args = append(args, like, like, like)
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT id, rule_key, domain, root_cause, directive, evidence_hash, salience, validity, score, status, supersedes, superseded_by, updated_at
		FROM lib_sim WHERE `+strings.Join(conds, " AND ")+` ORDER BY score DESC, updated_at DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SimEntry{}
	for rows.Next() {
		var e SimEntry
		var ts int64
		if err := rows.Scan(&e.ID, &e.RuleKey, &e.Domain, &e.RootCause, &e.Directive, &e.EvidenceHash, &e.Salience, &e.Validity, &e.Score, &e.Status, &e.Supersedes, &e.SupersededBy, &ts); err != nil {
			return nil, err
		}
		e.UpdatedAt = time.Unix(ts, 0).UTC().Format(time.RFC3339)
		out = append(out, e)
	}
	return out, rows.Err()
}

type SearchQuery struct {
	Campaign      string
	Concept       string
	Archetype     string
	Verdict       string
	Query         string
	MinPosteriorQ float64
	Limit         int
}

func ftsMatchExpr(q string) string {
	var toks []string
	for _, w := range regexp.MustCompile(`[A-Za-z0-9]{2,}`).FindAllString(q, 16) {
		toks = append(toks, `"`+strings.ToLower(w)+`"*`)
	}
	return strings.Join(toks, " OR ")
}

func (s *Service) ListCards(q SearchQuery) ([]Card, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 300 {
		limit = 300
	}
	conds := []string{"1=1"}
	var args []any
	if c := strings.TrimSpace(q.Campaign); c != "" {
		conds = append(conds, "c.campaign=?")
		args = append(args, c)
	}
	if c := strings.TrimSpace(q.Concept); c != "" {
		conds = append(conds, "c.concept=?")
		args = append(args, c)
	}
	if v := strings.TrimSpace(q.Verdict); v != "" {
		conds = append(conds, "c.verdict=?")
		args = append(args, v)
	}
	if q.MinPosteriorQ > 0 {
		conds = append(conds, "c.posterior_q>=?")
		args = append(args, q.MinPosteriorQ)
	}

	sqlStr := ""
	match := ftsMatchExpr(q.Query)
	if match != "" {
		sqlStr = `SELECT c.id, c.campaign, c.concept, c.title, c.year, c.venue, c.retraction_checked, c.full_text_read,
			c.claims_json, c.figures_json, c.additional_files_json, c.verdict, c.reason,
			c.h_to_m, c.m_to_r, c.r_to_fig_si, c.fraud_clean, c.reproducible, c.raw_log_odds, c.tree_score, c.posterior_q,
			c.sha256, c.updated_at
			FROM lib_cards_fts f JOIN lib_cards c ON c.seq = f.rowid
			WHERE lib_cards_fts MATCH ? AND ` + strings.Join(conds, " AND ") + `
			ORDER BY (c.posterior_q * 0.65 + (1.0 / (1.0 + abs(bm25(lib_cards_fts)))) * 0.35) DESC LIMIT ?`
		args = append([]any{match}, args...)
	} else {
		sqlStr = `SELECT c.id, c.campaign, c.concept, c.title, c.year, c.venue, c.retraction_checked, c.full_text_read,
			c.claims_json, c.figures_json, c.additional_files_json, c.verdict, c.reason,
			c.h_to_m, c.m_to_r, c.r_to_fig_si, c.fraud_clean, c.reproducible, c.raw_log_odds, c.tree_score, c.posterior_q,
			c.sha256, c.updated_at
			FROM lib_cards c WHERE ` + strings.Join(conds, " AND ") + `
			ORDER BY c.posterior_q DESC, c.updated_at DESC LIMIT ?`
	}
	args = append(args, limit)
	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Card{}
	for rows.Next() {
		var c Card
		var ft, fc int
		var claims, figs, add string
		var ts int64
		if err := rows.Scan(
			&c.ID, &c.Campaign, &c.Concept, &c.Title, &c.Year, &c.Venue, &c.RetractionCheck, &ft,
			&claims, &figs, &add, &c.Verdict, &c.Reason,
			&c.ChainTree.HToM, &c.ChainTree.MToR, &c.ChainTree.RToFigSI, &fc, &c.ChainTree.Reproducible,
			&c.RawLogOdds, &c.TreeScore, &c.PosteriorQ, &c.SHA256, &ts,
		); err != nil {
			return nil, err
		}
		c.FullTextRead = ft != 0
		fcCopy := fc
		c.ChainTree.FraudClean = &fcCopy
		c.Claims = json.RawMessage(claims)
		c.Figures = json.RawMessage(figs)
		c.AdditionalFiles = json.RawMessage(add)
		c.UpdatedAt = time.Unix(ts, 0).UTC().Format(time.RFC3339)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) ListFigures(q SearchQuery) ([]FigureRecord, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 350 {
		limit = 350
	}
	conds := []string{"1=1"}
	var args []any
	if c := strings.TrimSpace(q.Campaign); c != "" {
		conds = append(conds, "g.campaign=?")
		args = append(args, c)
	}
	if a := strings.TrimSpace(q.Archetype); a != "" {
		conds = append(conds, "g.archetype=?")
		args = append(args, a)
	}
	match := ftsMatchExpr(q.Query)
	sqlStr := ""
	if match != "" {
		sqlStr = `SELECT g.fig_id, g.campaign, g.paper_id, g.figure_num, g.archetype, g.panel_layout,
			g.visual_traits, g.what_works, g.linked_claim, g.source_url, g.license, g.sha256, g.updated_at
			FROM lib_figures_fts f JOIN lib_figures g ON g.seq = f.rowid
			WHERE lib_figures_fts MATCH ? AND ` + strings.Join(conds, " AND ") + `
			ORDER BY bm25(lib_figures_fts), g.updated_at DESC LIMIT ?`
		args = append([]any{match}, args...)
	} else {
		sqlStr = `SELECT g.fig_id, g.campaign, g.paper_id, g.figure_num, g.archetype, g.panel_layout,
			g.visual_traits, g.what_works, g.linked_claim, g.source_url, g.license, g.sha256, g.updated_at
			FROM lib_figures g WHERE ` + strings.Join(conds, " AND ") + `
			ORDER BY g.archetype, g.paper_id, g.figure_num LIMIT ?`
	}
	args = append(args, limit)
	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FigureRecord{}
	for rows.Next() {
		var g FigureRecord
		var ts int64
		if err := rows.Scan(&g.FigID, &g.Campaign, &g.PaperID, &g.FigureNum, &g.Archetype, &g.PanelLayout,
			&g.VisualTraits, &g.WhatWorks, &g.LinkedClaim, &g.SourceURL, &g.License, &g.SHA256, &ts); err != nil {
			return nil, err
		}
		g.UpdatedAt = time.Unix(ts, 0).UTC().Format(time.RFC3339)
		out = append(out, g)
	}
	return out, rows.Err()
}

type CampaignReport struct {
	Campaign        string         `json:"campaign"`
	TotalSources    int            `json:"total_sources"`
	TotalFigures    int            `json:"total_figures"`
	MinSourcesReq   int            `json:"min_sources_required"`
	MinPerConcept   int            `json:"min_per_concept"`
	MinPerArchetype int            `json:"min_per_archetype"`
	ConceptCounts   map[string]int `json:"concept_counts"`
	ArchetypeCounts map[string]int `json:"archetype_counts"`
	VerdictCounts   map[string]int `json:"verdict_counts"`
	MeanPosteriorQ  float64        `json:"mean_posterior_q"`
	Ready           bool           `json:"ready"`
	Missing         []string       `json:"missing"`
}

func (s *Service) CampaignStatus(campaign string, minSources, minPerConcept, minPerArch int) (CampaignReport, error) {
	campaign = strings.TrimSpace(campaign)
	if campaign == "" {
		campaign = "default"
	}
	if minSources <= 0 {
		minSources = 100
	}
	if minPerConcept <= 0 {
		minPerConcept = 15
	}
	if minPerArch <= 0 {
		minPerArch = 50
	}

	rep := CampaignReport{
		Campaign:        campaign,
		MinSourcesReq:   minSources,
		MinPerConcept:   minPerConcept,
		MinPerArchetype: minPerArch,
		ConceptCounts:   map[string]int{},
		ArchetypeCounts: map[string]int{},
		VerdictCounts:   map[string]int{},
		Missing:         []string{},
	}
	for _, a := range AllowedArchetypes {
		rep.ArchetypeCounts[a] = 0
	}

	rows, err := s.db.Query(`SELECT concept, verdict, posterior_q FROM lib_cards WHERE campaign=?`, campaign)
	if err != nil {
		return rep, err
	}
	var sumQ float64
	for rows.Next() {
		var c, v string
		var q float64
		if err := rows.Scan(&c, &v, &q); err != nil {
			rows.Close()
			return rep, err
		}
		rep.TotalSources++
		rep.ConceptCounts[c]++
		rep.VerdictCounts[v]++
		sumQ += q
	}
	rows.Close()
	if rep.TotalSources > 0 {
		rep.MeanPosteriorQ = math.Round((sumQ/float64(rep.TotalSources))*1e4) / 1e4
	}

	frows, err := s.db.Query(`SELECT archetype, count(*) FROM lib_figures WHERE campaign=? GROUP BY archetype`, campaign)
	if err != nil {
		return rep, err
	}
	for frows.Next() {
		var a string
		var n int
		if err := frows.Scan(&a, &n); err != nil {
			frows.Close()
			return rep, err
		}
		rep.ArchetypeCounts[a] = n
		rep.TotalFigures += n
	}
	frows.Close()

	if rep.TotalSources < minSources {
		rep.Missing = append(rep.Missing, fmt.Sprintf("total_sources %d < %d", rep.TotalSources, minSources))
	}
	if len(rep.ConceptCounts) == 0 {
		rep.Missing = append(rep.Missing, "no concepts recorded yet")
	}
	var concepts []string
	for c := range rep.ConceptCounts {
		concepts = append(concepts, c)
	}
	sort.Strings(concepts)
	for _, c := range concepts {
		if rep.ConceptCounts[c] < minPerConcept {
			rep.Missing = append(rep.Missing, fmt.Sprintf("concept %s has %d < %d studies", c, rep.ConceptCounts[c], minPerConcept))
		}
	}
	for _, a := range AllowedArchetypes {
		if rep.ArchetypeCounts[a] < minPerArch {
			rep.Missing = append(rep.Missing, fmt.Sprintf("archetype %s has %d < %d figures", a, rep.ArchetypeCounts[a], minPerArch))
		}
	}
	rep.Ready = len(rep.Missing) == 0
	return rep, nil
}
