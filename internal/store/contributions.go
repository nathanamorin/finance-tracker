package store

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nathanamorin/finance-tracker/internal/ingest"
)

// Contribution source IDs. The order of ContributionSources is fixed so
// each source keeps its chart color.
const (
	SrcBankTransfer = "bank_transfer"
	SrcPayroll      = "payroll"
	SrcCheckWire    = "check_wire"
	SrcTransferIn   = "transfer_in"
	SrcOtherDeposit = "other_deposit"
	SrcPlanSummary  = "plan_summary"
	SrcVestedRSU    = "vested_rsu"
	SrcWithdrawal   = "withdrawal"
)

// ContributionSource describes one kind of money movement.
type ContributionSource struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// CountsInNet is true for sources included in "net contributions"
	// elsewhere (the ledger's external flows).
	CountsInNet bool   `json:"counts_in_net"`
	Outflow     bool   `json:"outflow"`
	Note        string `json:"note"`
}

// ContributionSources lists every source in display (and color) order.
var ContributionSources = []ContributionSource{
	{SrcBankTransfer, "Bank transfers", true, false, "Electronic bank transfers (ACH/EFT) into an account."},
	{SrcPayroll, "Payroll & employer", true, false, "Payroll deductions and employer contributions recorded as transactions."},
	{SrcCheckWire, "Checks & wires", true, false, "Deposits by check or wire."},
	{SrcTransferIn, "Transfers & rollovers in", true, false, "Money moved in from another institution or account. Transfers of shares with no cash amount aren't counted."},
	{SrcOtherDeposit, "Other deposits", true, false, "Contributions whose method the source doesn't say."},
	{SrcPlanSummary, "401(k) contributions", false, false, "Derived from 401(k) fund summaries' \"Other Activity\": your contributions and employer match, net of fees and transfers. Not part of net contributions elsewhere, because those downloads cover overlapping periods."},
	{SrcVestedRSU, "Vested RSUs", false, false, "Value of employer stock as it vests (pre-tax, as reported, or at the nearest known price). Compensation rather than money you put in, so not part of net contributions elsewhere."},
	{SrcWithdrawal, "Withdrawals & transfers out", true, true, "Money taken out: withdrawals, distributions and transfers to other institutions."},
}

// ContributionEvent is one movement of money into (positive) or out of
// (negative) an account.
type ContributionEvent struct {
	Date        string  `json:"date"`
	AccountID   int64   `json:"account_id"`
	AccountName string  `json:"account_name"`
	AccountType string  `json:"account_type"`
	Source      string  `json:"source"`
	Amount      float64 `json:"amount"`
	Description string  `json:"description"`
	// Kind is where the event comes from: "transaction", "plan_summary"
	// (derived from 401(k) period summaries) or "equity_vest".
	Kind          string  `json:"kind"`
	TransactionID *int64  `json:"transaction_id,omitempty"`
	PeriodStart   *string `json:"period_start,omitempty"` // plan_summary: the span this amount covers
	CountsInNet   bool    `json:"counts_in_net"`
}

// Contributions is every contribution event, oldest first.
type Contributions struct {
	Sources []ContributionSource `json:"sources"`
	Events  []ContributionEvent  `json:"events"`
	// Notes explain data that couldn't be used.
	Notes []string `json:"notes"`
}

var (
	reCheckWire = regexp.MustCompile(`\bcheck\b|\bcheque\b|\bwire\b`)
	rePayroll   = regexp.MustCompile(`payroll|employer|\bmatch|salary|deferral|paycheck`)
	reBank      = regexp.MustCompile(`electronic bank|bank transfer|\bach\b|\beft\b|electronic funds|direct deposit|from bank|linked bank`)
	reRollover  = regexp.MustCompile(`rollover|roll over`)
)

// contributionSource classifies a ledger flow from its type and labels.
func contributionSource(t ingest.TxType, sourceType, desc string) string {
	if t == ingest.TxWithdrawal || t == ingest.TxTransferOut {
		return SrcWithdrawal
	}
	text := strings.ToLower(sourceType + " " + desc)
	switch {
	case reRollover.MatchString(text) || t == ingest.TxTransferIn:
		return SrcTransferIn
	case rePayroll.MatchString(text):
		return SrcPayroll
	case reCheckWire.MatchString(text):
		return SrcCheckWire
	case reBank.MatchString(text):
		return SrcBankTransfer
	}
	return SrcOtherDeposit
}

// Contributions gathers contribution events from the ledger, 401(k)
// period summaries and vested equity. accountID 0 means all accounts.
// Ledger events cover the same transactions as Summary's net
// contributions (closed accounts included), so the two agree.
func (s *Store) Contributions(ctx context.Context, accountID int64) (*Contributions, error) {
	out := &Contributions{Sources: ContributionSources, Events: []ContributionEvent{}, Notes: []string{}}
	acct, args := "", []any{}
	if accountID > 0 {
		acct, args = " AND a.id = ?", []any{accountID}
	}

	if err := s.ledgerContributions(ctx, out, acct, args); err != nil {
		return nil, err
	}
	if err := s.planContributions(ctx, out, acct, args); err != nil {
		return nil, err
	}
	if err := s.vestContributions(ctx, out, acct, args); err != nil {
		return nil, err
	}
	sort.SliceStable(out.Events, func(i, j int) bool { return out.Events[i].Date < out.Events[j].Date })
	return out, nil
}

func (s *Store) ledgerContributions(ctx context.Context, out *Contributions, acct string, args []any) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.trade_date, a.id, a.name, a.account_type, t.type, t.source_type, t.description, t.amount_cents
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE t.type IN (`+typeList(ingest.ExternalFlowTypes)+`) AND t.amount_cents <> 0`+acct+`
		ORDER BY t.trade_date, t.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e ContributionEvent
		var id, cents int64
		var typ string
		var srcType string
		if err := rows.Scan(&id, &e.Date, &e.AccountID, &e.AccountName, &e.AccountType, &typ, &srcType, &e.Description, &cents); err != nil {
			return err
		}
		e.TransactionID = &id
		e.Kind, e.CountsInNet = "transaction", true
		e.Amount = ingest.Cents(cents).Dollars()
		e.Source = contributionSource(ingest.TxType(typ), srcType, e.Description)
		if e.Description == "" {
			e.Description = srcType
		}
		out.Events = append(out.Events, e)
	}
	return rows.Err()
}

type planPeriod struct {
	start, end string
	other      int64
}

// planContributions turns 401(k) period summaries into dated amounts.
// Successive downloads overlap (Jan 1–Mar 31, then Jan 1–Jun 30), so
// periods that share a start date are differenced: the second contributes
// only what was added after the first one ended. A period that starts
// inside one already counted, on a different start date, can't be split
// and is skipped (and noted).
func (s *Store) planContributions(ctx context.Context, out *Contributions, acct string, args []any) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, a.name, a.account_type, p.period_start, p.period_end, sum(p.other_activity_cents)
		FROM period_performance p JOIN accounts a ON a.id = p.account_id
		WHERE 1=1`+acct+`
		GROUP BY a.id, p.period_start, p.period_end
		ORDER BY a.id, p.period_start, p.period_end`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type acctInfo struct{ name, typ string }
	accts := map[int64]acctInfo{}
	periods := map[int64][]planPeriod{}
	var order []int64
	for rows.Next() {
		var id int64
		var ai acctInfo
		var p planPeriod
		if err := rows.Scan(&id, &ai.name, &ai.typ, &p.start, &p.end, &p.other); err != nil {
			return err
		}
		if _, ok := accts[id]; !ok {
			order = append(order, id)
		}
		accts[id] = ai
		periods[id] = append(periods[id], p)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, id := range order {
		ai := accts[id]
		amounts, skipped := planIncrements(periods[id])
		for _, a := range amounts {
			if a.other == 0 {
				continue
			}
			start := a.start
			out.Events = append(out.Events, ContributionEvent{
				Date: a.end, AccountID: id, AccountName: ai.name, AccountType: ai.typ,
				Source: SrcPlanSummary, Kind: "plan_summary", Amount: ingest.Cents(a.other).Dollars(),
				Description: fmt.Sprintf("Other activity %s to %s (contributions and match, net of fees)", a.start, a.end),
				PeriodStart: &start,
			})
		}
		if skipped > 0 {
			out.Notes = append(out.Notes, fmt.Sprintf(
				"%s: %d fund summary period(s) overlap an earlier one with a different start date, so they couldn't be split and were left out.", ai.name, skipped))
		}
	}
	return nil
}

// planIncrements returns non-overlapping amounts (start, end, amount) from
// periods sorted by start then end, and how many periods were skipped.
func planIncrements(ps []planPeriod) (out []planPeriod, skipped int) {
	covered := "" // last date already counted
	for i := 0; i < len(ps); {
		j := i
		for j < len(ps) && ps[j].start == ps[i].start {
			j++
		}
		group := ps[i:j] // same start, ascending end
		i = j

		prevEnd, prevOther, ok := "", int64(0), true
		if covered != "" && group[0].start <= covered {
			// Overlaps what's counted: difference against the longest
			// period in this group that ends by `covered`.
			ok = false
			for _, p := range group {
				if p.end <= covered {
					prevEnd, prevOther, ok = p.end, p.other, true
				}
			}
		}
		for _, p := range group {
			if covered != "" && p.end <= covered {
				continue
			}
			if !ok {
				skipped++
				continue
			}
			start := p.start
			if prevEnd != "" {
				start = nextDay(prevEnd)
			}
			out = append(out, planPeriod{start: start, end: p.end, other: p.other - prevOther})
			prevEnd, prevOther = p.end, p.other
			covered = p.end
		}
	}
	return out, skipped
}

func nextDay(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d
	}
	return t.AddDate(0, 0, 1).Format("2006-01-02")
}

// vestContributions adds vested RSU tranches up to today.
func (s *Store) vestContributions(ctx context.Context, out *Contributions, acct string, args []any) error {
	today := time.Now().In(s.loc).Format("2006-01-02")
	rows, err := s.db.QueryContext(ctx, `
		SELECT v.vest_date, a.id, a.name, a.account_type, COALESCE(sec.symbol, sec.name), g.grant_number,
			v.vested_qty, v.released_amount_cents,
			(SELECT price FROM prices WHERE security_id = g.security_id AND date <= v.vest_date ORDER BY date DESC LIMIT 1),
			(SELECT price FROM prices WHERE security_id = g.security_id AND date > v.vest_date ORDER BY date LIMIT 1)
		FROM equity_vests v
		JOIN equity_grants g ON g.id = v.grant_id
		JOIN accounts a ON a.id = g.account_id
		JOIN securities sec ON sec.id = g.security_id
		WHERE v.vested_qty > 0 AND v.vest_date <= ?`+acct+`
		ORDER BY v.vest_date`, append([]any{today}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	unpriced := 0
	for rows.Next() {
		var e ContributionEvent
		var sym, grant string
		var qty float64
		var released int64
		var before, after *float64
		if err := rows.Scan(&e.Date, &e.AccountID, &e.AccountName, &e.AccountType, &sym, &grant, &qty, &released, &before, &after); err != nil {
			return err
		}
		basis := "as reported"
		switch {
		case released > 0:
			e.Amount = ingest.Cents(released).Dollars()
		case before != nil:
			e.Amount, basis = math.Round(qty**before*100)/100, "at the last known price"
		case after != nil:
			e.Amount, basis = math.Round(qty**after*100)/100, "at the next known price"
		default:
			unpriced++
			continue
		}
		e.Source, e.Kind = SrcVestedRSU, "equity_vest"
		e.Description = fmt.Sprintf("%s grant %s: %s shares vested (%s)", sym, grant, trimFloat(qty), basis)
		out.Events = append(out.Events, e)
	}
	if unpriced > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d vested RSU tranche(s) have no known price and were left out.", unpriced))
	}
	return rows.Err()
}

func trimFloat(v float64) string {
	s := fmt.Sprintf("%.4f", v)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}
