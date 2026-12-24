package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/nathanamorin/finance-tracker/internal/assetclass"
)

// Metadata lookup statuses.
const (
	MetadataOK       = "ok"
	MetadataPartial  = "partial" // some providers answered, others failed
	MetadataNotFound = "not_found"
	MetadataError    = "error"
)

// SecurityMetadata is a stored lookup result.
type SecurityMetadata struct {
	Symbol     string          `json:"symbol"`
	Status     string          `json:"status"`
	AssetClass *string         `json:"asset_class"`
	Data       json.RawMessage `json:"data"`
	Error      *string         `json:"error"`
	FetchedAt  string          `json:"fetched_at"`
	NextCheck  string          `json:"next_check_at"`
}

// SecurityRef names a security due for a metadata lookup.
type SecurityRef struct {
	ID     int64
	Symbol string
}

// SecuritiesDueForMetadata returns securities with a symbol that have no
// metadata yet, whose symbol changed, or whose next check time has passed.
func (s *Store) SecuritiesDueForMetadata(ctx context.Context, now time.Time) ([]SecurityRef, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.symbol FROM securities s
		LEFT JOIN security_metadata m ON m.security_id = s.id
		WHERE s.symbol IS NOT NULL AND trim(s.symbol) <> ''
		  AND (m.security_id IS NULL OR m.symbol <> upper(trim(s.symbol)) OR m.next_check_at <= ?)
		ORDER BY m.security_id IS NOT NULL, s.id`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecurityRef
	for rows.Next() {
		var r SecurityRef
		if err := rows.Scan(&r.ID, &r.Symbol); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveSecurityMetadata stores a lookup result, replacing any earlier one.
func (s *Store) SaveSecurityMetadata(ctx context.Context, securityID int64, m SecurityMetadata) error {
	if m.Data == nil {
		m.Data = json.RawMessage("{}")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO security_metadata (security_id, symbol, status, asset_class, data_json, error, fetched_at, next_check_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (security_id) DO UPDATE SET
			symbol = excluded.symbol, status = excluded.status, asset_class = excluded.asset_class,
			data_json = excluded.data_json, error = excluded.error,
			fetched_at = excluded.fetched_at, next_check_at = excluded.next_check_at`,
		securityID, m.Symbol, m.Status, m.AssetClass, string(m.Data), m.Error, m.FetchedAt, m.NextCheck)
	return err
}

// RecordMetadataFailure notes a failed lookup. Data fetched earlier for
// the same symbol is kept (a provider outage shouldn't erase what we
// knew); otherwise the row becomes an 'error' with no data.
func (s *Store) RecordMetadataFailure(ctx context.Context, securityID int64, symbol, errMsg, fetchedAt, nextCheck string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO security_metadata (security_id, symbol, status, error, fetched_at, next_check_at)
		VALUES (?, ?, 'error', ?, ?, ?)
		ON CONFLICT (security_id) DO UPDATE SET
			status = CASE WHEN security_metadata.symbol = excluded.symbol THEN security_metadata.status ELSE 'error' END,
			asset_class = CASE WHEN security_metadata.symbol = excluded.symbol THEN security_metadata.asset_class END,
			data_json = CASE WHEN security_metadata.symbol = excluded.symbol THEN security_metadata.data_json ELSE '{}' END,
			symbol = excluded.symbol, error = excluded.error,
			fetched_at = excluded.fetched_at, next_check_at = excluded.next_check_at`,
		securityID, symbol, errMsg, fetchedAt, nextCheck)
	return err
}

// ResetMetadataCheck makes a security due for lookup now.
func (s *Store) ResetMetadataCheck(ctx context.Context, securityID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE security_metadata SET next_check_at = '' WHERE security_id = ?`, securityID)
	return err
}

// SecurityDetail is one security with everything known about it.
type SecurityDetail struct {
	Security
	AssetClassID    string            `json:"asset_class_id"`
	AssetClassLabel string            `json:"asset_class_label"`
	Metadata        *SecurityMetadata `json:"metadata"`
}

// GetSecurity returns one security and its stored metadata.
func (s *Store) GetSecurity(ctx context.Context, id int64) (*SecurityDetail, error) {
	var d SecurityDetail
	var m SecurityMetadata
	var symbol, status, data, fetched, next sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT s.id, s.symbol, s.name, s.security_type, s.asset_class,
			m.symbol, m.status, m.asset_class, m.data_json, m.error, m.fetched_at, m.next_check_at
		FROM securities s LEFT JOIN security_metadata m ON m.security_id = s.id
		WHERE s.id = ?`, id).
		Scan(&d.ID, &d.Symbol, &d.Name, &d.SecurityType, &d.AssetClass,
			&symbol, &status, &m.AssetClass, &data, &m.Error, &fetched, &next)
	if err != nil {
		return nil, err
	}
	if status.Valid {
		m.Symbol, m.Status, m.FetchedAt, m.NextCheck = symbol.String, status.String, fetched.String, next.String
		m.Data = json.RawMessage(data.String)
		d.Metadata = &m
	}
	d.AssetClassID = classify(d.SecurityType, d.AssetClass, d.Name, false, m.AssetClass)
	d.AssetClassLabel = assetclass.Label(d.AssetClassID)
	return &d, nil
}

func classify(secType string, sourceClass *string, name string, unvested bool, metaClass *string) string {
	in := assetclass.Input{SecurityType: secType, Name: name, Unvested: unvested}
	if sourceClass != nil {
		in.SourceClass = *sourceClass
	}
	if metaClass != nil {
		in.MetaClass = *metaClass
	}
	return assetclass.Classify(in)
}
