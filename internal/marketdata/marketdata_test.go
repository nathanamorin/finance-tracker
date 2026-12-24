package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The API responses below are FAKE DATA: invented tickers and figures in
// the shape of real OpenFIGI and Alpha Vantage responses.

const figiStock = `[{"data":[{"figi":"BBG000FAKE01","name":"FAKECO HOLDINGS INC","ticker":"FAKE","exchCode":"US",
	"securityType":"Common Stock","marketSector":"Equity","securityType2":"Common Stock","securityDescription":"FAKE"}]}]`
const figiFund = `[{"data":[{"figi":"BBG000FAKE02","name":"FAKEFUND TTL BD MKT IDX-ADM","ticker":"FKBDX","exchCode":"US",
	"securityType":"Open-End Fund","marketSector":"Equity","securityType2":"Mutual Fund","securityDescription":"FKBDX"}]}]`
const figiETF = `[{"data":[{"figi":"BBG000FAKE03","name":"FAKEFUND GROWTH ETF","ticker":"FKGE","exchCode":"US",
	"securityType":"ETP","marketSector":"Equity","securityType2":"Mutual Fund","securityDescription":"FKGE"}]}]`
const figiMissing = `[{"warning":"No identifier found."}]`

const avOverview = `{"_comment":"FAKE DATA","Symbol":"FAKE","AssetType":"Common Stock","Name":"FakeCo Holdings",
	"Description":"FakeCo makes imaginary widgets.","Exchange":"NYSE","Currency":"USD","Country":"USA",
	"Sector":"TECHNOLOGY","Industry":"SOFTWARE - INFRASTRUCTURE","OfficialSite":"https://example.com",
	"MarketCapitalization":"123000000000","PERatio":"21.5","DividendYield":"0.012","Beta":"1.10",
	"52WeekHigh":"150.00","52WeekLow":"90.00"}`
const avETF = `{"_comment":"FAKE DATA","net_assets":"5000000000","net_expense_ratio":"0.0005","dividend_yield":"0.009",
	"inception_date":"2001-02-03","sectors":[{"sector":"INFORMATION TECHNOLOGY","weight":"0.40"},{"sector":"HEALTHCARE","weight":"0.10"},{"sector":"ENERGY","weight":"0.00"}],
	"holdings":[{"symbol":"FAKE","description":"FAKECO HOLDINGS","weight":"0.08"},{"symbol":"n/a","description":"n/a","weight":"0.01"}]}`

func figiServer(t *testing.T, calls *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		var jobs []figiJob
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 || jobs[0].IDType != "TICKER" {
			t.Errorf("bad request body %s", body)
		}
		switch jobs[0].IDValue {
		case "FAKE":
			io.WriteString(w, figiStock)
		case "FKBDX":
			io.WriteString(w, figiFund)
		case "FKGE":
			io.WriteString(w, figiETF)
		case "SLOW":
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			io.WriteString(w, figiMissing)
		}
	}))
}

func avServer(t *testing.T, calls *int32, limited *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		q := r.URL.Query()
		if q.Get("apikey") != "k" {
			t.Errorf("missing api key")
		}
		if limited != nil && limited.Load() {
			io.WriteString(w, `{"Information":"Our standard API rate limit is 25 requests per day."}`)
			return
		}
		switch q.Get("function") + " " + q.Get("symbol") {
		case "OVERVIEW FAKE":
			io.WriteString(w, avOverview)
		case "ETF_PROFILE FKGE":
			io.WriteString(w, avETF)
		default:
			io.WriteString(w, `{}`)
		}
	}))
}

func newFIGI(url string) *OpenFIGI {
	o := NewOpenFIGI("", nil)
	o.BaseURL, o.t = url, nil
	return o
}

func newAV(url string, limit int) *AlphaVantage {
	a := NewAlphaVantage("k", limit, nil)
	a.BaseURL, a.t = url, nil
	return a
}

func TestOpenFIGI(t *testing.T) {
	var calls int32
	srv := figiServer(t, &calls)
	defer srv.Close()
	o := newFIGI(srv.URL)
	ctx := context.Background()

	m, err := o.Lookup(ctx, "FKBDX", &Metadata{})
	if err != nil || m.QuoteType != "mutual_fund" || m.RawType != "Open-End Fund" || m.Name != "FAKEFUND TTL BD MKT IDX-ADM" || m.FIGI != "BBG000FAKE02" {
		t.Fatalf("fund: %+v %v", m, err)
	}
	if m.AssetClass() != "bonds" {
		t.Errorf("fund class %q", m.AssetClass())
	}
	if m, err := o.Lookup(ctx, "FAKE", &Metadata{}); err != nil || m.QuoteType != "stock" {
		t.Fatalf("stock: %+v %v", m, err)
	}
	if _, err := o.Lookup(ctx, "NOPE", &Metadata{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := o.Lookup(ctx, "SLOW", &Metadata{}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("429: %v", err)
	}
}

func TestAlphaVantagePicksEndpointAndParses(t *testing.T) {
	var calls int32
	srv := avServer(t, &calls, nil)
	defer srv.Close()
	a := newAV(srv.URL, 0)
	ctx := context.Background()

	m, err := a.Lookup(ctx, "FAKE", &Metadata{QuoteType: "stock"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Sector != "Technology" || m.Industry != "Software - Infrastructure" || m.Country != "USA" ||
		m.MarketCap == nil || *m.MarketCap != 123e9 || m.PERatio == nil || *m.PERatio != 21.5 || m.QuoteType != "stock" {
		t.Fatalf("overview: %+v", m)
	}

	m, err = a.Lookup(ctx, "FKGE", &Metadata{QuoteType: "etf"})
	if err != nil {
		t.Fatal(err)
	}
	if m.ExpenseRatio == nil || *m.ExpenseRatio != 0.0005 || m.NetAssets == nil || len(m.Sectors) != 2 ||
		m.Sectors[0].Name != "Information Technology" || len(m.TopHoldings) != 1 || m.InceptionDate != "2001-02-03" {
		t.Fatalf("etf profile: %+v", m)
	}
	if calls != 2 {
		t.Fatalf("known types should take one call each, made %d", calls)
	}

	// Unknown type: overview is empty, so it falls back to the fund profile.
	calls = 0
	if m, err := a.Lookup(ctx, "FKGE", &Metadata{}); err != nil || len(m.Sectors) != 2 || calls != 2 {
		t.Fatalf("fallback: %+v %v calls=%d", m, err, calls)
	}
	if _, err := a.Lookup(ctx, "NOPE", &Metadata{QuoteType: "stock"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	// Money market funds don't spend the budget.
	calls = 0
	if _, err := a.Lookup(ctx, "FKMXX", &Metadata{QuoteType: "money_market"}); !errors.Is(err, ErrNotFound) || calls != 0 {
		t.Fatalf("money market: %v calls=%d", err, calls)
	}
}

func TestAlphaVantageBudget(t *testing.T) {
	var calls int32
	var limited atomic.Bool
	srv := avServer(t, &calls, &limited)
	defer srv.Close()
	a := newAV(srv.URL, 2)
	day := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return day }
	ctx := context.Background()
	stock := &Metadata{QuoteType: "stock"}

	for i := 0; i < 2; i++ {
		if _, err := a.Lookup(ctx, "FAKE", stock); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Lookup(ctx, "FAKE", stock); !errors.Is(err, ErrRateLimited) || calls != 2 {
		t.Fatalf("over budget: %v calls=%d", err, calls)
	}
	// New day, new budget; but an API-reported limit blocks the rest of that day.
	day = day.Add(24 * time.Hour)
	limited.Store(true)
	if _, err := a.Lookup(ctx, "FAKE", stock); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("api limit: %v", err)
	}
	limited.Store(false)
	before := calls
	if _, err := a.Lookup(ctx, "FAKE", stock); !errors.Is(err, ErrRateLimited) || calls != before {
		t.Fatalf("should stay blocked today without calling: %v", err)
	}
	day = day.Add(24 * time.Hour)
	if _, err := a.Lookup(ctx, "FAKE", stock); err != nil {
		t.Fatalf("next day: %v", err)
	}
}

func TestChain(t *testing.T) {
	var fc, ac int32
	var limited atomic.Bool
	fs, as := figiServer(t, &fc), avServer(t, &ac, &limited)
	defer fs.Close()
	defer as.Close()
	chain := Chain{newFIGI(fs.URL), newAV(as.URL, 0)}
	ctx := context.Background()

	m, err := chain.Lookup(ctx, " fake ")
	if err != nil {
		t.Fatal(err)
	}
	// Alpha Vantage's nicer name overrides OpenFIGI's; OpenFIGI's FIGI stays.
	if m.Symbol != "FAKE" || m.Name != "FakeCo Holdings" || m.FIGI != "BBG000FAKE01" || m.Sector != "Technology" ||
		strings.Join(m.Sources, ",") != "OpenFIGI,Alpha Vantage" || m.AssetClass() != "single_stock" {
		t.Fatalf("merged: %+v", m)
	}

	// OpenFIGI found it, Alpha Vantage is limited: partial result plus error.
	limited.Store(true)
	m, err = chain.Lookup(ctx, "FKBDX")
	if m == nil || err == nil || !errors.Is(err, ErrRateLimited) || m.QuoteType != "mutual_fund" {
		t.Fatalf("partial: %+v %v", m, err)
	}
	limited.Store(false)

	// (A limit blocks Alpha Vantage for the rest of the day, so use a fresh one.)
	chain = Chain{newFIGI(fs.URL), newAV(as.URL, 0)}
	if m, err := chain.Lookup(ctx, "NOPE"); m != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("not found: %+v %v", m, err)
	}
	if m, err := (Chain{newFIGI(fs.URL)}).Lookup(ctx, "SLOW"); m != nil || !errors.Is(err, ErrRateLimited) {
		t.Fatalf("all failed: %+v %v", m, err)
	}
}

func TestLookupableSymbol(t *testing.T) {
	for s, want := range map[string]bool{
		"VTSAX": true, "brk.b": true, "BRK/B": true, "": false, "CASH": true, "922908363": false,
		"MY FUND": false, "ABCDEFGHIJKL": false, "$$": false,
	} {
		if got := LookupableSymbol(s); got != want {
			t.Errorf("LookupableSymbol(%q) = %v", s, got)
		}
	}
}
