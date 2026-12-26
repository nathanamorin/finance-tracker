package store

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/nathanamorin/finance-tracker/internal/ingest"
)

// All fixtures used here are FAKE DATA; see each testdata/README.md.

func TestContributionsAgreeWithNetContributions(t *testing.T) {
	ctx := context.Background()
	m := newManager(t, t.TempDir(), randomKey(t))
	s, release, _ := m.Acquire(ctx, "alice")
	defer release()
	importFixture(t, s)
	importBenefits(t, s)
	importETrade(t, s, etradeSynthetic, ingest.NewDate(time.Now().UTC()))

	c, err := s.Contributions(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	sum, _ := s.Summary(ctx, ReportOptions{})
	var net float64
	bySource := map[string]int{}
	for i, e := range c.Events {
		if i > 0 && e.Date < c.Events[i-1].Date {
			t.Fatalf("events not sorted at %d", i)
		}
		bySource[e.Source]++
		if e.CountsInNet {
			net += e.Amount
		}
		if (e.Source == SrcWithdrawal) != (e.Amount < 0) && e.Kind == "transaction" {
			t.Errorf("sign/source mismatch: %+v", e)
		}
	}
	if math.Abs(net-sum.NetContributionsAllTime) > 0.005 {
		t.Fatalf("counted events sum to %.2f, summary net contributions %.2f", net, sum.NetContributionsAllTime)
	}
	// The Vanguard fixture has 40 "Funds received via Electronic Bank
	// Transfer" and 2 withdrawals.
	if bySource[SrcBankTransfer] != 40 || bySource[SrcWithdrawal] != 2 {
		t.Fatalf("by source: %v", bySource)
	}
	if bySource[SrcPlanSummary] != 1 {
		t.Fatalf("expected one 401(k) amount from the fund summary: %v", bySource)
	}
	if bySource[SrcVestedRSU] == 0 {
		t.Fatalf("expected vested RSU events from the synthetic E*TRADE file: %v", bySource)
	}
	for _, e := range c.Events {
		if e.Source == SrcPlanSummary && (e.CountsInNet || e.Amount != 13426.39 || e.PeriodStart == nil) {
			t.Fatalf("401(k) event: %+v", e)
		}
	}

	// Account filter.
	acctID := c.Events[0].AccountID
	only, _ := s.Contributions(ctx, acctID)
	for _, e := range only.Events {
		if e.AccountID != acctID {
			t.Fatalf("account filter leaked %+v", e)
		}
	}
}

func TestPlanIncrements(t *testing.T) {
	ps := []planPeriod{
		{"2026-01-01", "2026-03-31", 300},
		{"2026-01-01", "2026-06-30", 700}, // YTD: adds 400 for Apr–Jun
		{"2026-01-01", "2026-06-30", 700}, // duplicate download (grouped upstream; harmless)
		{"2026-05-01", "2026-09-30", 999}, // overlaps on a new start: unsplittable
		{"2026-07-01", "2026-09-30", 250}, // starts the day after: counted in full
		{"2026-07-01", "2026-12-31", 600}, // adds 350 for Oct–Dec
	}
	got, skipped := planIncrements(ps)
	want := []planPeriod{
		{"2026-01-01", "2026-03-31", 300},
		{"2026-04-01", "2026-06-30", 400},
		{"2026-07-01", "2026-09-30", 250},
		{"2026-10-01", "2026-12-31", 350},
	}
	if skipped != 1 || len(got) != len(want) {
		t.Fatalf("got %+v skipped=%d", got, skipped)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v want %+v", i, got[i], want[i])
		}
	}

	// A later period starting inside a counted one, but with a shorter
	// sibling to difference against, is split correctly.
	got, skipped = planIncrements([]planPeriod{
		{"2026-01-01", "2026-03-31", 300},
		{"2026-02-01", "2026-03-31", 200},
		{"2026-02-01", "2026-05-31", 500},
	})
	if skipped != 0 || len(got) != 2 || got[1] != (planPeriod{"2026-04-01", "2026-05-31", 300}) {
		t.Fatalf("differenced overlap: %+v skipped=%d", got, skipped)
	}
}

func TestContributionSource(t *testing.T) {
	cases := []struct {
		t        ingest.TxType
		st, desc string
		want     string
	}{
		{ingest.TxContribution, "Funds Received", "Funds received via Electronic Bank Transfer", SrcBankTransfer},
		{ingest.TxContribution, "Contribution", "Payroll deduction", SrcPayroll},
		{ingest.TxContribution, "Contribution", "Employer match", SrcPayroll},
		{ingest.TxContribution, "Funds Received", "Funds received via check", SrcCheckWire},
		{ingest.TxContribution, "Funds Received", "Incoming wire", SrcCheckWire},
		{ingest.TxContribution, "Rollover", "Rollover contribution", SrcTransferIn},
		{ingest.TxTransferIn, "Transfer (incoming)", "ACATS", SrcTransferIn},
		{ingest.TxContribution, "Funds Received", "Funds Received", SrcOtherDeposit},
		{ingest.TxWithdrawal, "Withdrawal", "Withdrawal via Electronic Bank Transfer", SrcWithdrawal},
		{ingest.TxTransferOut, "Transfer (outgoing)", "", SrcWithdrawal},
	}
	for _, c := range cases {
		if got := contributionSource(c.t, c.st, c.desc); got != c.want {
			t.Errorf("%s %q %q = %s, want %s", c.t, c.st, c.desc, got, c.want)
		}
	}
}
