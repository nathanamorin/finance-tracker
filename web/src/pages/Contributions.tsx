import { useEffect, useMemo, useState } from "react";
import { api, type ContributionEvent, type Contributions as Data } from "../api";
import { ContributionBars, CumulativeContributions } from "../charts";
import { breakdown, cumulative, type Interval, periodLabel, pivot, sourceColor, totals } from "../contributions";
import { humanize, money, moneyWhole, percent, shortDate } from "../format";

const INTERVALS: Interval[] = ["month", "quarter", "year"];
const MAX_ACCOUNT_SERIES = 7; // + "Other accounts": 8 categorical slots, never cycled
const PAGE = 50;

const todayISO = () => {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};

export function Contributions() {
  const [data, setData] = useState<Data>();
  const [error, setError] = useState<string>();
  const [accountId, setAccountId] = useState(0);
  const [interval, setInterval] = useState<Interval>("month");
  const [groupBy, setGroupBy] = useState<"source" | "account">("source");
  const [includeUncounted, setIncludeUncounted] = useState(true);
  const [table, setTable] = useState(false);
  const [listSource, setListSource] = useState("");
  const [shown, setShown] = useState(PAGE);

  useEffect(() => {
    api.contributions().then(setData).catch((e) => setError(e.message));
  }, []);

  const sources = data?.sources ?? [];
  const sourceName = (id: string) => sources.find((s) => s.id === id)?.label ?? humanize(id);
  const hasUncounted = !!data?.events.some((e) => !e.counts_in_net);

  // Accounts that have any events, by ID so each keeps its color.
  const accounts = useMemo(() => {
    const m = new Map<number, string>();
    for (const e of data?.events ?? []) m.set(e.account_id, e.account_name);
    return [...m.entries()].sort((a, b) => a[0] - b[0]).map(([id, name]) => ({ id, name }));
  }, [data]);

  const events = useMemo(
    () => (data?.events ?? []).filter((e) => (!accountId || e.account_id === accountId) && (includeUncounted || e.counts_in_net)),
    [data, accountId, includeUncounted],
  );

  const t = useMemo(() => totals(events, todayISO()), [events]);

  // Chart series: fixed slot per source, or per account (by ID) with overflow folded.
  const { series, groupOf } = useMemo(() => {
    if (groupBy === "account") {
      const named = accounts.slice(0, accounts.length > MAX_ACCOUNT_SERIES + 1 ? MAX_ACCOUNT_SERIES : accounts.length);
      const namedIds = new Set(named.map((a) => a.id));
      const series = named.map((a, i) => ({ key: `a${a.id}`, name: a.name, color: `var(--series-${i + 1})` }));
      if (named.length < accounts.length) series.push({ key: "aother", name: `Other accounts (${accounts.length - named.length})`, color: "var(--muted)" });
      return { series, groupOf: (e: ContributionEvent) => (namedIds.has(e.account_id) ? `a${e.account_id}` : "aother") };
    }
    const present = new Set(events.map((e) => e.source));
    const series = sources.filter((s) => present.has(s.id)).map((s) => ({ key: s.id, name: s.label, color: sourceColor(sources, s.id) }));
    return { series, groupOf: (e: ContributionEvent) => e.source };
  }, [groupBy, accounts, sources, events]);

  const rows = useMemo(() => pivot(events, interval, groupOf, series.map((s) => s.key)), [events, interval, groupOf, series]);
  const cum = useMemo(() => cumulative(events), [events]);
  const bySource = useMemo(() => breakdown(events, (e) => e.source, sourceName), [events, sources]);
  const byAccount = useMemo(() => breakdown(events, (e) => String(e.account_id), (k) => accounts.find((a) => String(a.id) === k)?.name ?? k), [events, accounts]);
  const yearly = useMemo(() => pivot(events, "year", (e) => e.source, sources.map((s) => s.id)), [events, sources]);
  const listed = useMemo(() => [...events].reverse().filter((e) => !listSource || e.source === listSource), [events, listSource]);

  if (error) return <p className="error">{error}</p>;
  if (!data) return <p className="muted">Loading…</p>;
  if (data.events.length === 0) {
    return (
      <div className="card empty">
        <h2>No contributions yet</h2>
        <p>Import a file with deposits, withdrawals or transfers (e.g. a Vanguard transaction download) or a 401(k) fund summary.</p>
      </div>
    );
  }

  const label = (p: string) => periodLabel(p, interval);
  const inflowTotal = bySource.filter((b) => b.amount > 0).reduce((s, b) => s + b.amount, 0);
  const yearSources = sources.filter((s) => events.some((e) => e.source === s.id));

  return (
    <>
      <div className="controls">
        <select value={accountId} onChange={(e) => { setAccountId(Number(e.target.value)); setShown(PAGE); }} aria-label="Account">
          <option value={0}>All accounts</option>
          {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
        </select>
        {hasUncounted && (
          <label className="toggle" title="401(k) contributions derived from fund summaries, and vested RSUs. Neither is part of net contributions elsewhere.">
            <input type="checkbox" checked={includeUncounted} onChange={(e) => setIncludeUncounted(e.target.checked)} />
            Include 401(k) summaries & vested RSUs
          </label>
        )}
      </div>

      <div className="tiles">
        <div className="tile">
          <div className="label">Added</div>
          <div className="value">{moneyWhole(t.added)}</div>
          <div className="hint">{t.count} entries{events.length ? ` since ${shortDate(events[0].date)}` : ""}</div>
        </div>
        <div className="tile">
          <div className="label">Withdrawn</div>
          <div className="value">{moneyWhole(t.withdrawn)}</div>
          <div className="hint">withdrawals and transfers out</div>
        </div>
        <div className="tile">
          <div className="label">Net added</div>
          <div className="value">{moneyWhole(t.net)}</div>
          <div className="hint">{includeUncounted && hasUncounted ? "incl. 401(k) summaries & RSUs" : "matches the dashboard's net contributions"}</div>
        </div>
        <div className="tile">
          <div className="label">This year</div>
          <div className="value">{moneyWhole(t.thisYear)}</div>
          <div className="hint">net, since Jan 1</div>
        </div>
        <div className="tile">
          <div className="label">Last 12 months</div>
          <div className="value">{moneyWhole(t.last12)}</div>
          <div className="hint">{money(t.last12 / 12)} a month on average</div>
        </div>
      </div>

      <div className="card">
        <div className="card-head">
          <div>
            <h2>Contributions per {interval}</h2>
            <div className="sub">Money in stacks above zero, money out below · by {groupBy}</div>
          </div>
          <div className="controls" style={{ margin: 0 }}>
            <div className="seg" role="group" aria-label="Group by">
              {(["source", "account"] as const).map((g) => (
                <button key={g} aria-pressed={groupBy === g} onClick={() => setGroupBy(g)}>By {g}</button>
              ))}
            </div>
            <div className="seg" role="group" aria-label="Interval">
              {INTERVALS.map((i) => (
                <button key={i} aria-pressed={interval === i} onClick={() => setInterval(i)}>{humanize(i)}</button>
              ))}
            </div>
            <button className="btn" onClick={() => setTable((v) => !v)}>{table ? "Chart" : "Table"}</button>
          </div>
        </div>
        {table ? (
          <div className="table-wrap" style={{ maxHeight: 340 }}>
            <table>
              <thead>
                <tr><th>Period</th>{series.map((s) => <th key={s.key} className="num">{s.name}</th>)}<th className="num">Net</th></tr>
              </thead>
              <tbody>
                {[...rows].reverse().map((r) => (
                  <tr key={r.period}>
                    <td>{label(r.period)}</td>
                    {series.map((s) => <td key={s.key} className="num">{(r[s.key] as number) ? money(r[s.key] as number) : "—"}</td>)}
                    <td className="num"><strong>{money(series.reduce((sum, s) => sum + (r[s.key] as number), 0))}</strong></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <ContributionBars data={rows} series={series} labelFormat={label} />
        )}
      </div>

      <div className="card">
        <div className="card-head">
          <div>
            <h2>Cumulative contributions</h2>
            <div className="sub">Running total of money added, less money taken out</div>
          </div>
        </div>
        <CumulativeContributions points={cum} showNet={includeUncounted && hasUncounted} />
      </div>

      <div className="grid-2 even">
        <div className="card">
          <div className="card-head"><h2>Where it came from</h2><span className="sub">share of money added</span></div>
          <div className="bars">
            {bySource.map((b) => (
              <div className="bar-row" key={b.key} title={sources.find((s) => s.id === b.key)?.note}>
                <div className="bar-label">
                  <span>
                    <span className="inline-swatch" style={{ background: sourceColor(sources, b.key) }} />
                    {b.name} <span className="muted">· {b.count}</span>
                  </span>
                  <span>{money(b.amount)}{b.amount > 0 && inflowTotal ? ` · ${percent(b.amount / inflowTotal)}` : ""}</span>
                </div>
                <div className="bar-track">
                  <div className="bar-fill" style={{ width: `${inflowTotal ? Math.min(100, (Math.abs(b.amount) / inflowTotal) * 100) : 0}%`, background: sourceColor(sources, b.key) }} />
                </div>
              </div>
            ))}
          </div>
        </div>
        <div className="card">
          <div className="card-head"><h2>By account</h2><span className="sub">net added</span></div>
          <div className="table-wrap">
            <table>
              <thead><tr><th>Account</th><th className="num">Net</th><th className="num">Entries</th><th className="hide-sm">Span</th></tr></thead>
              <tbody>
                {byAccount.map((b) => (
                  <tr key={b.key}>
                    <td>{b.name}</td>
                    <td className="num">{money(b.amount)}</td>
                    <td className="num">{b.count}</td>
                    <td className="muted wrap hide-sm" style={{ minWidth: 120 }}>{shortDate(b.first)} – {shortDate(b.last)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div className="card">
        <div className="card-head"><h2>By year</h2><span className="sub">net per source</span></div>
        <div className="table-wrap">
          <table>
            <thead>
              <tr><th>Year</th>{yearSources.map((s) => <th key={s.id} className="num">{s.label}</th>)}<th className="num">Net</th></tr>
            </thead>
            <tbody>
              {[...yearly].reverse().map((r) => (
                <tr key={r.period}>
                  <td>{r.period}</td>
                  {yearSources.map((s) => <td key={s.id} className="num">{(r[s.id] as number) ? money(r[s.id] as number) : "—"}</td>)}
                  <td className="num"><strong>{money(yearSources.reduce((sum, s) => sum + (r[s.id] as number), 0))}</strong></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      <div className="card">
        <div className="card-head">
          <div><h2>Every contribution</h2><div className="sub">{listed.length} entries, newest first</div></div>
          <select value={listSource} onChange={(e) => { setListSource(e.target.value); setShown(PAGE); }} aria-label="Source">
            <option value="">All sources</option>
            {yearSources.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}
          </select>
        </div>
        <div className="table-wrap">
          <table>
            <thead><tr><th>Date</th><th>Source</th><th className="hide-sm">Account</th><th className="hide-sm">Description</th><th className="num">Amount</th></tr></thead>
            <tbody>
              {listed.slice(0, shown).map((e, i) => (
                <tr key={`${e.kind}-${e.transaction_id ?? i}-${e.date}`}>
                  <td>{shortDate(e.date)}</td>
                  <td className="src">
                    <span className="inline-swatch" style={{ background: sourceColor(sources, e.source) }} />
                    {sourceName(e.source)}
                    {!e.counts_in_net && <span className="pill" style={{ marginLeft: 6 }} title="Not part of net contributions elsewhere">not in net</span>}
                  </td>
                  <td className="hide-sm">{e.account_name}</td>
                  <td className="wrap muted hide-sm">{e.description}</td>
                  <td className={`num ${e.amount > 0 ? "pos" : ""}`}>{money(e.amount)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {listed.length > shown && (
          <div className="pager"><button className="btn" onClick={() => setShown((n) => n + PAGE)}>Show {Math.min(PAGE, listed.length - shown)} more</button></div>
        )}
      </div>

      <div className="card">
        <h2 style={{ marginBottom: 8 }}>How sources are identified</h2>
        <ul className="sub" style={{ margin: 0, paddingLeft: 18 }}>
          {sources.map((s) => (
            <li key={s.id}><strong>{s.label}:</strong> {s.note}</li>
          ))}
          <li>Methods come from each transaction's type and description, so they're only as specific as the source file.</li>
        </ul>
        {data.notes.length > 0 && (
          <div className="notice"><ul>{data.notes.map((n) => <li key={n}>{n}</li>)}</ul></div>
        )}
      </div>
    </>
  );
}
