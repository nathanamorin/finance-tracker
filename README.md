# Finance Tracker

A self-hosted personal finance tracker. You upload exports from your financial
institutions (currently Vanguard, a 401(k) Benefits Center and E*TRADE RSUs). They are parsed into one standard schema and
stored in a **separate, encrypted SQLite database for each user**. The web UI
shows value over time, contributions, income, allocation, positions and a
searchable transaction ledger.

It is built for a cluster where the Istio Gateway gates the app behind
Pocket ID SSO (via oauth2-proxy). The deployment manifests live in
`k8s-deployment/deployments/apps/finance-tracker.yaml`.

## Architecture

```
browser ──► Istio Gateway ──ext_authz──► oauth2-proxy ──► Pocket ID
                │  (injects X-Auth-Request-User / -Email)
                ▼
         finance-tracker (Go, single static binary, UI embedded)
                │
                ├─ users/<sha256(user)>/finance.db   AES-256-XTS encrypted SQLite
                └─ users/<sha256(user)>/dek.json     that DB's key, wrapped by the master key
```

- **Go + Echo** API (`internal/api`), **React + Vite + Recharts** UI (`web/`), shipped
  as one CGO-free binary in a distroless image.
- **Identity** comes from `X-Auth-Request-User`, set by oauth2-proxy (the
  same mechanism as local-podcasts). Unlike local-podcasts, the app **fails
  closed**: a request without that header gets a 401. `FIN_TRACKER_DEV_USER` exists only for
  local development.

## Encryption

Envelope encryption, in `internal/keystore` and `internal/store`:

1. Each user gets a random 64-byte **data key**. It is the AES-256-XTS key
   for their SQLite database, applied page by page by the
   [`ncruces/go-sqlite3`](https://github.com/ncruces/go-sqlite3) `xts` VFS. The
   database, its WAL and its journals are all encrypted, and temp storage is
   kept in memory.
2. The data key is wrapped with **AES-256-GCM** under the server's **master
   key** (`FIN_TRACKER_MASTER_KEY`, a Kubernetes Secret). The user ID is bound in as
   associated data, so a key file swapped into another user's directory
   won't decrypt.
3. Directory names are hashes of the user ID, so the volume reveals neither
   usernames nor data.
4. A user's database is opened when they first make a request and closed
   after `FIN_TRACKER_IDLE_CLOSE` (default 15m) of inactivity.

**Master key rotation:** set the new key as `FIN_TRACKER_MASTER_KEY` and put the old one in
`FIN_TRACKER_PREVIOUS_MASTER_KEYS`. Each user's data key is re-wrapped the
next time their database opens. The databases themselves never need
re-encrypting.

**Threat model:** this protects data at rest: the PVC, volume snapshots and
off-site backups. It does not protect against someone who controls the
running server or the master key. As the VFS docs note, XTS is
deterministic and unauthenticated: an attacker holding several snapshots can
see which pages changed, and the encryption does not detect tampering.
**Losing the master key loses all data.** Keep it in a password manager.

## Standardized schema

`internal/store/migrations/0001_init.sql` (one copy per user database, so there are no `user_id` columns):

| Table | Purpose |
|---|---|
| `accounts` | One row per institution account. Name and type are user-editable. |
| `securities` | Identified by symbol, or by name when there is no symbol. `asset_class` holds the source's own classification when it gives one. |
| `transactions` | A normalized ledger. `type` is one of `buy, sell, dividend, reinvest, interest, capital_gain_lt/st, contribution, withdrawal, transfer_in/out, conversion_in/out, sweep_in/out, fee, tax_withholding, corporate_action, other`. The source's own label is kept in `source_type`. `quantity` is a signed share change; `amount_cents` is the signed effect on cash. `fingerprint` de-duplicates overlapping uploads. |
| `holdings` | Point-in-time position snapshots per account. |
| `account_balances` | Account value on a date. `source` is `holdings` (computed from positions), `reported` (stated by the source) or `derived` (computed from other figures). When two disagree for the same date, holdings beat reported, and reported beats derived. |
| `period_performance` | Per-fund summaries over a date range (gain/loss, other activity, return %) from fund-summary sources such as 401(k) sites. Kept out of `transactions` because successive downloads cover overlapping ranges. |
| `prices` | Known prices per security per day, taken from trades and snapshots. Used to value history. |
| `equity_grants`, `equity_vests` | Employer stock awards (RSUs) and their vesting tranches. **Unvested shares live only here**, never in `holdings` or `account_balances`. They're valued at the latest price, and reports count them only when asked to (see below). Vested, sellable shares are imported as ordinary holdings. |
| `security_metadata` | Public market data looked up by ticker (see [Ticker metadata](#ticker-metadata)): status, the derived asset class, the normalized metadata as JSON, and when to check again. |
| `imports`, `import_files` | Each upload with its stats and warnings. The original file is kept (encrypted) so it can be re-parsed later. |

Money is stored as integer cents. Re-uploading the same or an overlapping
file is safe: duplicate transactions are skipped, and a positions snapshot replaces the
earlier one for the same accounts and date. Deleting an import removes
everything that import added.

**Value over time** is reconstructed from transactions, anchored to each
account's latest snapshot:
`qty(d) = snapshotQty + Σdeltas(≤d) − Σdeltas(≤snapshotDate)`.
This counts positions held before your earliest imported transaction, and
the result always agrees with your latest positions. Between trades, each
position is valued at the last known trade price. Adding a market-price
source would make this exact. Accounts with no transactions at all (such as
401(k) fund summaries) can't be reconstructed this way. They use their
recorded balances instead, carried forward from each balance date, and add
nothing before their first balance.

## Contributions

The **Contributions** tab shows where money came from and when. `GET
/api/reports/contributions` returns every movement of money into or out of
an account, tagged with a source. The page aggregates them in the browser
(`web/src/contributions.ts`, unit-tested):

- **Ledger flows** are the same transactions as "net contributions" elsewhere, so the two agree.
  The method comes from each transaction's type and description: bank
  transfers (ACH/EFT), payroll and employer, checks and wires, transfers and rollovers in,
  other deposits, and withdrawals and transfers out. They're only as specific as the source file.
- **401(k) contributions** come from the fund summaries' "Other Activity":
  your contributions and employer match, net of fees. Successive downloads overlap
  (Jan–Mar, then Jan–Jun), so periods that share a start date are
  differenced, and each later download adds only what's new. A period that starts
  inside one already counted, on a different start date, can't be split. It's
  skipped and noted on the page.
- **Vested RSUs** are valued as reported, or else at the nearest known price.
- The last two aren't part of net contributions elsewhere, so they're labelled "not in net", and a
  switch hides them. The tab shows totals (added, withdrawn, net, this year,
  last 12 months), contributions per month, quarter or year stacked by source or account
  (withdrawals below zero), a cumulative chart, breakdowns by source, account and
  year, and the full list.

## Ticker metadata

Every security with a ticker symbol is looked up through public market-data
APIs (`internal/marketdata`). The result is stored in that user's own
encrypted database (`security_metadata`). **Only the ticker is sent**: no
account, quantity or user information.

- **Providers** run as a chain, and each one can add to what the previous one found:
  - **OpenFIGI** (always on, no key needed) gives the instrument type
    (common stock, ETP, open-end fund, fund of funds), name, exchange and FIGI.
  - **Alpha Vantage** (on when `FIN_TRACKER_ALPHAVANTAGE_API_KEY` is set;
    [free key](https://www.alphavantage.co/support/#api-key)) adds a company
    overview for stocks (sector, industry, description, market cap, P/E,
    dividend yield, beta, 52-week range). For ETFs it adds a fund profile:
    expense ratio, net assets, sector weights and top holdings. The free tier allows
    25 calls a day. Each lookup makes one call, chosen from OpenFIGI's type, and
    the provider pauses until the next UTC day once its budget is used.
- **When:** after every import, when a user's database opens (their first
  request after being idle), and hourly for every open database. Found
  and not-found results are re-checked after `FIN_TRACKER_METADATA_MAX_AGE`
  (7 days). Partial results, where one provider failed, are retried after 6 hours,
  and failures after 1 hour. A failed refresh keeps the data from the last
  successful lookup. An in-memory cache (12 hours) shares results between users.
  The server can't refresh users who never visit: their user IDs, which unlock their databases, aren't stored.
- **Asset class:** `internal/assetclass` assigns each holding one
  canonical class, using the same buckets as Projections. Unvested awards and stocks count as
  individual stock. Next comes the class derived from metadata (for example, OpenFIGI's
  "VANGUARD TTL BD MKT IDX-ADM" maps to bonds). Last are the source's own class and the
  security name. The dashboard's class allocation and the Projections defaults
  use it, and Projections still lets you override any holding.
- **Detail view:** select a row on Holdings to see the metadata, the
  position in each account, and recent activity. **Refresh** looks the ticker up again
  immediately.
- Set `FIN_TRACKER_MARKET_DATA=off` to turn all lookups off.

## Projections

The **Projections** tab explores possible future values from your current
holdings. It runs entirely in the browser (`web/src/projection.ts`,
unit-tested in `projection.test.ts`):

- Holdings are grouped into asset classes: US stocks, international stocks,
  bonds, cash and stable value, target-date funds, individual and company
  stock (which includes unvested RSUs when "Include unvested" is on), and
  other. The grouping is the server's canonical class (see
  [Ticker metadata](#ticker-metadata)), and you can reassign any holding.
- **Inputs:** timeframe (1 to 50 years); annual contribution (defaults to
  the last 12 months of net contributions) with an optional yearly increase;
  how new money splits across asset classes; inflation, with a
  today's-dollars view; and each asset class's expected return and
  volatility. The defaults are round placeholders, not forecasts.
- **Model:** annual steps. Each asset class grows by its return, then the
  year's contribution is added, with no rebalancing. The *expected* path
  compounds the expected rates. A Monte Carlo run (1,000 seeded paths with
  normally distributed returns, correlated through a shared market factor)
  gives the 10th, 50th and 90th percentiles. Because of volatility drag, the
  median ends below the expected path. Taxes, fees and withdrawals are not
  modeled.
- Settings are saved per user in their encrypted database through
  `GET/PUT /api/settings/projections` (JSON, at most 64 KB).

## Data sources

### Vanguard (`vanguard_csv`)

Vanguard → My Accounts → **Download center** → choose accounts and a date range →
**"A spreadsheet-compatible CSV file"** (`OfxDownload.csv`). The file holds a
positions table (no date, so the upload form asks for "positions as of",
defaulting to today) followed by a transactions table. The parser locates
columns by header name and handles details confirmed against a real export:
the `Commissions and Fees` column, `CASH` rows with no symbol, and
settlement-fund sweeps reported as 0 shares (the VMFXX share change is derived
from the dollar amount). Rows it can't classify are stored as `other` and
flagged as warnings on the import.

Test fixtures are in `internal/ingest/vanguard/testdata/`. **All of them are fake data**; see the README there.

### 401(k) Benefits Center (`benefits_center_401k_csv`)

This is the plan's fund summary CSV: `Plan Name, Date Range, Fund Name, Asset
Class, Relative Risk, Balance, % Invested, Future Investments, Gain/Losses,
Other Activity, Fund Returns, Units, Price (NAV)`. It is a **summary, not a
transaction history**, so an import produces:

- a positions snapshot dated at the **end of the file's Date Range** (the
  upload form's as-of date is ignored), using units, NAV and balance per fund;
- one `period_performance` row per fund;
- a derived starting balance at the start of the range (Balance − Gain/Losses −
  Other Activity), so value history has a real data point there.

The plan name serves as the account ID, because the file has no account number.
Use the "All Account" export, which combines every money source. Importing
per-source exports as well would count the same money twice. "Other
Activity" is not added to net contributions, because year-to-date downloads overlap.

Fixtures are in `internal/ingest/benefitscenter/testdata/`. **All of them are fake data**; see the README there.

### E*TRADE Restricted Stock (`etrade_restricted_stock_xlsx`)

E*TRADE → Stock Plan → Holdings → Restricted Stock → Download → **Download
Expanded** (`.xlsx`). The sheet is hierarchical: column A, `Record Type`,
marks `Grant`, `Vest Schedule` (tranches, linked by `Grant Number`) and
`Totals` rows. Grant and tranche rows use different column blocks with
repeated names, so the parser looks columns up *within each block*. An
import produces:

- an `E*TRADE Stock Plan` account (type `stock_plan`);
- one equity award per grant, with its tranches (dates, scheduled, vested,
  released and cancelled shares, taxes);
- a share price implied by Est. Market Value ÷ outstanding shares, on the
  upload's as-of date. The file has no date of its own;
- a holding for **vested, sellable** shares, if there are any.

Unvested shares appear on the Equity tab, in a dashboard tile, and as
"Unvested RSU" rows on Holdings. An **Include unvested** switch in the header
(on by default, remembered per browser) adds them to total value, the
allocation panels and value over time. In the history, each tranche counts
from its grant date until it vests. They never count toward "value minus
contributions". In the API, add `?include_unvested=1` to `/api/summary`,
`/api/holdings` and `/api/reports/value-history`. The default excludes them. Releases are recorded on the tranches but don't become
transactions, so a brokerage transaction export would be needed for those.
Other record types, such as tax withholding and dividends, are reported as
warnings. The anonymised sample had no vested shares, so the released and
tax columns rely on assumptions that the synthetic fixture exercises.

The `.xlsx` reader (`internal/ingest/xlsxutil`) is a small standard-library
zip and XML reader with a 64 MB decompression cap, so there's no third-party
spreadsheet dependency.

Fixtures are in `internal/ingest/etrade/testdata/`. **All of them are fake
data**: the anonymised export has an added `FAKE DATA` sheet, and the
synthetic workbook (generated by `gen_synthetic.py`) has a banner row. See the README there.

### Adding a source

1. Create `internal/ingest/<name>/` with a type that implements `ingest.Source`.
   `internal/ingest/csvutil` has lenient number, date and date-range parsing and header
   lookup; `internal/ingest/xlsxutil` reads `.xlsx` files. `Detect` receives the whole file.
   with `ID`, `Name`, `Description`, `Detect` and `Parse`. It returns an `ingest.Result`
   in the standard model and follows the sign conventions documented on
   `ingest.Transaction`. Parsers never touch the database.
2. Register it in `cmd/server/main.go` (`ingest.NewRegistry(...)`).
3. Add fixtures (with a `# FAKE DATA` banner on the first line, listed in a
   `testdata/README.md`) and tests.

Good next candidates: OFX/QFX (which covers most banks and brokerages), Fidelity
and Schwab CSVs, and bank or credit card CSVs (the `category` column is
reserved for these).

## Development

```bash
make dev        # API on :8080 as user "dev"; a local master key is generated in .data/
make web-dev    # Vite on :5173 with hot reload, proxying /api to :8080
make test       # go vet, go test, frontend typecheck + vitest
make docker     # build the production image
```

## Configuration

| Variable | Default | |
|---|---|---|
| `FIN_TRACKER_MASTER_KEY` | (required) | base64, 32 bytes: `openssl rand -base64 32` |
| `FIN_TRACKER_PREVIOUS_MASTER_KEYS` | | Retired master keys, comma-separated, for rotation |
| `FIN_TRACKER_DATA_DIR` | `/data` | |
| `FIN_TRACKER_ADDR` | `:8080` | |
| `FIN_TRACKER_USER_HEADER` | `X-Auth-Request-User` | |
| `FIN_TRACKER_EMAIL_HEADER` | `X-Auth-Request-Email` | |
| `FIN_TRACKER_DEV_USER` | | **Local development only.** The user assumed when the SSO header is missing. |
| `FIN_TRACKER_MAX_UPLOAD_MB` | `25` | |
| `FIN_TRACKER_IDLE_CLOSE` | `15m` | |
| `FIN_TRACKER_MARKET_DATA` | `on` | `off` disables all ticker metadata lookups |
| `FIN_TRACKER_OPENFIGI_API_KEY` | | Optional; raises OpenFIGI's rate limit from 25 requests a minute |
| `FIN_TRACKER_ALPHAVANTAGE_API_KEY` | | Optional; adds sector, description and fund breakdowns |
| `FIN_TRACKER_ALPHAVANTAGE_DAILY_LIMIT` | `25` | Alpha Vantage calls per UTC day (`0` = no limit, for paid plans) |
| `FIN_TRACKER_METADATA_MAX_AGE` | `168h` | How long looked-up metadata counts as fresh |
| `TZ` | | Sets what "today" means for position snapshots and year-to-date figures |

## API

All endpoints under `/api` require SSO.
`GET /api/me`, `/api/meta`, `/api/summary`, `/api/accounts`, `PATCH /api/accounts/:id`,
`GET /api/transactions?account_id&type&from&to&q&limit&offset`, `/api/holdings`, `/api/performance`, `/api/equity`,
`/api/securities`, `GET /api/securities/:id` (with stored metadata and canonical asset class),
`POST /api/securities/:id/metadata` (look the ticker up now), `/api/imports`, `POST /api/imports` (multipart: `file`, optional
`source`, `as_of`), `GET /api/imports/:id/file`, `DELETE /api/imports/:id`,
`GET /api/reports/value-history?interval=day|week|month` (each point includes `by_account`), `/api/reports/cash-flow?interval=month|year`,
`/api/reports/income?interval=month|year` (income by security, for the stacked income chart),
`/api/reports/contributions?account_id` (every contribution event, tagged with its source),
`GET/PUT /api/settings/:key` (per-user JSON settings).
`GET /healthz` is unauthenticated.

## CI

GitHub Actions: `test.yml` runs Go and frontend checks. `docker-publish.yml`
builds and pushes `ghcr.io/nathanamorin/finance-tracker` and signs it with cosign
(tags: branch, semver and `sha-<short>`). Dependabot keeps dependencies
current and auto-merges minor and patch updates.
