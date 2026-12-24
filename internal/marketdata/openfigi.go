package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenFIGI identifies a US-listed ticker through the free OpenFIGI mapping
// API (https://www.openfigi.com/api): its name, instrument type and FIGI.
// It needs no API key; with one, the rate limit is higher.
type OpenFIGI struct {
	APIKey  string
	BaseURL string // default https://api.openfigi.com
	Client  *http.Client
	t       *throttle
}

// NewOpenFIGI returns an OpenFIGI provider. Without a key the API allows
// 25 requests a minute; with one, 25 every 6 seconds.
func NewOpenFIGI(apiKey string, client *http.Client) *OpenFIGI {
	interval := 2500 * time.Millisecond
	if apiKey != "" {
		interval = 300 * time.Millisecond
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &OpenFIGI{APIKey: apiKey, BaseURL: "https://api.openfigi.com", Client: client, t: &throttle{interval: interval}}
}

func (o *OpenFIGI) Name() string { return "OpenFIGI" }

type figiJob struct {
	IDType   string `json:"idType"`
	IDValue  string `json:"idValue"`
	ExchCode string `json:"exchCode"`
}

type figiResult struct {
	Data []struct {
		FIGI           string `json:"figi"`
		Name           string `json:"name"`
		Ticker         string `json:"ticker"`
		ExchCode       string `json:"exchCode"`
		SecurityType   string `json:"securityType"`
		SecurityType2  string `json:"securityType2"`
		MarketSector   string `json:"marketSector"`
		CompositeFIGI  string `json:"compositeFIGI"`
		SecDescription string `json:"securityDescription"`
	} `json:"data"`
	Warning string `json:"warning"`
	Error   string `json:"error"`
}

func (o *OpenFIGI) Lookup(ctx context.Context, symbol string, _ *Metadata) (*Metadata, error) {
	if o.t != nil {
		if err := o.t.wait(ctx); err != nil {
			return nil, err
		}
	}
	// OpenFIGI writes share classes with a slash (BRK/B).
	ticker := strings.NewReplacer(".", "/", "-", "/").Replace(symbol)
	body, _ := json.Marshal([]figiJob{{IDType: "TICKER", IDValue: ticker, ExchCode: "US"}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/v3/mapping", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		req.Header.Set("X-OPENFIGI-APIKEY", o.APIKey)
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrRateLimited
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var results []figiResult
	if err := json.Unmarshal(raw, &results); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	if len(results) == 0 {
		return nil, ErrNotFound
	}
	r := results[0]
	if r.Error != "" {
		return nil, fmt.Errorf("%s", r.Error)
	}
	if len(r.Data) == 0 {
		return nil, ErrNotFound
	}
	d := r.Data[0]
	for _, c := range r.Data {
		if strings.EqualFold(c.Ticker, ticker) {
			d = c
			break
		}
	}
	return &Metadata{
		Name:      d.Name,
		QuoteType: figiQuoteType(d.SecurityType, d.SecurityType2, d.Name),
		RawType:   d.SecurityType,
		Exchange:  d.ExchCode,
		FIGI:      d.FIGI,
	}, nil
}

// figiQuoteType normalizes OpenFIGI's securityType/securityType2.
func figiQuoteType(t1, t2, name string) string {
	t1l, t2l := strings.ToLower(t1), strings.ToLower(t2)
	switch {
	case t1l == "common stock" || t1l == "adr" || t1l == "reit" || t1l == "mlp" || strings.Contains(t1l, "preferred") ||
		t2l == "common stock" || t2l == "depositary receipt" || t2l == "preferred stock":
		return "stock"
	case t1l == "etp":
		return "etf"
	case strings.Contains(t1l, "fund") || t2l == "mutual fund":
		if n := strings.ToLower(name); strings.Contains(n, "money m") {
			return "money_market"
		}
		return "mutual_fund"
	case t1 != "":
		return t1l
	}
	return t2l
}
