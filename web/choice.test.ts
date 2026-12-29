import { expect, test } from "bun:test";
import { benchmarks, copyOf, models } from "./src/choice";
import type { Setup } from "./src/api";
import { elapsed, onlyIn } from "./src/results";
import { type Hour, axis, buckets } from "./src/usage";

const model = (title: string) => models.find((m) => m.title === title)!;

test("Only Ollama's copy of the measured build saves a download", () => {
  const setup = (Title: string, Bytes: number) =>
    ({ Ollama: [{ Reference: "ollama:x", Title, Bytes }] }) as Setup;
  const qwen = model("Qwen3 4B");
  expect(copyOf(qwen, [], setup("Qwen3 4B", 2_497_000_000))).toEqual({
    reference: "ollama:x",
    from: "ollama",
  });
  // Ollama's EmbeddingGemma is a larger file that llama.cpp cannot load.
  expect(
    copyOf(
      model("EmbeddingGemma 300M"),
      [],
      setup("EmbeddingGemma 300M", 622_000_000),
    ),
  ).toBeUndefined();
  expect(
    copyOf(qwen, [{ Name: "own", Title: "Qwen3 4B", Cached: true }], undefined),
  ).toEqual({ reference: "own", from: "kennembed" });
});

test("Public scores match the documented table", async () => {
  const doc = await Bun.file(`${import.meta.dir}/../docs/benchmarks.md`).text();
  const rows = doc
    .split("\n")
    .filter((line) => /^\|.*\| *(\d|\|)/.test(line))
    .map((line) => line.split("|").slice(2, 5).map(parseFloat));
  expect(rows).toEqual(
    models.map((m) =>
      Object.keys(benchmarks).map(
        (name) => m.general[name as keyof typeof benchmarks] ?? NaN,
      ),
    ),
  );
});

test("A result is marked when no other model found it", () => {
  const hits = [
    [1, 2],
    [2, 3],
    [2, 1],
  ];
  expect(
    hits.map((h, side) => h.filter((hit) => onlyIn(hits, side, hit))),
  ).toEqual([[], [3], []]);
});

test("Short index times never read as zero", () => {
  expect([0.2, 33.4, 940, 1450].map(elapsed)).toEqual([
    "1 millisecond",
    "33 milliseconds",
    "940 milliseconds",
    "1.4 seconds",
  ]);
});

test("24 hours includes all UTC records in a fractional-offset zone", () => {
  const tz = process.env.TZ;
  try {
    process.env.TZ = "Asia/Kathmandu";
    const now = new Date("2026-12-21T10:50:00Z");
    const hours = Array.from(
      { length: 24 },
      (_, i) =>
        ({
          Start: Date.UTC(2026, 11, 20, 11 + i) / 1000,
          GPUTimeMS: 1000,
        }) as Hour,
    );
    const day = buckets(hours, 1, "gpu", now);
    expect(day.map((b) => b.values.gpu)).toEqual(Array(24).fill(1));
    expect(day.at(-1)!.start.toISOString()).toBe("2026-12-21T10:00:00.000Z");
    expect(day.at(-1)!.start.getMinutes()).toBe(45);
  } finally {
    if (tz === undefined) delete process.env.TZ;
    else process.env.TZ = tz;
  }
});

test("Seven days show every hour and longer periods show days", () => {
  const now = new Date(2026, 11, 21, 15, 59);
  const hour = (day: number, at: number, Vectors: number) =>
    ({
      Start: Math.ceil(+new Date(2026, 11, day, at) / 3_600_000) * 3600,
      GPUTimeMS: 2000,
      Clients: {
        "agentsview / A": { Vectors, Tokens: 10 },
        "agentsview / B": { Vectors, Tokens: 10 },
        "kata / A": { Vectors: 1, Tokens: 10 },
      },
    }) as unknown as Hour;
  const hours = [hour(15, 0, 1), hour(20, 23, 2), hour(21, 15, 4)];
  const week = buckets(hours, 7, "texts", now);
  expect(week.length).toBe(7 * 24);
  expect(week[0].values).toEqual({ agentsview: 2, kata: 1 });
  expect(week[6 * 24 - 1].values).toEqual({ agentsview: 4, kata: 1 });
  expect(week[6 * 24 + 15].values).toEqual({ agentsview: 8, kata: 1 });

  const day = buckets(hours, 1, "gpu", now);
  expect(day.length).toBe(24);
  expect(day.at(-1)!.values).toEqual({ gpu: 2 });

  const month = buckets(hours, 30, "tokens", now);
  expect(month.length).toBe(30);
  expect(month.at(-1)!.values).toEqual({ agentsview: 20, kata: 10 });
});

test("The axis rounds up in even steps", () => {
  expect(axis(12_741)).toEqual({ step: 5000, max: 15_000 });
  expect(axis(3)).toEqual({ step: 1, max: 3 });
  expect(axis(0)).toEqual({ step: 1, max: 1 });
});
