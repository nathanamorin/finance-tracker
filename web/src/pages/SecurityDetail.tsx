import { useEffect, useRef, useState } from "react";
import { api, type Holding, type MarketMetadata, type SecurityDetail as Detail, type Transaction } from "../api";
import { humanize, money, moneyCompact, shares, shortDate, timestamp } from "../format";

const pct2 = new Intl.NumberFormat("en-US", { style: "percent", maximumFractionDigits: 2 });

/**
 * Modal detail view for one security: looked-up market data (type, sector,
 * fund breakdowns), the user's positions in it, and recent activity.
 */
export function SecurityDetail({ securityId, holdings, onClose }: { securityId: number; holdings: Holding[]; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  const [detail, setDetail] = useState<Detail>();
  const [txs, setTxs] = useState<Transaction[]>();
  const [error, setError] = useState<string>();
  const [refreshing, setRefreshing] = useState(false);

  useEffect(() => {
    ref.current?.showModal();
  }, []);
  useEffect(() => {
    setDetail(undefined);
    setTxs(undefined);
    api.security(securityId).then(setDetail).catch((e) => setError(e.message));
    api.transactions({ security_id: securityId, limit: 10 }).then((r) => setTxs(r.transactions)).catch(() => setTxs([]));
  }, [securityId]);

  const refresh = () => {
    setRefreshing(true);
    setError(undefined);
    api
      .refreshSecurity(securityId)
      .then(setDetail)
      .catch((e) => setError(e.message))
      .finally(() => setRefreshing(false));
  };

  const positions = holdings.filter((h) => h.security_id === securityId);
  const first = positions[0];
  // Data is kept from the last successful lookup even if a later one failed.
  const md: Partial<MarketMetadata> | undefined = detail?.metadata?.data?.sources?.length ? detail.metadata.data : undefined;
  const symbol = detail?.symbol ?? first?.symbol;
  const name = detail?.name ?? first?.security_name ?? "";

  return (
    <dialog
      ref={ref}
      className="detail"
      onClose={onClose}
      onClick={(e) => {
        if (e.target === ref.current) ref.current?.close(); // backdrop click
      }}
      aria-labelledby="detail-title"
    >
      <div className="detail-body">
        <div className="detail-head">
          <div>
            <h2 id="detail-title">
              {symbol && <span className="detail-symbol">{symbol}</span>}
              {name}
            </h2>
            {md?.name && md.name.toLowerCase() !== name.toLowerCase() && <div className="sub">{md.name}</div>}
            <div className="row" style={{ marginTop: 8 }}>
              {detail && <span className="pill" title="Asset class used for allocation and projections">{detail.asset_class_label}</span>}
              {detail?.asset_class && <span className="pill" title="The source's own classification">{detail.asset_class.replace(/--/g, " · ")}</span>}
              {detail && <span className="pill">{humanize(md?.quote_type ?? detail.security_type)}</span>}
            </div>
          </div>
          <button className="btn" onClick={() => ref.current?.close()} aria-label="Close">✕</button>
        </div>

        {error && <p className="error">{error}</p>}
        {!detail && !error && <p className="muted">Loading…</p>}

        {detail && <LookupStatus detail={detail} refreshing={refreshing} onRefresh={refresh} />}

        {md && <Facts md={md} />}

        {md?.description && <Description text={md.description} />}

        {md?.sectors && md.sectors.length > 0 && (
          <section>
            <h3>Sector weights</h3>
            <div className="bars">
              {md.sectors.map((s) => (
                <div className="bar-row" key={s.name}>
                  <div className="bar-label">
                    <span>{s.name}</span>
                    <span>{pct2.format(s.weight)}</span>
                  </div>
                  <div className="bar-track">
                    <div className="bar-fill" style={{ width: `${Math.min(100, s.weight * 100)}%` }} />
                  </div>
                </div>
              ))}
            </div>
          </section>
        )}

        {md?.top_holdings && md.top_holdings.length > 0 && (
          <section>
            <h3>Top holdings</h3>
            <div className="table-wrap">
              <table>
                <thead>
                  <tr><th>Symbol</th><th>Name</th><th className="num">Weight</th></tr>
                </thead>
                <tbody>
                  {md.top_holdings.map((h, i) => (
                    <tr key={`${h.symbol}-${i}`}>
                      <td><strong>{h.symbol || "—"}</strong></td>
                      <td className="wrap">{h.name}</td>
                      <td className="num">{pct2.format(h.weight)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}

        {positions.length > 0 && (
          <section>
            <h3>Your positions</h3>
            <div className="table-wrap">
              <table>
                <thead>
                  <tr><th>Account</th><th className="num">Shares</th><th className="num">Price</th><th className="num">Value</th><th>As of</th></tr>
                </thead>
                <tbody>
                  {positions.map((h) => (
                    <tr key={`${h.account_id}-${h.unvested}`} className={h.unvested ? "unvested" : undefined}>
                      <td>{h.account_name}{h.unvested && <span className="pill unvested" style={{ marginLeft: 8 }}>Unvested</span>}</td>
                      <td className="num">{shares(h.quantity)}</td>
                      <td className="num">{h.price != null ? money(h.price) : "—"}</td>
                      <td className="num">{money(h.market_value)}</td>
                      <td className="muted">{shortDate(h.as_of_date)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}

        {txs && txs.length > 0 && (
          <section>
            <h3>Recent activity</h3>
            <div className="table-wrap">
              <table>
                <thead>
                  <tr><th>Date</th><th>Type</th><th>Account</th><th className="num">Shares</th><th className="num">Amount</th></tr>
                </thead>
                <tbody>
                  {txs.map((t) => (
                    <tr key={t.id}>
                      <td>{shortDate(t.trade_date)}</td>
                      <td>{humanize(t.type)}</td>
                      <td>{t.account_name}</td>
                      <td className="num">{t.quantity ? shares(t.quantity) : "—"}</td>
                      <td className="num">{money(t.amount)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}
      </div>
    </dialog>
  );
}

function LookupStatus({ detail, refreshing, onRefresh }: { detail: Detail; refreshing: boolean; onRefresh: () => void }) {
  const m = detail.metadata;
  let text: string;
  if (!detail.symbol) text = "No ticker symbol, so there's no market data to look up. The asset class comes from the source and the name.";
  else if (!detail.lookups_enabled) text = "Market data lookups are turned off on this server.";
  else if (!m) text = "Not looked up yet. Lookups run in the background after imports.";
  else if (m.status === "not_found") text = `No market data provider recognised ${m.symbol}${m.error ? ` (${m.error})` : ""}. Checked ${timestamp(m.fetched_at)}.`;
  else {
    const sources = m.data?.sources?.join(", ");
    text = sources ? `Market data from ${sources}, checked ${timestamp(m.fetched_at)}.` : `Lookup failed, last tried ${timestamp(m.fetched_at)}.`;
    if (m.error) text += ` Last problem: ${m.error}.`;
  }
  return (
    <div className="detail-status">
      <span className="sub">{text}</span>
      {detail.symbol && detail.lookups_enabled && (
        <button className="btn" onClick={onRefresh} disabled={refreshing}>
          {refreshing ? "Looking up…" : "Refresh"}
        </button>
      )}
    </div>
  );
}

function Facts({ md }: { md: Partial<MarketMetadata> }) {
  const facts: [string, string | undefined][] = [
    ["Type", md.raw_type],
    ["Exchange", md.exchange],
    ["Sector", md.sector],
    ["Industry", md.industry],
    ["Country", md.country],
    ["Market cap", md.market_cap != null ? moneyCompact(md.market_cap) : undefined],
    ["P/E", md.pe_ratio != null ? md.pe_ratio.toFixed(1) : undefined],
    ["Beta", md.beta != null ? md.beta.toFixed(2) : undefined],
    ["Dividend yield", md.dividend_yield != null ? pct2.format(md.dividend_yield) : undefined],
    ["52-week range", md.week52_low != null && md.week52_high != null ? `${money(md.week52_low)} – ${money(md.week52_high)}` : undefined],
    ["Expense ratio", md.expense_ratio != null ? pct2.format(md.expense_ratio) : undefined],
    ["Net assets", md.net_assets != null ? moneyCompact(md.net_assets) : undefined],
    ["Inception", md.inception_date && /^\d{4}-\d{2}-\d{2}$/.test(md.inception_date) ? shortDate(md.inception_date) : md.inception_date],
    ["FIGI", md.figi],
  ];
  const shown = facts.filter(([, v]) => v);
  if (shown.length === 0) return null;
  return (
    <dl className="facts">
      {shown.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
      {md.website && /^https?:\/\//.test(md.website) && (
        <div>
          <dt>Website</dt>
          <dd><a href={md.website} target="_blank" rel="noreferrer noopener">{md.website.replace(/^https?:\/\/(www\.)?/, "")}</a></dd>
        </div>
      )}
    </dl>
  );
}

function Description({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 320;
  return (
    <section>
      <h3>About</h3>
      <p className="detail-desc">
        {long && !open ? `${text.slice(0, 320).trimEnd()}… ` : `${text} `}
        {long && (
          <button className="linkish" onClick={() => setOpen(!open)}>
            {open ? "Less" : "More"}
          </button>
        )}
      </p>
    </section>
  );
}
