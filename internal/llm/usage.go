package llm

import (
	"database/sql"
	"time"
)

// UsageRow is one attempt. Counts and names only: never a prompt, an answer or a key. Nil token counts and a nil
// cost mean "the provider reported nothing" / "price unknown", which is not the same as zero.
type UsageRow struct {
	ID                             int64
	TS                             time.Time
	RequestID                      string
	Attempt                        int
	RouteRev                       uint64
	Role, Provider, Model          string
	TokenID                        int64
	Caller                         string
	PromptTokens, CompletionTokens *int
	UsageStatus                    string // complete | missing
	CostMicro                      *int64
	ReservedMicro                  int64
	Outcome                        string // ok | error | indeterminate
	OK                             bool
	MS                             int64
	ErrKind                        string
	Translated                     bool
}

func nilInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func nilInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// AddUsage stores one row.
func (r *Registry) AddUsage(u UsageRow) error {
	var tok any
	if u.TokenID != 0 {
		tok = u.TokenID
	}
	if u.UsageStatus == "" {
		u.UsageStatus = "complete"
	}
	if u.Outcome == "" {
		u.Outcome = "ok"
	}
	_, err := r.db.Exec(`INSERT INTO llm_usage(ts,request_id,attempt,route_rev,role,provider_id,model_id,token_id,caller,prompt_tokens,completion_tokens,usage_status,cost_micro,reserved_micro,outcome,ok,ms,err_kind,translated)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.TS.Unix(), u.RequestID, u.Attempt, u.RouteRev, u.Role, u.Provider, u.Model, tok, u.Caller, nilInt(u.PromptTokens), nilInt(u.CompletionTokens),
		u.UsageStatus, nilInt64(u.CostMicro), u.ReservedMicro, u.Outcome, b2i(u.OK), u.MS, u.ErrKind, b2i(u.Translated))
	return err
}

// UsageTotals is one role's counters over a period.
type UsageTotals struct {
	Calls, OK, TokensIn, TokensOut, Unknown int64
	CostMicro                               int64
}

// UsageSummary groups rows since a time by role. Unknown counts rows with no token report (their cost is not in CostMicro).
func (r *Registry) UsageSummary(since time.Time) (map[string]UsageTotals, error) {
	rows, err := r.db.Query(`SELECT role, COUNT(*), COALESCE(SUM(ok),0), COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0),
 COALESCE(SUM(CASE WHEN prompt_tokens IS NULL THEN 1 ELSE 0 END),0), COALESCE(SUM(cost_micro),0)
 FROM llm_usage WHERE ts >= ? GROUP BY role`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]UsageTotals{}
	for rows.Next() {
		var role string
		var t UsageTotals
		if err := rows.Scan(&role, &t.Calls, &t.OK, &t.TokensIn, &t.TokensOut, &t.Unknown, &t.CostMicro); err != nil {
			return nil, err
		}
		out[role] = t
	}
	return out, rows.Err()
}

// UsageRows lists the newest rows (id descending), optionally for one role.
func (r *Registry) UsageRows(role string, limit int) ([]UsageRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT id,ts,request_id,attempt,route_rev,role,provider_id,model_id,COALESCE(token_id,0),caller,prompt_tokens,completion_tokens,usage_status,cost_micro,reserved_micro,outcome,ok,ms,err_kind,translated FROM llm_usage`
	args := []any{}
	if role != "" {
		q += ` WHERE role=?`
		args = append(args, role)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var u UsageRow
		var ts int64
		var pt, ct sql.NullInt64
		var cost sql.NullInt64
		var ok, tr int
		if err := rows.Scan(&u.ID, &ts, &u.RequestID, &u.Attempt, &u.RouteRev, &u.Role, &u.Provider, &u.Model, &u.TokenID, &u.Caller, &pt, &ct, &u.UsageStatus, &cost, &u.ReservedMicro, &u.Outcome, &ok, &u.MS, &u.ErrKind, &tr); err != nil {
			return nil, err
		}
		u.TS, u.OK, u.Translated = time.Unix(ts, 0), ok != 0, tr != 0
		if pt.Valid {
			v := int(pt.Int64)
			u.PromptTokens = &v
		}
		if ct.Valid {
			v := int(ct.Int64)
			u.CompletionTokens = &v
		}
		if cost.Valid {
			u.CostMicro = &cost.Int64
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// DB exposes the handle the ledger shares with the registry.
func (r *Registry) DB() *sql.DB { return r.db }
