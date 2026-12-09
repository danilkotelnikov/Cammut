package llm

import "context"

// Seed inserts the default providers, models and roles when they are absent. It never overwrites a row, and it never
// seeds a route whose endpoint has not been shown reachable (no TEI/embedder row): add those through the console.
func (r *Registry) Seed(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := r.now().Unix()
	for _, p := range []Provider{
		{ID: "gc", Label: "General Compute", Kind: "openai", BaseURL: "https://api.generalcompute.com/v1", SecretName: "GENERALCOMPUTE_API_KEY", Enabled: true, RPM: 60, MaxConcurrent: 4},
		{ID: "anthropic", Label: "Anthropic", Kind: "anthropic", Preset: "anthropic", BaseURL: "https://api.anthropic.com", SecretName: "ANTHROPIC_API_KEY", Enabled: false, RPM: 50, MaxConcurrent: 4},
	} {
		if err := p.Validate(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO llm_providers(id,label,kind,preset,base_url,secret_name,enabled,allow_private,rpm,max_concurrent,profile,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,'{}',?)`,
			p.ID, p.Label, p.Kind, p.Preset, p.BaseURL, p.SecretName, b2i(p.Enabled), b2i(p.AllowPrivate), p.RPM, p.MaxConcurrent, now); err != nil {
			return err
		}
	}
	// Prices stay unknown: the budget code reserves with a conservative ceiling until a person sets real prices.
	for _, m := range []string{"minimax-m2.7", "deepseek-v3.2"} {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO llm_models(provider_id,model_id,label,enabled,available,source) VALUES('gc',?,?,1,1,'seed')`, m, m); err != nil {
			return err
		}
	}
	type seedRole struct {
		name           string
		chain          string
		conc, rpm      int
		budget         int64
		defMax, maxOut int
	}
	const gc1 = `[{"Provider":"gc","Model":"minimax-m2.7"}]`
	for _, s := range []seedRole{
		{"scribe", `[{"Provider":"gc","Model":"minimax-m2.7"},{"Provider":"gc","Model":"deepseek-v3.2"}]`, 2, 30, 2_000_000, 2048, 8192},
		{"consolidator", gc1, 1, 20, 1_000_000, 4096, 8192},
		{"judge", gc1, 1, 20, 500_000, 2048, 4096},
		{"assistant", gc1, 1, 20, 1_000_000, 4096, 8192},
		{"cyber-cli", gc1, 4, 60, 1_000_000, 2048, 8192},
		{"cyber-triage", `[{"Provider":"gc","Model":"minimax-m2.7"},{"Provider":"gc","Model":"deepseek-v3.2"}]`, 4, 60, 2_000_000, 4096, 16384},
		{"cyber-audit", `[{"Provider":"gc","Model":"deepseek-v3.2"},{"Provider":"gc","Model":"minimax-m2.7"}]`, 4, 40, 5_000_000, 8192, 32768},
		{"cyber-judge-g3a", `[{"Provider":"gc","Model":"deepseek-v3.2"}]`, 2, 30, 3_000_000, 8192, 32768},
		{"cyber-judge-g3b", `[{"Provider":"gc","Model":"deepseek-v3.2"}]`, 2, 30, 3_000_000, 8192, 32768},
		{"cyber-judge", `[{"Provider":"gc","Model":"deepseek-v3.2"}]`, 2, 30, 3_000_000, 8192, 32768},
		{"hindsight-retain", gc1, 2, 60, 3_000_000, 8192, 16384},
		{"hindsight-reflect", gc1, 2, 30, 2_000_000, 8192, 16384},
		{"hindsight-consolidate", gc1, 1, 30, 2_000_000, 8192, 16384},
		{"direct", `[]`, 2, 30, 1_000_000, 4096, 8192}, // the cap for calls that name a model instead of a role
	} {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO llm_roles(role,chain,max_concurrent,rpm,daily_budget_micro,default_max_tokens,max_output_tokens,replay,updated_at) VALUES(?,?,?,?,?,?,?,0,?)`,
			s.name, s.chain, s.conc, s.rpm, s.budget, s.defMax, s.maxOut, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.bump()
	return nil
}
