import {
  Area,
  Bar,
  BarChart,
  CartesianGrid,
  ComposedChart,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { AccountRef, IncomeRow, UpcomingVest, ValuePoint } from "./api";
import { BUCKETS, type BucketId, type ProjectionYear } from "./projection";
import { money, moneyCompact, monthLabel, shortDate } from "./format";

const axisProps = {
  stroke: "var(--axis)",
  tick: { fill: "var(--muted)", fontSize: 12 },
  tickLine: false,
} as const;

/** Categorical slot colors (validated palette, fixed order, never cycled). */
const slot = (i: number) => `var(--series-${i + 1})`;
const OTHER_COLOR = "var(--muted)";

interface TipProps {
  active?: boolean;
  label?: string;
  payload?: { name: string; value: number; color: string; dataKey: string }[];
  labelFormat: (l: string) => string;
  total?: boolean;
}

function ChartTooltip({ active, payload, label, labelFormat, total }: TipProps) {
  if (!active || !payload?.length || !label) return null;
  const rows = payload.filter((p) => p.value !== 0 && p.value != null);
  const sum = rows.reduce((s, p) => s + p.value, 0);
  return (
    <div className="chart-tooltip">
      <div className="t-date">{labelFormat(label)}</div>
      {rows.map((p) => (
        <div className="t-row" key={p.dataKey}>
          <span>
            <span className="legend">
              <span className="key" style={{ background: p.color }} />
            </span>
            {p.name}
          </span>
          <strong>{money(p.value)}</strong>
        </div>
      ))}
      {total && rows.length > 1 && (
        <div className="t-row" style={{ borderTop: "1px solid var(--grid)", marginTop: 4, paddingTop: 4 }}>
          <span>Total</span>
          <strong>{money(sum)}</strong>
        </div>
      )}
    </div>
  );
}

/** Account slots: the total area takes slot 1, so accounts start at slot 2.
 *  Order is by account ID, so an account keeps its color across views. */
const MAX_ACCOUNT_LINES = 7;

export function accountColors(accounts: AccountRef[]) {
  const shown = accounts.slice(0, MAX_ACCOUNT_LINES);
  const folded = accounts.slice(MAX_ACCOUNT_LINES);
  return {
    lines: shown.map((a, i) => ({ key: `a${a.id}`, ids: [a.id], name: a.name, color: slot(i + 1) })),
    other: folded.length ? { key: "aother", ids: folded.map((a) => a.id), name: `Other accounts (${folded.length})`, color: OTHER_COLOR } : null,
  };
}

/** Portfolio value (total area) with a thin line per account, plus
 *  cumulative net contributions — all dollars, one axis. */
export function ValueChart({ points, accounts, byAccount }: { points: ValuePoint[]; accounts: AccountRef[]; byAccount: boolean }) {
  if (points.length < 2) return <div className="empty">Not enough history yet.</div>;
  const { lines, other } = accountColors(accounts);
  const series = byAccount && accounts.length > 1 ? [...lines, ...(other ? [other] : [])] : [];
  const data = points.map((p) => {
    const row: Record<string, number | string> = { date: p.date, value: p.value, net_contributions: p.net_contributions };
    for (const s of series) {
      row[s.key] = Math.round(s.ids.reduce((sum, id) => sum + (p.by_account?.[id] ?? 0), 0) * 100) / 100;
    }
    return row;
  });

  return (
    <>
      <div className="legend" style={{ marginBottom: 8 }}>
        <span><span className="key" style={{ background: "var(--series-1)" }} />Total</span>
        {series.map((s) => (
          <span key={s.key}><span className="key" style={{ background: s.color }} />{s.name}</span>
        ))}
        <span style={{ color: "var(--muted)" }}>
          <span className="key dashed" />
          <span style={{ color: "var(--text-2)" }}>Net contributions</span>
        </span>
      </div>
      <div style={{ width: "100%", height: 320 }}>
        <ResponsiveContainer>
          <ComposedChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
            <defs>
              <linearGradient id="valueFill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--series-1)" stopOpacity={0.18} />
                <stop offset="100%" stopColor="var(--series-1)" stopOpacity={0} />
              </linearGradient>
            </defs>
            <CartesianGrid stroke="var(--grid)" vertical={false} />
            <XAxis dataKey="date" {...axisProps} tickFormatter={monthLabel} minTickGap={40} />
            <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={64} />
            <Tooltip content={<ChartTooltip labelFormat={shortDate} />} cursor={{ stroke: "var(--axis)", strokeWidth: 1 }} />
            <Area
              type="linear"
              dataKey="value"
              name="Total"
              stroke="var(--series-1)"
              strokeWidth={2}
              fill="url(#valueFill)"
              activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }}
              isAnimationActive={false}
            />
            {series.map((s) => (
              <Line
                key={s.key}
                type="linear"
                dataKey={s.key}
                name={s.name}
                stroke={s.color}
                strokeWidth={1.5}
                dot={false}
                activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }}
                isAnimationActive={false}
              />
            ))}
            <Line
              type="stepAfter"
              dataKey="net_contributions"
              name="Net contributions"
              stroke="var(--muted)"
              strokeWidth={2}
              strokeDasharray="5 3"
              dot={false}
              activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }}
              isAnimationActive={false}
            />
          </ComposedChart>
        </ResponsiveContainer>
      </div>
    </>
  );
}

/** At most 7 named holdings + "Other" (8 categorical slots, never cycled). */
const MAX_INCOME_SERIES = 7;

/** Pivot income rows into stacked-bar data: top earners by total income
 *  over the shown periods get a slot each; the rest fold into "Other". */
export function pivotIncome(rows: IncomeRow[], lastN = 24) {
  const periods = [...new Set(rows.map((r) => r.period))].sort().slice(-lastN);
  const inRange = new Set(periods);
  const totals = new Map<string, { label: string; name: string; total: number }>();
  for (const r of rows) {
    if (!inRange.has(r.period)) continue;
    const t = totals.get(r.label) ?? { label: r.label, name: r.name, total: 0 };
    t.total += r.amount;
    totals.set(r.label, t);
  }
  const ranked = [...totals.values()].sort((a, b) => b.total - a.total);
  const needsOther = ranked.length > MAX_INCOME_SERIES + 1;
  const named = needsOther ? ranked.slice(0, MAX_INCOME_SERIES) : ranked;
  const namedSet = new Set(named.map((n) => n.label));
  const series = named.map((n, i) => ({ key: n.label, name: n.label, title: n.name, color: slot(i) }));
  if (needsOther) series.push({ key: "__other", name: `Other (${ranked.length - named.length})`, title: "Other holdings", color: OTHER_COLOR });

  const data = periods.map((p) => {
    const row: Record<string, number | string> = { period: p };
    for (const s of series) row[s.key] = 0;
    for (const r of rows) {
      if (r.period !== p) continue;
      const key = namedSet.has(r.label) ? r.label : "__other";
      row[key] = Math.round(((row[key] as number) + r.amount) * 100) / 100;
    }
    return row;
  });
  return { data, series };
}

/** Investment income per month, stacked by holding. */
export function IncomeChart({ rows }: { rows: IncomeRow[] }) {
  const { data, series } = pivotIncome(rows);
  if (data.length === 0) return <div className="empty">No income recorded yet.</div>;
  return (
    <>
      <div className="legend" style={{ marginBottom: 8 }}>
        {series.map((s) => (
          <span key={s.key} title={s.title}><span className="key swatch" style={{ background: s.color }} />{s.name}</span>
        ))}
      </div>
      <div style={{ width: "100%", height: 240 }}>
        <ResponsiveContainer>
          <BarChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }} barCategoryGap={2}>
            <CartesianGrid stroke="var(--grid)" vertical={false} />
            <XAxis dataKey="period" {...axisProps} tickFormatter={(p: string) => monthLabel(`${p}-01`)} minTickGap={24} />
            <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={56} />
            <Tooltip
              content={<ChartTooltip labelFormat={(p) => monthLabel(`${p}-01`)} total />}
              cursor={{ fill: "var(--surface-2)" }}
            />
            {series.map((s, i) => (
              <Bar
                key={s.key}
                dataKey={s.key}
                name={s.name}
                stackId="income"
                fill={s.color}
                // 2px surface gap between stacked segments.
                stroke="var(--surface)"
                strokeWidth={1}
                radius={i === series.length - 1 ? [4, 4, 0, 0] : 0}
                isAnimationActive={false}
              />
            ))}
          </BarChart>
        </ResponsiveContainer>
      </div>
    </>
  );
}

/** Estimated value vesting on each upcoming vest date (pre-tax, at the latest price). */
export function VestChart({ upcoming }: { upcoming: UpcomingVest[] }) {
  const byDate = new Map<string, number>();
  for (const u of upcoming) byDate.set(u.vest_date, (byDate.get(u.vest_date) ?? 0) + u.est_value);
  const data = [...byDate.entries()].map(([date, value]) => ({ date, value: Math.round(value * 100) / 100 }));
  if (data.length === 0) return <div className="empty">No upcoming vests.</div>;
  return (
    <div style={{ width: "100%", height: 220 }}>
      <ResponsiveContainer>
        <BarChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }} barCategoryGap={2}>
          <CartesianGrid stroke="var(--grid)" vertical={false} />
          <XAxis dataKey="date" {...axisProps} tickFormatter={shortDate} />
          <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={56} />
          <Tooltip content={<ChartTooltip labelFormat={shortDate} />} cursor={{ fill: "var(--surface-2)" }} />
          <Bar dataKey="value" name="Est. value vesting" fill="var(--series-1)" radius={[4, 4, 0, 0]} maxBarSize={56} isAnimationActive={false} />
        </BarChart>
      </ResponsiveContainer>
    </div>
  );
}

/** Each bucket owns a fixed categorical slot (BUCKETS order), so its color
 *  never changes when other buckets are empty or hidden. */
export const bucketColor = (id: BucketId) => slot(BUCKETS.findIndex((b) => b.id === id));

const yearLabel = (y: number) => (y === 0 ? "Today" : `Year ${y}`);

function ProjectionTooltip({ active, payload, label, startYear }: { active?: boolean; label?: number; startYear: number; payload?: { payload: ProjectionYear }[] }) {
  if (!active || !payload?.length || label == null) return null;
  const y = payload[0].payload;
  const row = (name: string, color: string, v: number, dashed = false) => (
    <div className="t-row">
      <span><span className="legend"><span className={`key${dashed ? " dashed" : ""}`} style={{ background: dashed ? undefined : color, color }} /></span>{name}</span>
      <strong>{money(v)}</strong>
    </div>
  );
  return (
    <div className="chart-tooltip">
      <div className="t-date">{yearLabel(label)} · {startYear + label}</div>
      {row("Expected rates", "var(--series-2)", y.expected)}
      {row("90th percentile", "var(--series-1)", y.p90)}
      {row("Median", "var(--series-1)", y.p50)}
      {row("10th percentile", "var(--series-1)", y.p10)}
      {row("Contributed", "var(--muted)", y.contributed, true)}
    </div>
  );
}

/** Monte Carlo 10–90% band + median, the expected-rate path, and money put in. */
export function ProjectionChart({ years, startYear }: { years: ProjectionYear[]; startYear: number }) {
  const data = years.map((y) => ({ ...y, band: [y.p10, y.p90] as [number, number] }));
  return (
    <>
      <div className="legend" style={{ marginBottom: 8 }}>
        <span><span className="key" style={{ background: "var(--series-2)" }} />At expected rates</span>
        <span><span className="key" style={{ background: "var(--series-1)" }} />Median outcome</span>
        <span><span className="key swatch" style={{ background: "var(--series-1)", opacity: 0.25 }} />10th–90th percentile</span>
        <span style={{ color: "var(--muted)" }}><span className="key dashed" /><span style={{ color: "var(--text-2)" }}>Total contributed</span></span>
      </div>
      <div style={{ width: "100%", height: 340 }}>
        <ResponsiveContainer>
          <ComposedChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
            <CartesianGrid stroke="var(--grid)" vertical={false} />
            <XAxis dataKey="year" {...axisProps} tickFormatter={(y: number) => (y === 0 ? "Now" : `${startYear + y}`)} minTickGap={32} />
            <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={64} />
            <Tooltip content={<ProjectionTooltip startYear={startYear} />} cursor={{ stroke: "var(--axis)", strokeWidth: 1 }} />
            <Area type="monotone" dataKey="band" stroke="none" fill="var(--series-1)" fillOpacity={0.16} isAnimationActive={false} activeDot={false} />
            <Line type="monotone" dataKey="p50" stroke="var(--series-1)" strokeWidth={2} dot={false} activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
            <Line type="monotone" dataKey="expected" stroke="var(--series-2)" strokeWidth={2} dot={false} activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
            <Line type="stepAfter" dataKey="contributed" stroke="var(--muted)" strokeWidth={2} strokeDasharray="5 3" dot={false} activeDot={false} isAnimationActive={false} />
          </ComposedChart>
        </ResponsiveContainer>
      </div>
    </>
  );
}

/** Expected path, stacked by asset class. */
export function BucketStackChart({ years, startYear, buckets }: { years: ProjectionYear[]; startYear: number; buckets: BucketId[] }) {
  const data = years.map((y) => ({ year: y.year, ...y.byBucket }));
  return (
    <>
      <div className="legend" style={{ marginBottom: 8 }}>
        {buckets.map((id) => (
          <span key={id}><span className="key swatch" style={{ background: bucketColor(id) }} />{BUCKETS.find((b) => b.id === id)!.label}</span>
        ))}
      </div>
      <div style={{ width: "100%", height: 260 }}>
        <ResponsiveContainer>
          <ComposedChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
            <CartesianGrid stroke="var(--grid)" vertical={false} />
            <XAxis dataKey="year" {...axisProps} tickFormatter={(y: number) => (y === 0 ? "Now" : `${startYear + y}`)} minTickGap={32} />
            <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={64} />
            <Tooltip
              content={<ChartTooltip labelFormat={(y) => `${yearLabel(Number(y))} · ${startYear + Number(y)}`} total />}
              cursor={{ stroke: "var(--axis)", strokeWidth: 1 }}
            />
            {buckets.map((id) => (
              <Area
                key={id}
                type="monotone"
                dataKey={id}
                name={BUCKETS.find((b) => b.id === id)!.label}
                stackId="b"
                stroke="var(--surface)"
                strokeWidth={1}
                fill={bucketColor(id)}
                fillOpacity={0.85}
                isAnimationActive={false}
              />
            ))}
          </ComposedChart>
        </ResponsiveContainer>
      </div>
    </>
  );
}

/** Contributions per period, stacked by series; outflows stack below zero. */
export function ContributionBars({ data, series, labelFormat }: { data: Record<string, number | string>[]; series: { key: string; name: string; color: string }[]; labelFormat: (p: string) => string }) {
  if (data.length === 0) return <div className="empty">No contributions recorded yet.</div>;
  return (
    <>
      <div className="legend" style={{ marginBottom: 8 }}>
        {series.map((s) => (
          <span key={s.key}><span className="key swatch" style={{ background: s.color }} />{s.name}</span>
        ))}
      </div>
      <div style={{ width: "100%", height: 300 }}>
        <ResponsiveContainer>
          <BarChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }} barCategoryGap={2} stackOffset="sign">
            <CartesianGrid stroke="var(--grid)" vertical={false} />
            <XAxis dataKey="period" {...axisProps} tickFormatter={labelFormat} minTickGap={24} />
            <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={64} />
            <Tooltip content={<ChartTooltip labelFormat={labelFormat} total />} cursor={{ fill: "var(--surface-2)" }} />
            {series.map((s) => (
              <Bar key={s.key} dataKey={s.key} name={s.name} stackId="c" fill={s.color} stroke="var(--surface)" strokeWidth={1} maxBarSize={56} isAnimationActive={false} />
            ))}
          </BarChart>
        </ResponsiveContainer>
      </div>
    </>
  );
}

/** Running total of contributions; the dashed line is the part counted in net contributions. */
export function CumulativeContributions({ points, showNet }: { points: { date: string; total: number; net: number }[]; showNet: boolean }) {
  if (points.length < 2) return <div className="empty">Not enough history yet.</div>;
  return (
    <>
      <div className="legend" style={{ marginBottom: 8 }}>
        <span><span className="key" style={{ background: "var(--series-1)" }} />{showNet ? "All sources shown" : "Net contributions"}</span>
        {showNet && (
          <span style={{ color: "var(--muted)" }}><span className="key dashed" /><span style={{ color: "var(--text-2)" }}>Counted in net contributions</span></span>
        )}
      </div>
      <div style={{ width: "100%", height: 260 }}>
        <ResponsiveContainer>
          <ComposedChart data={points} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
            <defs>
              <linearGradient id="cumFill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--series-1)" stopOpacity={0.18} />
                <stop offset="100%" stopColor="var(--series-1)" stopOpacity={0} />
              </linearGradient>
            </defs>
            <CartesianGrid stroke="var(--grid)" vertical={false} />
            <XAxis dataKey="date" {...axisProps} tickFormatter={monthLabel} minTickGap={40} />
            <YAxis {...axisProps} axisLine={false} tickFormatter={moneyCompact} width={64} />
            <Tooltip content={<ChartTooltip labelFormat={shortDate} />} cursor={{ stroke: "var(--axis)", strokeWidth: 1 }} />
            <Area type="stepAfter" dataKey="total" name={showNet ? "All sources" : "Net contributions"} stroke="var(--series-1)" strokeWidth={2} fill="url(#cumFill)" activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
            {showNet && (
              <Line type="stepAfter" dataKey="net" name="Counted in net" stroke="var(--muted)" strokeWidth={2} strokeDasharray="5 3" dot={false} activeDot={{ r: 4, stroke: "var(--surface)", strokeWidth: 2 }} isAnimationActive={false} />
            )}
          </ComposedChart>
        </ResponsiveContainer>
      </div>
    </>
  );
}
