import { describe, expect, it } from "vitest";
import type { ContributionEvent } from "./api";
import { breakdown, cumulative, periodKey, periodRange, pivot, totals } from "./contributions";

// FAKE DATA: invented events.
const ev = (date: string, amount: number, source = "bank_transfer", counts_in_net = true, account_id = 1): ContributionEvent => ({
  date, amount, source, counts_in_net, account_id, account_name: `Acct ${account_id}`, account_type: "unknown", description: "", kind: "transaction",
});

describe("periods", () => {
  it("keys dates by interval", () => {
    expect(periodKey("2026-05-14", "month")).toBe("2026-05");
    expect(periodKey("2026-05-14", "quarter")).toBe("2026-Q2");
    expect(periodKey("2026-12-31", "quarter")).toBe("2026-Q4");
    expect(periodKey("2026-05-14", "year")).toBe("2026");
  });
  it("fills gaps across year ends", () => {
    expect(periodRange("2025-11", "2026-02", "month")).toEqual(["2025-11", "2025-12", "2026-01", "2026-02"]);
    expect(periodRange("2025-Q4", "2026-Q2", "quarter")).toEqual(["2025-Q4", "2026-Q1", "2026-Q2"]);
    expect(periodRange("2024", "2026", "year")).toEqual(["2024", "2025", "2026"]);
    expect(periodRange("2026-03", "2026-03", "month")).toEqual(["2026-03"]);
  });
});

describe("aggregation", () => {
  const events = [
    ev("2025-11-03", 500),
    ev("2026-01-10", 500),
    ev("2026-01-20", -200, "withdrawal"),
    ev("2026-03-31", 1000, "plan_summary", false, 2),
    ev("2026-03-31", 250, "payroll"),
  ];
  it("pivots into contiguous periods", () => {
    const rows = pivot(events, "month", (e) => e.source, ["bank_transfer", "withdrawal", "plan_summary", "payroll"]);
    expect(rows.map((r) => r.period)).toEqual(["2025-11", "2025-12", "2026-01", "2026-02", "2026-03"]);
    expect(rows[2]).toMatchObject({ bank_transfer: 500, withdrawal: -200 });
    expect(rows[1]).toMatchObject({ bank_transfer: 0 });
    expect(rows[4]).toMatchObject({ plan_summary: 1000, payroll: 250 });
  });
  it("accumulates total and counted net separately, one point per date", () => {
    const c = cumulative(events);
    expect(c.map((p) => p.date)).toEqual(["2025-11-03", "2026-01-10", "2026-01-20", "2026-03-31"]);
    expect(c[3]).toEqual({ date: "2026-03-31", total: 2050, net: 1050 });
  });
  it("computes headline totals", () => {
    expect(totals(events, "2026-06-30")).toEqual({ added: 2250, withdrawn: 200, net: 2050, thisYear: 1550, last12: 2050, count: 5 });
    expect(totals(events, "2026-12-01").last12).toBe(1550); // Nov 3 2025 drops out
  });
  it("breaks down by group, largest first", () => {
    const b = breakdown(events, (e) => e.source, (k) => k.toUpperCase());
    expect(b[0]).toMatchObject({ key: "bank_transfer", amount: 1000, count: 2, first: "2025-11-03", last: "2026-01-10" });
    expect(b.map((x) => x.key)).toEqual(["bank_transfer", "plan_summary", "payroll", "withdrawal"]);
  });
});
