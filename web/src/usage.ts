export type Use = {
  Requests: number;
  Failed: number;
  Inputs: number;
  Tokens: number;
  Vectors: number;
  VectorBytes: number;
  LatencyMS: number;
};
export type Hour = {
  Start: number;
  CPUSeconds: number;
  PeakRSS: number;
  PeakVRAM: number;
  GPUTimeMS: number;
  Clients: Record<string, Use>;
};
export type Activity = {
  Warning: string;
  Now: { RSS: number; GPUPercent: number | null; VRAM: number | null };
  Hours: Hour[];
  Resident: { Model: string; Device: string; Dimensions: number }[];
};

// Fixed order, so an app keeps its color when others come and go.
export const clientNames: Record<string, string> = {
  agentsview: "AgentsView",
  msgvault: "msgvault",
  docbank: "Docbank",
  kata: "Kata",
  forge: "Forge",
  benchmark: "Comparisons",
  other: "Other clients",
};
export const clientOf = (key: string) => key.split(" / ")[0];

export type Metric = "texts" | "tokens" | "gpu";
export type Bucket = { start: Date; end: Date; values: Record<string, number> };

export function byClient(hours: Hour[]): [string, Use][] {
  const totals = new Map<string, Use>();
  for (const hour of hours)
    for (const [name, use] of Object.entries(hour.Clients)) {
      const total = totals.get(name);
      if (!total) totals.set(name, { ...use });
      else
        for (const key of Object.keys(use) as (keyof Use)[])
          total[key] += use[key];
    }
  return [...totals].sort((a, b) => b[1].Vectors - a[1].Vectors);
}

const HOUR = 3_600_000;

// Follows AgentsView: hours up to 14 days, local calendar days beyond. A day
// view covers the last 24 hours, longer ones whole days through tonight.
export function buckets(
  hours: Hour[],
  days: number,
  metric: Metric,
  now: Date,
): Bucket[] {
  const out: Bucket[] = [];
  const day = (offset: number) =>
    new Date(now.getFullYear(), now.getMonth(), now.getDate() + offset);
  if (days > 14)
    for (let i = 1 - days; i <= 0; i++)
      out.push({ start: day(i), end: day(i + 1), values: {} });
  else {
    // Stored records start on UTC hours, even when local midnight falls
    // between two records. Include the first record in each local date range.
    const end = days === 1 ? (Math.floor(+now / HOUR) + 1) * HOUR : +day(1);
    const start =
      days === 1 ? end - 24 * HOUR : Math.ceil(+day(1 - days) / HOUR) * HOUR;
    for (let at = start; at < end; at += HOUR)
      out.push({ start: new Date(at), end: new Date(at + HOUR), values: {} });
  }
  for (const hour of hours) {
    const at = hour.Start * 1000;
    const values = out.find((b) => +b.start <= at && at < +b.end)?.values;
    if (!values) continue;
    if (metric === "gpu") {
      // GPU batches can mix apps, so their time has no owner.
      values.gpu = (values.gpu ?? 0) + hour.GPUTimeMS / 1000;
      continue;
    }
    for (const [key, use] of Object.entries(hour.Clients)) {
      const client = clientOf(key);
      const value = metric === "tokens" ? use.Tokens : use.Vectors;
      values[client] = (values[client] ?? 0) + value;
    }
  }
  return out;
}

// The same rounded axis AgentsView draws: about four steps of 1, 2 or 5.
export function axis(most: number): { step: number; max: number } {
  if (most <= 0) return { step: 1, max: 1 };
  const base = 10 ** Math.floor(Math.log10(most / 4));
  const step = Math.max(
    base * [1, 2, 5, 10].find((m) => most / 4 / base <= m)!,
    1,
  );
  return { step, max: Math.ceil(most / step) * step };
}
