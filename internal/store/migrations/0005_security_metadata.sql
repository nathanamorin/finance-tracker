-- Public market-data metadata looked up by ticker (internal/marketdata),
-- one row per security that has a symbol. Kept in each user's own
-- encrypted database like everything else, so the volume doesn't reveal
-- which securities anyone holds.

CREATE TABLE security_metadata (
    security_id   INTEGER PRIMARY KEY REFERENCES securities(id) ON DELETE CASCADE,
    symbol        TEXT    NOT NULL,   -- the symbol that was looked up
    status        TEXT    NOT NULL,   -- 'ok' | 'partial' | 'not_found' | 'error'
    asset_class   TEXT,               -- assetclass ID derived from the metadata; NULL if undetermined
    data_json     TEXT    NOT NULL DEFAULT '{}',  -- marketdata.Metadata
    error         TEXT,               -- last failure, if any
    fetched_at    TEXT    NOT NULL,   -- RFC 3339 of the last attempt
    next_check_at TEXT    NOT NULL    -- RFC 3339; looked up again after this
);
CREATE INDEX security_metadata_next ON security_metadata(next_check_at);
