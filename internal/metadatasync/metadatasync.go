// Package metadatasync keeps each user's security metadata fresh: it looks
// up every ticker a user holds through internal/marketdata and stores the
// result in that user's own database.
//
// Lookups run in the background, one user at a time, when:
//   - a user's database is opened (their first request after being idle),
//   - an import finishes (new tickers), and
//   - every Interval, for each database that is open.
//
// The server can't enumerate users on its own: the data directory holds
// only hashes of user IDs, and each database is keyed to its user. So
// refreshes happen for users who use the app, which is when the data is
// looked at anyway. A short-lived in-memory cache shares results between
// users so the same ticker isn't fetched twice in a row.
package metadatasync

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/nathanamorin/finance-tracker/internal/marketdata"
	"github.com/nathanamorin/finance-tracker/internal/store"
)

// Lookuper finds metadata for a symbol (marketdata.Chain implements it).
type Lookuper interface {
	Lookup(ctx context.Context, symbol string) (*marketdata.Metadata, error)
}

// Config tunes refresh timing. Zero values take the defaults.
type Config struct {
	MaxAge       time.Duration // re-check found / not-found symbols after this (default 7 days)
	PartialRetry time.Duration // re-check when some provider failed (default 6h)
	RetryAfter   time.Duration // re-check after a failed lookup (default 1h)
	Interval     time.Duration // sweep open databases this often (default 1h)
	CacheTTL     time.Duration // share results between users this long (default 12h)
}

func (c *Config) defaults() {
	if c.MaxAge <= 0 {
		c.MaxAge = 7 * 24 * time.Hour
	}
	if c.PartialRetry <= 0 {
		c.PartialRetry = 6 * time.Hour
	}
	if c.RetryAfter <= 0 {
		c.RetryAfter = time.Hour
	}
	if c.Interval <= 0 {
		c.Interval = time.Hour
	}
	if c.CacheTTL <= 0 {
		c.CacheTTL = 12 * time.Hour
	}
}

// Syncer refreshes metadata in the background.
type Syncer struct {
	stores *store.Manager
	lookup Lookuper
	cfg    Config
	now    func() time.Time

	mu     sync.Mutex
	queued map[string]bool
	queue  chan string
	cache  map[string]cached
}

type cached struct {
	meta *marketdata.Metadata // nil = not found
	at   time.Time
}

// New returns a Syncer. Call Run to start it.
func New(stores *store.Manager, lookup Lookuper, cfg Config) *Syncer {
	cfg.defaults()
	return &Syncer{
		stores: stores, lookup: lookup, cfg: cfg, now: time.Now,
		queued: map[string]bool{}, queue: make(chan string, 256), cache: map[string]cached{},
	}
}

// Enqueue schedules a refresh of userID's securities. It never blocks.
func (s *Syncer) Enqueue(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queued[userID] {
		return
	}
	select {
	case s.queue <- userID:
		s.queued[userID] = true
	default: // queue full; the next sweep will pick the user up
	}
}

// Run processes the queue until ctx is cancelled.
func (s *Syncer) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, id := range s.stores.OpenUsers() {
				s.Enqueue(id)
			}
		case id := <-s.queue:
			if err := s.SyncUser(ctx, id); err != nil && ctx.Err() == nil {
				slog.Warn("refreshing security metadata", "err", err)
			}
			s.mu.Lock()
			delete(s.queued, id)
			s.mu.Unlock()
		}
	}
}

// SyncUser looks up every security of userID that is due.
func (s *Syncer) SyncUser(ctx context.Context, userID string) error {
	st, release, err := s.stores.Acquire(ctx, userID)
	if err != nil {
		return err
	}
	defer release()
	due, err := st.SecuritiesDueForMetadata(ctx, s.now())
	if err != nil {
		return err
	}
	for _, sec := range due {
		if err := s.refresh(ctx, st, sec, false); err != nil {
			return err
		}
	}
	return nil
}

// RefreshSecurity looks up one security now, bypassing the shared cache.
func (s *Syncer) RefreshSecurity(ctx context.Context, st *store.Store, securityID int64) error {
	d, err := st.GetSecurity(ctx, securityID)
	if err != nil {
		return err
	}
	if d.Symbol == nil || *d.Symbol == "" {
		return store.ErrInvalid
	}
	return s.refresh(ctx, st, store.SecurityRef{ID: d.ID, Symbol: *d.Symbol}, true)
}

// refresh looks up one security and stores the outcome. It returns an
// error only for database problems or cancellation; lookup failures are
// recorded on the row.
func (s *Syncer) refresh(ctx context.Context, st *store.Store, sec store.SecurityRef, bypassCache bool) error {
	symbol := marketdata.NormalizeSymbol(sec.Symbol)
	now := s.now().UTC()
	stamp := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }

	if !marketdata.LookupableSymbol(symbol) {
		return st.SaveSecurityMetadata(ctx, sec.ID, store.SecurityMetadata{
			Symbol: symbol, Status: store.MetadataNotFound, Error: ptr("not a ticker symbol that can be looked up"),
			FetchedAt: stamp(0), NextCheck: stamp(s.cfg.MaxAge),
		})
	}

	meta, lookupErr := s.cachedLookup(ctx, symbol, bypassCache)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	rec := store.SecurityMetadata{Symbol: symbol, FetchedAt: stamp(0)}
	switch {
	case meta != nil:
		data, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		rec.Data = data
		if c := meta.AssetClass(); c != "" {
			rec.AssetClass = &c
		}
		rec.Status, rec.NextCheck = store.MetadataOK, stamp(s.cfg.MaxAge)
		if lookupErr != nil {
			rec.Status, rec.NextCheck, rec.Error = store.MetadataPartial, stamp(s.cfg.PartialRetry), ptr(lookupErr.Error())
		}
	case errors.Is(lookupErr, marketdata.ErrNotFound):
		rec.Status, rec.NextCheck = store.MetadataNotFound, stamp(s.cfg.MaxAge)
	default:
		slog.Info("security metadata lookup failed", "symbol", symbol, "err", lookupErr)
		return st.RecordMetadataFailure(ctx, sec.ID, symbol, lookupErr.Error(), stamp(0), stamp(s.cfg.RetryAfter))
	}
	return st.SaveSecurityMetadata(ctx, sec.ID, rec)
}

func (s *Syncer) cachedLookup(ctx context.Context, symbol string, bypass bool) (*marketdata.Metadata, error) {
	if !bypass {
		s.mu.Lock()
		c, ok := s.cache[symbol]
		s.mu.Unlock()
		if ok && s.now().Sub(c.at) < s.cfg.CacheTTL {
			if c.meta == nil {
				return nil, marketdata.ErrNotFound
			}
			return c.meta, nil
		}
	}
	meta, err := s.lookup.Lookup(ctx, symbol)
	// Only complete answers are shared; failures are retried.
	if (meta != nil && err == nil) || (meta == nil && errors.Is(err, marketdata.ErrNotFound)) {
		s.mu.Lock()
		s.cache[symbol] = cached{meta: meta, at: s.now()}
		for k, v := range s.cache { // keep the cache from growing without bound
			if s.now().Sub(v.at) >= s.cfg.CacheTTL {
				delete(s.cache, k)
			}
		}
		s.mu.Unlock()
	}
	return meta, err
}

func ptr[T any](v T) *T { return &v }
