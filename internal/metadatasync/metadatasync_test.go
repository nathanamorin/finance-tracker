package metadatasync

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nathanamorin/finance-tracker/internal/ingest"
	"github.com/nathanamorin/finance-tracker/internal/ingest/vanguard"
	"github.com/nathanamorin/finance-tracker/internal/keystore"
	"github.com/nathanamorin/finance-tracker/internal/marketdata"
	"github.com/nathanamorin/finance-tracker/internal/store"
)

// fixture is an anonymised Vanguard export. It is FAKE DATA; see
// internal/ingest/vanguard/testdata/README.md.
const fixture = "../ingest/vanguard/testdata/vanguard_anonymised_export.csv"

// fakeLookup answers from a map (FAKE DATA) and counts calls per symbol.
type fakeLookup struct {
	mu    sync.Mutex
	data  map[string]*marketdata.Metadata
	fail  map[string]error
	calls map[string]int
}

func (f *fakeLookup) Lookup(_ context.Context, symbol string) (*marketdata.Metadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[symbol]++
	if err := f.fail[symbol]; err != nil {
		return nil, err
	}
	if m, ok := f.data[symbol]; ok {
		c := *m
		c.Symbol = symbol
		return &c, nil
	}
	return nil, marketdata.ErrNotFound
}

func setup(t *testing.T) (*store.Manager, *fakeLookup) {
	t.Helper()
	k := make([]byte, 32)
	rand.Read(k)
	ks, err := keystore.New(base64.StdEncoding.EncodeToString(k), nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.NewManager(t.TempDir(), ks, time.Minute, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.CloseAll)

	for _, user := range []string{"alice", "bob"} {
		st, release, err := m.Acquire(context.Background(), user)
		if err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		res, err := vanguard.CSV{}.Parse(bytes.NewReader(content), ingest.ParseOptions{AsOf: ingest.NewDate(time.Now().UTC())})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveImport(context.Background(), "vanguard_csv", "x.csv", content, res); err != nil {
			t.Fatal(err)
		}
		release()
	}
	return m, &fakeLookup{
		data: map[string]*marketdata.Metadata{
			// VFIAX's source name says "500 INDEX" (US stocks); metadata calling it
			// a bond fund proves metadata drives the class.
			"VFIAX": {Name: "FAKE BOND FUND", QuoteType: "mutual_fund", Sources: []string{"fake"}},
			"VONG":  {Name: "FAKE GROWTH ETF", QuoteType: "etf", Sector: "Technology", Sources: []string{"fake"}},
		},
		fail:  map[string]error{},
		calls: map[string]int{},
	}
}

func holdingClass(t *testing.T, st *store.Store, symbol string) string {
	t.Helper()
	hs, err := st.LatestHoldings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hs {
		if h.Symbol != nil && *h.Symbol == symbol {
			return h.AssetClassID
		}
	}
	t.Fatalf("no holding %s", symbol)
	return ""
}

func TestSyncUserStoresMetadataAndClass(t *testing.T) {
	m, fl := setup(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := New(m, fl, Config{})
	s.now = func() time.Time { return now }

	st, release, _ := m.Acquire(ctx, "alice")
	defer release()
	if c := holdingClass(t, st, "VFIAX"); c != "us_stocks" {
		t.Fatalf("before lookup, class from name: %s", c)
	}

	if err := s.SyncUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if c := holdingClass(t, st, "VFIAX"); c != "bonds" {
		t.Fatalf("after lookup, class from metadata: %s", c)
	}
	sum, _ := st.Summary(ctx, store.ReportOptions{})
	foundBonds := false
	for _, sl := range sum.AllocationByClass {
		if sl.Key == "bonds" && sl.Label == "Bonds" {
			foundBonds = true
		}
	}
	if !foundBonds {
		t.Fatalf("allocation by class: %+v", sum.AllocationByClass)
	}

	secs, _ := st.ListSecurities(ctx)
	var vong, vtsax int64
	for _, sec := range secs {
		if sec.Symbol != nil {
			switch *sec.Symbol {
			case "VONG":
				vong = sec.ID
			case "VTSAX":
				vtsax = sec.ID
			}
		}
	}
	d, err := st.GetSecurity(ctx, vong)
	if err != nil || d.Metadata == nil || d.Metadata.Status != store.MetadataOK || d.AssetClassID != "us_stocks" {
		t.Fatalf("VONG detail: %+v %v", d, err)
	}
	var meta marketdata.Metadata
	if err := json.Unmarshal(d.Metadata.Data, &meta); err != nil || meta.Sector != "Technology" {
		t.Fatalf("VONG data: %s %v", d.Metadata.Data, err)
	}
	if d, _ := st.GetSecurity(ctx, vtsax); d.Metadata == nil || d.Metadata.Status != store.MetadataNotFound {
		t.Fatalf("VTSAX should be recorded as not found: %+v", d.Metadata)
	}

	// Nothing is due again until MaxAge passes.
	if due, _ := st.SecuritiesDueForMetadata(ctx, now.Add(time.Hour)); len(due) != 0 {
		t.Fatalf("due right after sync: %+v", due)
	}
	if due, _ := st.SecuritiesDueForMetadata(ctx, now.Add(8*24*time.Hour)); len(due) == 0 {
		t.Fatal("nothing due after max age")
	}

	// Bob holds the same tickers: served from the shared cache.
	if err := s.SyncUser(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if fl.calls["VFIAX"] != 1 || fl.calls["VTSAX"] != 1 {
		t.Fatalf("expected cached lookups, calls: %v", fl.calls)
	}
}

func TestFailedRefreshKeepsDataAndRetriesSooner(t *testing.T) {
	m, fl := setup(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := New(m, fl, Config{})
	s.now = func() time.Time { return now }
	if err := s.SyncUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}

	st, release, _ := m.Acquire(ctx, "alice")
	defer release()
	secs, _ := st.ListSecurities(ctx)
	var vfiax int64
	for _, sec := range secs {
		if sec.Symbol != nil && *sec.Symbol == "VFIAX" {
			vfiax = sec.ID
		}
	}

	// A forced refresh that fails keeps what we had.
	fl.fail["VFIAX"] = errors.New("provider down")
	now = now.Add(time.Minute)
	if err := s.RefreshSecurity(ctx, st, vfiax); err != nil {
		t.Fatal(err)
	}
	d, _ := st.GetSecurity(ctx, vfiax)
	if d.Metadata.Status != store.MetadataOK || d.Metadata.Error == nil || *d.Metadata.Error != "provider down" || d.AssetClassID != "bonds" {
		t.Fatalf("after failure: %+v class=%s", d.Metadata, d.AssetClassID)
	}
	if due, _ := st.SecuritiesDueForMetadata(ctx, now.Add(2*time.Hour)); len(due) != 1 || due[0].ID != vfiax {
		t.Fatalf("failed lookup should be retried within hours: %+v", due)
	}

	// Once the provider recovers, the next sync replaces the data and clears the error.
	fl.fail["VFIAX"] = nil
	fl.data["VFIAX"].Name = "FAKE BOND FUND II"
	now = now.Add(2 * time.Hour)
	if err := s.SyncUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	d, _ = st.GetSecurity(ctx, vfiax)
	if d.Metadata.Status != store.MetadataOK || d.Metadata.Error != nil {
		t.Fatalf("recovered: %+v", d.Metadata)
	}
}

func TestEnqueueRunsInBackground(t *testing.T) {
	m, fl := setup(t)
	s := New(m, fl, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	s.Enqueue("alice")
	s.Enqueue("alice") // de-duplicated while queued

	deadline := time.Now().Add(5 * time.Second)
	for {
		st, release, _ := m.Acquire(ctx, "alice")
		due, _ := st.SecuritiesDueForMetadata(ctx, time.Now())
		release()
		if len(due) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background sync didn't finish; still due: %+v", due)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
