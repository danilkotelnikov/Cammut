package library

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

type CalibrationStats struct {
	Samples         int     `json:"samples"`
	PlattA          float64 `json:"platt_a"`
	PlattB          float64 `json:"platt_b"`
	BrierScore      float64 `json:"brier_score"`
	BrierSkillScore float64 `json:"brier_skill_score"`
	Calibrated      bool    `json:"calibrated"`
}

type plattRow struct {
	seq        int64
	id         string
	fraudClean int
	logOdds    float64
	label      float64
}

func fitPlattFold(rows []plattRow) (a, b float64) {
	if len(rows) < 4 {
		return 1.0, 0.0
	}
	pos, neg := 0, 0
	for _, r := range rows {
		if r.label >= 0.5 {
			pos++
		} else {
			neg++
		}
	}
	// Single-class fold guard (Codex review control #8): keep identity calibration rather than diverging.
	if pos == 0 || neg == 0 {
		return 1.0, 0.0
	}
	a, b = 1.0, 0.0
	const reg = 1e-2
	for iter := 0; iter < 35; iter++ {
		var ga, gb, haa, hab, hbb float64
		for _, r := range rows {
			p := sigmoid(a*r.logOdds + b)
			diff := p - r.label
			w := p * (1.0 - p)
			ga += diff * r.logOdds
			gb += diff
			haa += w * r.logOdds * r.logOdds
			hab += w * r.logOdds
			hbb += w
		}
		ga += reg * (a - 1.0)
		gb += reg * b
		haa += reg
		hbb += reg
		det := haa*hbb - hab*hab
		if math.Abs(det) < 1e-12 {
			break
		}
		da := (hbb*ga - hab*gb) / det
		db := (haa*gb - hab*ga) / det
		a -= da
		b -= db
		if math.Abs(da)+math.Abs(db) < 1e-6 {
			break
		}
	}
	if a < 0.1 {
		a = 0.1 // preserve monotonicity on log-odds
	}
	if a > 6.0 {
		a = 6.0
	}
	if b < -6.0 {
		b = -6.0
	}
	if b > 6.0 {
		b = 6.0
	}
	return a, b
}

func foldGroupKey(id string) string {
	base := strings.ToLower(strings.TrimSpace(id))
	if idx := strings.IndexByte(base, '#'); idx > 0 {
		base = base[:idx]
	}
	return base
}

// RecalibrateCampaign runs 2-fold grouped out-of-fold Platt scaling across non-fraudulent cards in a campaign,
// keeping fraud_clean == 0 pinned to exact 0.0 posterior_q.
func (s *Service) RecalibrateCampaign(campaign string) (CalibrationStats, error) {
	rows, err := s.db.Query(`SELECT seq, id, verdict, fraud_clean, raw_log_odds, tree_score FROM lib_cards WHERE campaign=? ORDER BY seq`, campaign)
	if err != nil {
		return CalibrationStats{}, err
	}
	var all []plattRow
	for rows.Next() {
		var r plattRow
		var verdict string
		var ts float64
		if err := rows.Scan(&r.seq, &r.id, &verdict, &r.fraudClean, &r.logOdds, &ts); err != nil {
			rows.Close()
			return CalibrationStats{}, err
		}
		if r.fraudClean == 1 && (verdict == "rely" || verdict == "use-with-conditions") {
			if verdict == "rely" {
				r.label = 1.0
			} else {
				r.label = 0.75
			}
		} else {
			r.label = 0.0
		}
		all = append(all, r)
	}
	rows.Close()

	if len(all) == 0 {
		return CalibrationStats{}, nil
	}

	// Deterministic balanced 2-fold split grouped by base paper identifier and stratified by class label.
	var posGroups, negGroups []string
	seenGrp := map[string]bool{}
	grpLabel := map[string]float64{}
	for _, r := range all {
		if r.fraudClean == 0 {
			continue
		}
		gk := foldGroupKey(r.id)
		if !seenGrp[gk] {
			seenGrp[gk] = true
			grpLabel[gk] = r.label
		}
	}
	for gk, lbl := range grpLabel {
		if lbl >= 0.5 {
			posGroups = append(posGroups, gk)
		} else {
			negGroups = append(negGroups, gk)
		}
	}
	sort.Strings(posGroups)
	sort.Strings(negGroups)
	foldAssign := map[string]int{}
	for i, gk := range posGroups {
		foldAssign[gk] = i % 2
	}
	for i, gk := range negGroups {
		foldAssign[gk] = i % 2
	}

	var fold0, fold1 []plattRow
	for _, r := range all {
		if r.fraudClean == 0 {
			continue
		}
		if foldAssign[foldGroupKey(r.id)] == 0 {
			fold0 = append(fold0, r)
		} else {
			fold1 = append(fold1, r)
		}
	}

	a0, b0 := 1.0, 0.0
	a1, b1 := 1.0, 0.0
	calibrated := false
	if len(fold0) >= 4 && len(fold1) >= 4 {
		a0, b0 = fitPlattFold(fold0) // predicts fold1
		a1, b1 = fitPlattFold(fold1) // predicts fold0
		calibrated = true
	}

	posteriors := make(map[int64]float64, len(all))
	var brierSum, meanY float64
	for _, r := range all {
		meanY += r.label
	}
	meanY /= float64(len(all))
	var refSum float64

	for _, r := range all {
		var q float64
		if r.fraudClean == 0 {
			q = 0.0
		} else if calibrated {
			if foldAssign[foldGroupKey(r.id)] == 0 {
				q = sigmoid(a1*r.logOdds + b1)
			} else {
				q = sigmoid(a0*r.logOdds + b0)
			}
		} else {
			q = sigmoid(r.logOdds)
		}
		q = math.Round(q*1e6) / 1e6
		posteriors[r.seq] = q
		d := q - r.label
		brierSum += d * d
		rd := meanY - r.label
		refSum += rd * rd
	}

	tx, err := s.db.Begin()
	if err != nil {
		return CalibrationStats{}, err
	}
	defer tx.Rollback()
	for seq, q := range posteriors {
		if _, err := tx.Exec(`UPDATE lib_cards SET posterior_q=? WHERE seq=?`, q, seq); err != nil {
			return CalibrationStats{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return CalibrationStats{}, err
	}

	brier := brierSum / float64(len(all))
	bss := 0.0
	if refSum > 1e-12 {
		bss = 1.0 - (brierSum / refSum)
	}
	return CalibrationStats{
		Samples:         len(all),
		PlattA:          math.Round(((a0+a1)/2.0)*1e4) / 1e4,
		PlattB:          math.Round(((b0+b1)/2.0)*1e4) / 1e4,
		BrierScore:      math.Round(brier*1e4) / 1e4,
		BrierSkillScore: math.Round(bss*1e4) / 1e4,
		Calibrated:      calibrated,
	}, nil
}

type RankedCard struct {
	Card
	NeuralRelevance float64 `json:"neural_relevance"`
	CombinedScore   float64 `json:"combined_score"`
	RerankerEngine  string  `json:"reranker_engine"`
}

type RerankResponse struct {
	Query          string           `json:"query"`
	Campaign       string           `json:"campaign"`
	RerankerEngine string           `json:"reranker_engine"`
	Calibration    CalibrationStats `json:"calibration"`
	Items          []RankedCard     `json:"items"`
	JudgeSynthesis string           `json:"judge_synthesis,omitempty"`
}

func lexicalRelevance(query, doc string) float64 {
	tokRe := regexp.MustCompile(`[a-z0-9]{2,}`)
	qToks := tokRe.FindAllString(strings.ToLower(query), 32)
	if len(qToks) == 0 {
		return 0.5
	}
	dSet := map[string]bool{}
	for _, t := range tokRe.FindAllString(strings.ToLower(doc), 512) {
		dSet[t] = true
	}
	hits := 0
	for _, t := range qToks {
		if dSet[t] {
			hits++
		}
	}
	return float64(hits) / float64(len(qToks))
}

func (s *Service) callONNXReranker(query string, docs []string) ([]float64, bool) {
	if len(docs) == 0 {
		return nil, true
	}
	if len(docs) > 256 {
		docs = docs[:256]
	}
	payload, _ := json.Marshal(map[string]any{
		"query":      query,
		"texts":      docs,
		"raw_scores": false,
	})
	resp, err := s.http.Post(s.rerankerURL+"/rerank", "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, false
	}
	var items []struct {
		Index int     `json:"index"`
		Score float64 `json:"score"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil || len(items) != len(docs) {
		return nil, false
	}
	scores := make([]float64, len(docs))
	for _, it := range items {
		if it.Index >= 0 && it.Index < len(docs) {
			scores[it.Index] = it.Score
		}
	}
	return scores, true
}

// Rerank pairs Cammuteur-R1 ONNX cross-encoder scores (with deterministic lexical fallback) and zero-authority-bias
// tree-decision posteriors. FraudClean == 0 is gated to 0.0 in every mode.
func (s *Service) Rerank(query, campaign, concept string, limit int, withLLMJudge bool) (RerankResponse, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return RerankResponse{}, bad("query is required")
	}
	if campaign == "" {
		campaign = "default"
	}
	if limit <= 0 {
		limit = 15
	}
	if limit > 100 {
		limit = 100
	}

	// Fetch candidate pool outside any write transaction.
	cands, err := s.ListCards(SearchQuery{Campaign: campaign, Concept: concept, Limit: 256})
	if err != nil {
		return RerankResponse{}, err
	}
	cal, _ := s.RecalibrateCampaign(campaign)
	if len(cands) == 0 {
		return RerankResponse{Query: query, Campaign: campaign, RerankerEngine: "empty", Calibration: cal, Items: []RankedCard{}}, nil
	}
	// Reload refreshed posteriors after calibration.
	cands, err = s.ListCards(SearchQuery{Campaign: campaign, Concept: concept, Limit: 256})
	if err != nil {
		return RerankResponse{}, err
	}

	docs := make([]string, len(cands))
	for i, c := range cands {
		docs[i] = fmt.Sprintf("%s | %s | %s | %s", c.Title, c.Concept, string(c.Claims), c.Reason)
	}

	scores, ok := s.callONNXReranker(query, docs)
	engine := "cammuteur-r1-onnx"
	if !ok {
		engine = "lexical-tree-fallback"
		scores = make([]float64, len(cands))
		for i := range cands {
			scores[i] = lexicalRelevance(query, docs[i])
		}
	}

	ranked := make([]RankedCard, len(cands))
	for i, c := range cands {
		rel := math.Round(scores[i]*1e6) / 1e6
		comb := 0.0
		// Hard fraud zero gate applies identically on ONNX and fallback paths.
		if c.ChainTree.FraudClean != nil && *c.ChainTree.FraudClean == 1 {
			comb = math.Round((0.55*c.PosteriorQ+0.45*rel)*1e6) / 1e6
		}
		ranked[i] = RankedCard{
			Card:            c,
			NeuralRelevance: rel,
			CombinedScore:   comb,
			RerankerEngine:  engine,
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].CombinedScore != ranked[j].CombinedScore {
			return ranked[i].CombinedScore > ranked[j].CombinedScore
		}
		return ranked[i].ID < ranked[j].ID
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}

	out := RerankResponse{
		Query:          query,
		Campaign:       campaign,
		RerankerEngine: engine,
		Calibration:    cal,
		Items:          ranked,
	}
	if withLLMJudge && s.judge != nil && len(ranked) > 0 {
		topN := ranked
		if len(topN) > 8 {
			topN = topN[:8]
		}
		if syn, jerr := s.judge(query, topN); jerr == nil && syn != "" {
			out.JudgeSynthesis = redact(syn)
		}
	}
	return out, nil
}

type StatusSummary struct {
	TotalCards     int      `json:"total_cards"`
	TotalFigures   int      `json:"total_figures"`
	ActiveSIMRules int      `json:"active_sim_rules"`
	Campaigns      []string `json:"campaigns"`
	RerankerOnline bool     `json:"reranker_online"`
	RerankerModel  string   `json:"reranker_model"`
	TEIOnline      bool     `json:"tei_online"`
	TEIModel       string   `json:"tei_model"`
}

func (s *Service) Status() (StatusSummary, error) {
	var st StatusSummary
	st.Campaigns = []string{}
	_ = s.db.QueryRow(`SELECT count(*) FROM lib_cards`).Scan(&st.TotalCards)
	_ = s.db.QueryRow(`SELECT count(*) FROM lib_figures`).Scan(&st.TotalFigures)
	_ = s.db.QueryRow(`SELECT count(*) FROM lib_sim WHERE status='active'`).Scan(&st.ActiveSIMRules)

	rows, err := s.db.Query(`SELECT DISTINCT campaign FROM (SELECT campaign FROM lib_cards UNION SELECT campaign FROM lib_figures) ORDER BY campaign`)
	if err == nil {
		for rows.Next() {
			var c string
			if rows.Scan(&c) == nil && c != "" {
				st.Campaigns = append(st.Campaigns, c)
			}
		}
		rows.Close()
	}

	if resp, err := s.http.Get(s.rerankerURL + "/info"); err == nil {
		var info struct {
			ModelID string `json:"model_id"`
			Version string `json:"version"`
		}
		if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&info) == nil {
			st.RerankerOnline = true
			st.RerankerModel = strings.TrimSpace(info.Version + " (" + info.ModelID + ")")
		}
		resp.Body.Close()
	}
	if resp, err := s.http.Get(s.teiURL + "/info"); err == nil {
		var info struct {
			ModelID string `json:"model_id"`
		}
		if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&info) == nil {
			st.TEIOnline = true
			st.TEIModel = info.ModelID
		}
		resp.Body.Close()
	}
	return st, nil
}
