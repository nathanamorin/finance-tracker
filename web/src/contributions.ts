// Contribution aggregation: pure functions over the events returned by
// /api/reports/contributions, unit-tested in contributions.test.ts.

import type { ContributionEvent, ContributionSource } from "./api";

export type Interval = "month" | "quarter" | "year";

/** Period key for a YYYY-MM-DD date: 2026-03, 2026-Q1 or 2026. */
export function periodKey(date: string, interval: Interval): string {
  const y = date.slice(0, 4);
  const m = Number(date.slice(5, 7));
  if (interval === "year") return y;
  if (interval === "quarter") return `${y}-Q${Math.ceil(m / 3)}`;
  return date.slice(0, 7);
}

/** Every period key from first to last inclusive, so the time axis has no gaps. */
export function periodRange(first: string, last: string, interval: Interval): string[] {
  const out: string[] = [];
  let y = Number(first.slice(0, 4));
  let n = interval === "year" ? 0 : interval === "quarter" ? Number(first.slice(6)) : Number(first.slice(5, 7));
  const step = () => {
    const per = interval === "quarter" ? 4 : 12;
    if (interval === "year") y++;
    else if (++n > per) { n = 1; y++; }
  };
  const key = () => (interval === "year" ? `${y}` : interval === "quarter" ? `${y}-Q${n}` : `${y}-${String(n).padStart(2, "0")}`);
  for (let guard = 0; guard < 2000; guard++) {
    const k = key();
    out.push(k);
    if (k >= last) break;
    step();
  }
  return out;
}

export function periodLabel(key: string, interval: Interval): string {
  if (interval === "year") return key;
  if (interval === "quarter") return `${key.slice(5)} ${key.slice(0, 4)}`;
  const [y, m] = key.split("-").map(Number);
  return new Date(y, m - 1, 1).toLocaleDateString("en-US", { month: "short", year: "2-digit" });
}

const round2 = (v: number) => Math.round(v * 100) / 100;

export interface Series { key: string; name: string; color: string }

/** One row per period: period, plus a value per series key. */
export type PeriodRow = { period: string } & Record<string, number | string>;

/** Sum events into periods × series. groupOf maps an event to a series key. */
export function pivot(events: ContributionEvent[], interval: Interval, groupOf: (e: ContributionEvent) => string, keys: string[]): PeriodRow[] {
  if (events.length === 0) return [];
  const periods = periodRange(periodKey(events[0].date, interval), periodKey(events[events.length - 1].date, interval), interval);
  const rows = new Map<string, PeriodRow>(periods.map((p) => [p, Object.fromEntries([["period", p], ...keys.map((k) => [k, 0])]) as PeriodRow]));
  for (const e of events) {
    const row = rows.get(periodKey(e.date, interval));
    const k = groupOf(e);
    if (row && k in row) row[k] = round2((row[k] as number) + e.amount);
  }
  return [...rows.values()];
}

/** Running totals by date: all shown events, and only those counted in net contributions. */
export function cumulative(events: ContributionEvent[]): { date: string; total: number; net: number }[] {
  const out: { date: string; total: number; net: number }[] = [];
  let total = 0;
  let net = 0;
  for (const e of events) {
    total += e.amount;
    if (e.counts_in_net) net += e.amount;
    const pt = { date: e.date, total: round2(total), net: round2(net) };
    if (out.length && out[out.length - 1].date === e.date) out[out.length - 1] = pt;
    else out.push(pt);
  }
  return out;
}

export interface Totals {
  added: number;
  withdrawn: number;
  net: number;
  thisYear: number;
  last12: number;
  count: number;
}

/** Headline totals. `today` is YYYY-MM-DD. */
export function totals(events: ContributionEvent[], today: string): Totals {
  const year = today.slice(0, 4);
  const since = `${Number(year) - 1}${today.slice(4)}`; // same day last year (string math: no time zones)
  const t: Totals = { added: 0, withdrawn: 0, net: 0, thisYear: 0, last12: 0, count: events.length };
  for (const e of events) {
    if (e.amount >= 0) t.added += e.amount;
    else t.withdrawn -= e.amount;
    t.net += e.amount;
    if (e.date.startsWith(year)) t.thisYear += e.amount;
    if (e.date > since && e.date <= today) t.last12 += e.amount;
  }
  for (const k of ["added", "withdrawn", "net", "thisYear", "last12"] as const) t[k] = round2(t[k]);
  return t;
}

export interface Breakdown { key: string; name: string; amount: number; count: number; first: string; last: string }

/** Totals per group, largest first. */
export function breakdown(events: ContributionEvent[], groupOf: (e: ContributionEvent) => string, nameOf: (key: string) => string): Breakdown[] {
  const m = new Map<string, Breakdown>();
  for (const e of events) {
    const k = groupOf(e);
    const b = m.get(k) ?? { key: k, name: nameOf(k), amount: 0, count: 0, first: e.date, last: e.date };
    b.amount += e.amount;
    b.count++;
    if (e.date < b.first) b.first = e.date;
    if (e.date > b.last) b.last = e.date;
    m.set(k, b);
  }
  return [...m.values()].map((b) => ({ ...b, amount: round2(b.amount) })).sort((a, b) => Math.abs(b.amount) - Math.abs(a.amount));
}

/** Sources keep a fixed slot (API order), so a source's color never changes. */
export const sourceColor = (sources: ContributionSource[], id: string) => `var(--series-${sources.findIndex((s) => s.id === id) + 1})`;
