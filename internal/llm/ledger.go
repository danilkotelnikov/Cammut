package llm

import (
	"database/sql"
	"errors"
	"time"
)

// ErrBudget: the role's daily budget cannot cover another call.
var ErrBudget = errors.New("daily budget of this role is used up")

// ErrAccounting: spend could not be recorded, so a budgeted call is refused rather than run unmetered.
var ErrAccounting = errors.New("spend accounting is unavailable")

// When a model has no price the budget still has to mean something, so reservations use these ceilings
// (micro-USD per million tokens). The committed amount is then an estimate, flagged by a NULL cost in the usage row.
const (
	UnknownPriceIn  int64 = 10_000_000
	UnknownPriceOut int64 = 40_000_000
)

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

func priceOf(m Model) (in, out int64, known bool) {
	if m.PriceKnown {
		return m.PriceInMicro, m.PriceOutMicro, true
	}
	return UnknownPriceIn, UnknownPriceOut, false
}

// ReserveFor is the most a call can cost: its estimated input plus the full output allowance.
func ReserveFor(m Model, inEst, maxOut int) int64 {
	pin, pout, _ := priceOf(m)
	return ceilDiv(int64(inEst)*pin, 1_000_000) + ceilDiv(int64(maxOut)*pout, 1_000_000)
}

// CostOf is the real cost; known is false when the price or the usage is unknown.
func CostOf(m Model, u Usage) (cost int64, known bool) {
	if !m.PriceKnown || !u.Known {
		return 0, false
	}
	return ceilDiv(int64(u.Prompt)*m.PriceInMicro, 1_000_000) + ceilDiv(int64(u.Completion)*m.PriceOutMicro, 1_000_000), true
}

// ChargeOf is what is committed against the budget: the real cost when known, the ceiling-price estimate when only
// the price is unknown, and the whole reservation when the usage is unknown.
func ChargeOf(m Model, u Usage, reserved int64) int64 {
	if !u.Known {
		return reserved
	}
	if c, ok := CostOf(m, u); ok {
		return c
	}
	pin, pout, _ := priceOf(m)
	return ceilDiv(int64(u.Prompt)*pin, 1_000_000) + ceilDiv(int64(u.Completion)*pout, 1_000_000)
}

// Ledger reserves and settles spend per role and UTC day in the database, atomically, before a call is dispatched.
type Ledger struct {
	db  *sql.DB
	now func() time.Time
}

func NewLedger(db *sql.DB, now func() time.Time) *Ledger {
	if now == nil {
		now = time.Now
	}
	return &Ledger{db: db, now: now}
}

// Reservation is an amount held against one role-day.
type Reservation struct {
	Role, Day string
	Amount    int64
	held      bool
}

func (l *Ledger) day() string { return l.now().UTC().Format("2006-01-02") }

// Reserve holds amount against the role's budget. budget 0 means no cap: nothing is held, the spend is only recorded
// at settlement. The check and the hold are one SQL statement, so concurrent callers cannot overspend.
func (l *Ledger) Reserve(role string, amount, budget int64) (Reservation, error) {
	r := Reservation{Role: role, Day: l.day(), Amount: amount}
	if budget <= 0 {
		return r, nil
	}
	if _, err := l.db.Exec(`INSERT OR IGNORE INTO llm_spend(role,day) VALUES(?,?)`, role, r.Day); err != nil {
		return r, ErrAccounting
	}
	res, err := l.db.Exec(`UPDATE llm_spend SET reserved_micro = reserved_micro + ? WHERE role=? AND day=? AND committed_micro + reserved_micro + ? <= ?`,
		amount, role, r.Day, amount, budget)
	if err != nil {
		return r, ErrAccounting
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return r, ErrBudget
	}
	r.held = true
	return r, nil
}

// Settle releases the hold and commits charge. For an indeterminate call the caller passes the whole reservation.
func (l *Ledger) Settle(r Reservation, charge int64) error {
	if charge < 0 {
		charge = 0
	}
	if r.held {
		_, err := l.db.Exec(`UPDATE llm_spend SET reserved_micro = reserved_micro - ?, committed_micro = committed_micro + ? WHERE role=? AND day=?`,
			r.Amount, charge, r.Role, r.Day)
		return err
	}
	_, err := l.db.Exec(`INSERT INTO llm_spend(role,day,committed_micro) VALUES(?,?,?) ON CONFLICT(role,day) DO UPDATE SET committed_micro = committed_micro + excluded.committed_micro`,
		r.Role, r.Day, charge)
	return err
}

// Release gives a hold back without charging (the request demonstrably never left).
func (l *Ledger) Release(r Reservation) error { return l.Settle(r, 0) }

// RecoverStale runs at startup: holds left by a crashed process are charged in full, the conservative reading.
func (l *Ledger) RecoverStale() error {
	_, err := l.db.Exec(`UPDATE llm_spend SET committed_micro = committed_micro + reserved_micro, reserved_micro = 0 WHERE reserved_micro <> 0`)
	return err
}

// Spent returns today's committed and held amounts.
func (l *Ledger) Spent(role string) (committed, reserved int64, err error) {
	err = l.db.QueryRow(`SELECT committed_micro, reserved_micro FROM llm_spend WHERE role=? AND day=?`, role, l.day()).Scan(&committed, &reserved)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return
}
