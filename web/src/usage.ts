import { identify } from "./choice";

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
export type Slot = { start: Date; vectors: number };

export function byClient(hours: Hour[]): [string, Use][] {
  const totals = new Map<string, Use>();
  for (const hour of hours)
    for (const [name, use] of Object.entries(hour.Clients)) {
      const total = totals.get(name);
      if (!total) totals.set(name, { ...use });
      else for (const key of Object.keys(use) as (keyof Use)[]) total[key] += use[key];
    }
  return [...totals].sort((a, b) => b[1].Vectors - a[1].Vectors);
}

// One slot per hour for a day, one per local calendar day beyond that.
// Idle slots stay in, so a gap in the chart is a gap in use.
export function slots(hours: Hour[], days: number, now: Date): Slot[] {
  const hourly = days === 1;
  const slots: Slot[] = [];
  for (let i = hourly ? 23 : days - 1; i >= 0; i--) {
    const start = new Date(now);
    if (hourly) start.setHours(now.getHours() - i, 0, 0, 0);
    else {
      start.setHours(0, 0, 0, 0);
      start.setDate(start.getDate() - i);
    }
    slots.push({ start, vectors: 0 });
  }
  for (const hour of hours) {
    const at = hour.Start * 1000;
    const slot = slots.filter((s) => s.start.getTime() <= at).at(-1);
    if (slot)
      for (const use of Object.values(hour.Clients)) slot.vectors += use.Vectors;
  }
  return slots;
}

// Loaded models are known by the file they came from. Ollama names its files
// by hash, which tells a person nothing.
export function residentTitle(path: string): string {
  const file = path.split(/[\\/]/).pop()!;
  return (
    identify(path)?.title ??
    (file.startsWith("sha256-") ? "Model from Ollama" : file)
  );
}
