// Package marketdata looks up public metadata for a ticker symbol (what
// kind of instrument it is, its sector, a fund's sector weights and top
// holdings, ...) from external market-data APIs.
//
// Only the ticker symbol is ever sent to a provider: no account, quantity
// or user information. Providers are chained: each one sees what earlier
// providers found and can add to it (see Chain).
package marketdata

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nathanamorin/finance-tracker/internal/assetclass"
)

// ErrNotFound means the provider has no data for the symbol.
var ErrNotFound = errors.New("marketdata: symbol not found")

// ErrRateLimited means the provider refused the call (or would have) due to
// its rate limit or daily quota.
var ErrRateLimited = errors.New("marketdata: rate limited")

// Weight is a named share of a fund, as a fraction (0.25 = 25%).
type Weight struct {
	Name   string  `json:"name"`
	Weight float64 `json:"weight"`
}

// FundHolding is one of a fund's top positions.
type FundHolding struct {
	Symbol string  `json:"symbol,omitempty"`
	Name   string  `json:"name"`
	Weight float64 `json:"weight"`
}

// Metadata is the normalized result of a lookup. Every field is optional;
// providers fill what they know.
type Metadata struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
	// QuoteType is normalized: stock, etf, mutual_fund, money_market, or
	// the provider's own lowercased label for anything else.
	QuoteType string `json:"quote_type,omitempty"`
	// RawType is the provider's own type label, e.g. "Open-End Fund".
	RawType     string `json:"raw_type,omitempty"`
	Exchange    string `json:"exchange,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Country     string `json:"country,omitempty"`
	Sector      string `json:"sector,omitempty"`
	Industry    string `json:"industry,omitempty"`
	Description string `json:"description,omitempty"`
	Website     string `json:"website,omitempty"`
	FIGI        string `json:"figi,omitempty"`

	// Stock figures.
	MarketCap     *float64 `json:"market_cap,omitempty"`
	PERatio       *float64 `json:"pe_ratio,omitempty"`
	DividendYield *float64 `json:"dividend_yield,omitempty"` // fraction
	Beta          *float64 `json:"beta,omitempty"`
	Week52High    *float64 `json:"week52_high,omitempty"`
	Week52Low     *float64 `json:"week52_low,omitempty"`

	// Fund figures.
	ExpenseRatio  *float64      `json:"expense_ratio,omitempty"` // fraction
	NetAssets     *float64      `json:"net_assets,omitempty"`
	InceptionDate string        `json:"inception_date,omitempty"`
	Sectors       []Weight      `json:"sectors,omitempty"`
	TopHoldings   []FundHolding `json:"top_holdings,omitempty"`

	// Sources lists the providers that contributed, in order.
	Sources []string `json:"sources"`
}

// AssetClass classifies the security from this metadata alone (see
// assetclass.FromMetadata); "" when undetermined.
func (m *Metadata) AssetClass() string {
	return assetclass.FromMetadata(assetclass.Metadata{
		QuoteType: m.QuoteType, RawType: m.RawType, Name: m.Name, Description: m.Description,
	})
}

// merge copies every non-empty field of o into m (o wins).
func (m *Metadata) merge(o *Metadata) {
	setS := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	setF := func(dst **float64, v *float64) {
		if v != nil {
			*dst = v
		}
	}
	setS(&m.Name, o.Name)
	setS(&m.QuoteType, o.QuoteType)
	setS(&m.RawType, o.RawType)
	setS(&m.Exchange, o.Exchange)
	setS(&m.Currency, o.Currency)
	setS(&m.Country, o.Country)
	setS(&m.Sector, o.Sector)
	setS(&m.Industry, o.Industry)
	setS(&m.Description, o.Description)
	setS(&m.Website, o.Website)
	setS(&m.FIGI, o.FIGI)
	setS(&m.InceptionDate, o.InceptionDate)
	setF(&m.MarketCap, o.MarketCap)
	setF(&m.PERatio, o.PERatio)
	setF(&m.DividendYield, o.DividendYield)
	setF(&m.Beta, o.Beta)
	setF(&m.Week52High, o.Week52High)
	setF(&m.Week52Low, o.Week52Low)
	setF(&m.ExpenseRatio, o.ExpenseRatio)
	setF(&m.NetAssets, o.NetAssets)
	if len(o.Sectors) > 0 {
		m.Sectors = o.Sectors
	}
	if len(o.TopHoldings) > 0 {
		m.TopHoldings = o.TopHoldings
	}
}

// Provider looks up one symbol. known holds what earlier providers in the
// chain found (never nil; may be empty), so a provider can pick the right
// endpoint, e.g. a fund profile rather than a company overview. It returns
// ErrNotFound when it has nothing.
type Provider interface {
	Name() string
	Lookup(ctx context.Context, symbol string, known *Metadata) (*Metadata, error)
}

// Chain runs providers in order and merges their results; later providers
// override earlier ones field by field.
type Chain []Provider

// Lookup returns:
//   - (meta, nil) when at least one provider found the symbol and none failed;
//   - (meta, err) when some provider found it but another failed (partial);
//   - (nil, ErrNotFound) when every provider reports not found;
//   - (nil, err) when nothing was found and some provider failed.
func (c Chain) Lookup(ctx context.Context, symbol string) (*Metadata, error) {
	symbol = NormalizeSymbol(symbol)
	acc := &Metadata{Symbol: symbol, Sources: []string{}}
	var errs []error
	for _, p := range c {
		m, err := p.Lookup(ctx, symbol, acc)
		switch {
		case err == nil && m != nil:
			acc.merge(m)
			acc.Sources = append(acc.Sources, p.Name())
		case errors.Is(err, ErrNotFound) || (err == nil && m == nil):
		default:
			errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	found := len(acc.Sources) > 0
	switch {
	case found:
		return acc, errors.Join(errs...)
	case len(errs) == 0:
		return nil, ErrNotFound
	default:
		return nil, errors.Join(errs...)
	}
}

// NormalizeSymbol upper-cases and trims a ticker.
func NormalizeSymbol(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// LookupableSymbol reports whether s looks like an exchange ticker worth
// looking up (e.g. not a CUSIP or an internal fund code with spaces).
func LookupableSymbol(s string) bool {
	s = NormalizeSymbol(s)
	if s == "" || len(s) > 10 {
		return false
	}
	letters := 0
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			letters++
		case r >= '0' && r <= '9', r == '.', r == '-', r == '/':
		default:
			return false
		}
	}
	return letters > 0
}

// throttle spaces calls to one provider at least interval apart.
type throttle struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (t *throttle) wait(ctx context.Context) error {
	t.mu.Lock()
	now := time.Now()
	at := t.next
	if at.Before(now) {
		at = now
	}
	t.next = at.Add(t.interval)
	t.mu.Unlock()
	if d := time.Until(at); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}
