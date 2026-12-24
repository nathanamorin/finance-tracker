package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AlphaVantage adds detail from Alpha Vantage (https://www.alphavantage.co):
// a company overview (sector, industry, description, ratios) for stocks,
// and a fund profile (expense ratio, net assets, sector weights, top
// holdings) for ETFs and funds. It needs a (free) API key.
//
// The free tier allows a small number of calls a day, so each lookup makes
// one call, chosen from what earlier providers found, and the provider
// stops calling for the rest of the UTC day once its daily budget is used
// or the API reports a limit.
type AlphaVantage struct {
	APIKey     string
	BaseURL    string // default https://www.alphavantage.co
	Client     *http.Client
	DailyLimit int // calls per UTC day; 0 = unlimited

	t       *throttle
	mu      sync.Mutex
	day     string
	used    int
	blocked string // UTC day on which the API reported a limit
	now     func() time.Time
}

// NewAlphaVantage returns an Alpha Vantage provider.
func NewAlphaVantage(apiKey string, dailyLimit int, client *http.Client) *AlphaVantage {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &AlphaVantage{
		APIKey: apiKey, BaseURL: "https://www.alphavantage.co", Client: client, DailyLimit: dailyLimit,
		t: &throttle{interval: 1500 * time.Millisecond}, now: time.Now,
	}
}

func (a *AlphaVantage) Name() string { return "Alpha Vantage" }

// reserve takes one call from today's budget.
func (a *AlphaVantage) reserve() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	today := a.now().UTC().Format("2006-01-02")
	if a.day != today {
		a.day, a.used = today, 0
	}
	if a.blocked == today || (a.DailyLimit > 0 && a.used >= a.DailyLimit) {
		return ErrRateLimited
	}
	a.used++
	return nil
}

func (a *AlphaVantage) block() {
	a.mu.Lock()
	a.blocked = a.now().UTC().Format("2006-01-02")
	a.mu.Unlock()
}

func (a *AlphaVantage) Lookup(ctx context.Context, symbol string, known *Metadata) (*Metadata, error) {
	switch known.QuoteType {
	case "money_market":
		return nil, ErrNotFound // no profile worth a call from the daily budget
	case "etf", "mutual_fund":
		return a.fundProfile(ctx, symbol)
	case "stock":
		return a.overview(ctx, symbol)
	}
	// Unknown type: the overview says what it is (and is empty for most
	// funds), so fall back to the fund profile for anything but a stock.
	m, err := a.overview(ctx, symbol)
	switch {
	case err == nil && m.QuoteType == "stock":
		return m, nil
	case err == nil:
		if f, ferr := a.fundProfile(ctx, symbol); ferr == nil {
			m.merge(f)
		}
		return m, nil
	case errors.Is(err, ErrNotFound):
		return a.fundProfile(ctx, symbol)
	}
	return nil, err
}

func (a *AlphaVantage) get(ctx context.Context, function, symbol string) (map[string]json.RawMessage, error) {
	if err := a.reserve(); err != nil {
		return nil, err
	}
	if a.t != nil {
		if err := a.t.wait(ctx); err != nil {
			return nil, err
		}
	}
	q := url.Values{"function": {function}, "symbol": {symbol}, "apikey": {a.APIKey}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.BaseURL+"/query?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		// The URL carries the API key; don't let it reach logs.
		return nil, fmt.Errorf("%s request failed", function)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		a.block()
		return nil, ErrRateLimited
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", function, resp.StatusCode)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("%s: decoding response: %w", function, err)
	}
	// Limits and key problems come back as 200 with a single message field.
	if msg, ok := body["Error Message"]; ok {
		var s string
		_ = json.Unmarshal(msg, &s)
		if strings.Contains(strings.ToLower(s), "apikey") {
			return nil, fmt.Errorf("%s: API key rejected", function)
		}
		return nil, ErrNotFound
	}
	for _, k := range []string{"Information", "Note"} {
		if msg, ok := body[k]; ok {
			var s string
			_ = json.Unmarshal(msg, &s)
			ls := strings.ToLower(s)
			if strings.Contains(ls, "api key") && !strings.Contains(ls, "rate limit") && !strings.Contains(ls, "requests per") {
				return nil, fmt.Errorf("%s: API key rejected", function)
			}
			a.block()
			return nil, ErrRateLimited
		}
	}
	if len(body) == 0 {
		return nil, ErrNotFound
	}
	return body, nil
}

func (a *AlphaVantage) overview(ctx context.Context, symbol string) (*Metadata, error) {
	body, err := a.get(ctx, "OVERVIEW", symbol)
	if err != nil {
		return nil, err
	}
	s := func(k string) string {
		var v string
		_ = json.Unmarshal(body[k], &v)
		v = strings.TrimSpace(v)
		if v == "None" || v == "-" || strings.EqualFold(v, "n/a") {
			return ""
		}
		return v
	}
	if s("Symbol") == "" && s("Name") == "" {
		return nil, ErrNotFound
	}
	m := &Metadata{
		Name:          s("Name"),
		RawType:       s("AssetType"),
		Exchange:      s("Exchange"),
		Currency:      s("Currency"),
		Country:       s("Country"),
		Sector:        titleCase(s("Sector")),
		Industry:      titleCase(s("Industry")),
		Description:   s("Description"),
		Website:       s("OfficialSite"),
		MarketCap:     num(s("MarketCapitalization")),
		PERatio:       num(s("PERatio")),
		DividendYield: num(s("DividendYield")),
		Beta:          num(s("Beta")),
		Week52High:    num(s("52WeekHigh")),
		Week52Low:     num(s("52WeekLow")),
	}
	switch t := strings.ToLower(m.RawType); {
	case t == "common stock" || strings.Contains(t, "stock") || t == "reit" || t == "adr":
		m.QuoteType = "stock"
	case t == "etf":
		m.QuoteType = "etf"
	case strings.Contains(t, "fund"):
		m.QuoteType = "mutual_fund"
	}
	return m, nil
}

func (a *AlphaVantage) fundProfile(ctx context.Context, symbol string) (*Metadata, error) {
	body, err := a.get(ctx, "ETF_PROFILE", symbol)
	if err != nil {
		return nil, err
	}
	var p struct {
		NetAssets       string `json:"net_assets"`
		NetExpenseRatio string `json:"net_expense_ratio"`
		DividendYield   string `json:"dividend_yield"`
		InceptionDate   string `json:"inception_date"`
		Sectors         []struct {
			Sector string `json:"sector"`
			Weight string `json:"weight"`
		} `json:"sectors"`
		Holdings []struct {
			Symbol      string `json:"symbol"`
			Description string `json:"description"`
			Weight      string `json:"weight"`
		} `json:"holdings"`
	}
	raw, _ := json.Marshal(body)
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("ETF_PROFILE: decoding response: %w", err)
	}
	m := &Metadata{
		NetAssets:     num(p.NetAssets),
		ExpenseRatio:  num(p.NetExpenseRatio),
		DividendYield: num(p.DividendYield),
	}
	if d := strings.TrimSpace(p.InceptionDate); d != "" && !strings.EqualFold(d, "n/a") {
		m.InceptionDate = d
	}
	for _, s := range p.Sectors {
		if w := num(s.Weight); w != nil && *w > 0 {
			m.Sectors = append(m.Sectors, Weight{Name: titleCase(s.Sector), Weight: *w})
		}
	}
	const maxHoldings = 25
	for _, h := range p.Holdings {
		if len(m.TopHoldings) == maxHoldings {
			break
		}
		w := num(h.Weight)
		if w == nil {
			continue
		}
		name := h.Description
		if strings.EqualFold(name, "n/a") {
			name = ""
		}
		sym := h.Symbol
		if strings.EqualFold(sym, "n/a") {
			sym = ""
		}
		if name == "" && sym == "" {
			continue
		}
		m.TopHoldings = append(m.TopHoldings, FundHolding{Symbol: sym, Name: name, Weight: *w})
	}
	if m.NetAssets == nil && m.ExpenseRatio == nil && len(m.Sectors) == 0 && len(m.TopHoldings) == 0 {
		return nil, ErrNotFound
	}
	return m, nil
}

// num parses a decimal string; "", "None", "n/a" and "-" are nil.
func num(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" || strings.EqualFold(s, "none") || strings.EqualFold(s, "n/a") {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	return &v
}

// titleCase turns "INFORMATION TECHNOLOGY" into "Information Technology".
func titleCase(s string) string {
	if s == "" || strings.ToUpper(s) != s {
		return s
	}
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		if w == "and" || w == "of" || w == "&" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}
