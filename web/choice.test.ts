import { expect, test } from "bun:test";
import { elapsed, preferred, tally, type Vote } from "./src/blind";
import {
  type Need,
  apps,
  benchmarks,
  compare,
  fits,
  identify,
  models,
  suggest,
} from "./src/choice";
import { switchSteps } from "./src/switch";
import { type Hour, residentTitle, slots } from "./src/usage";

const need = (extra: Partial<Need> = {}): Need => ({
  app: "agentsview",
  otherLanguages: false,
  machine: 3,
  archive: 50_000,
  memory: 0,
  ...extra,
});
const model = (title: string) => models.find((m) => m.title === title)!;

test("The suggestion follows language and hardware", () => {
  expect(suggest(need()).title).toBe("Granite 30M");
  // Granite only reads English, and 8B does not fit on the 4 GB T600.
  expect(suggest(need({ otherLanguages: true })).title).toBe(
    "EmbeddingGemma 300M",
  );
  for (const app of Object.keys(apps) as Need["app"][])
    for (const machine of [0, 1, 2, 3]) {
      const pick = suggest(need({ app, machine }));
      expect(pick.offered).toBe(true);
      expect(pick.minutes[machine]).not.toBeNull();
    }
});

test("The suggestion leaves half of this computer's memory free", () => {
  const gib = 2 ** 30;
  const scans = (memory: number) => need({ app: "docbank", memory });
  expect(fits(model("Nemotron 8B"), scans(8 * gib))).toBe(false);
  expect(fits(model("Nemotron 8B"), scans(16 * gib))).toBe(true);
  for (const memory of [1, 2, 8, 16]) {
    const pick = suggest(need({ otherLanguages: true, memory: memory * gib }));
    expect(pick.english).toBe(false);
    if (memory > 1) expect(fits(pick, need({ memory: memory * gib }))).toBe(true);
  }
});

test("A small quality gap is not a difference", () => {
  expect(compare(model("Granite 30M"), model("Qwen3 4B"), need())).toStartWith(
    "About as good",
  );
  expect(
    compare(
      model("Granite 30M"),
      model("Qwen3 4B"),
      need({ otherLanguages: true }),
    ),
  ).toStartWith("Worse");
});

test("Names from Ollama and Hugging Face find the published model", () => {
  for (const [name, title] of [
    ["qwen3-embedding:4b-8k", "Qwen3 4B"],
    ["nomic-embed-text:latest", "Nomic Text v1.5"],
    ["embeddinggemma:300m", "EmbeddingGemma 300M"],
    ["google/embeddinggemma-2", "EmbeddingGemma 2"],
    ["snowflake-arctic-embed2", "Arctic Embed L v2"],
    ["snowflake-arctic-embed:22m", "Arctic Embed XS"],
    ["granite-embedding:30m", "Granite 30M"],
  ])
    expect(identify(name)?.title).toBe(title);
  expect(identify("bge-m3")).toBeUndefined();
});

test("Public scores match the documented table", async () => {
  const doc = await Bun.file(
    `${import.meta.dir}/../docs/benchmarks.md`,
  ).text();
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

test("Only Granite 30M uses each app's built-in server", () => {
  for (const app of Object.keys(apps) as Need["app"][]) {
    const code = (title: string) =>
      switchSteps(app, model(title))
        .map((s) => s.code)
        .join("\n");
    expect(code("Granite 30M")).not.toContain("8421");
    expect(code("Nemotron 1B")).toContain("http://127.0.0.1:8421/v1");
    expect(code("Nemotron 1B")).toContain("2048");
  }
});

test("A blind test needs a lead of two", () => {
  const votes = (...winners: Vote["winner"][]) =>
    winners.map((winner) => ({ query: "", winner, identical: false }));
  expect(preferred(votes(1, 0, 1, null))).toBeNull();
  expect(preferred(votes(1, 1, 0, 1))).toBe(1);
  expect(tally(votes(1, 1, null))).toEqual({ wins: [0, 2], ties: 1 });
});

test("Short index times never read as zero", () => {
  expect([0.2, 33.4, 940, 1450].map(elapsed)).toEqual([
    "1 millisecond",
    "33 milliseconds",
    "940 milliseconds",
    "1.4 seconds",
  ]);
});

test("Usage keeps idle days and counts vectors on the local day", () => {
  const now = new Date(2026, 11, 21, 15, 30);
  const hour = (day: number, at: number, Vectors: number) =>
    ({
      Start: new Date(2026, 11, day, at).getTime() / 1000,
      Clients: { a: { Vectors } },
    }) as unknown as Hour;
  const week = [hour(15, 0, 1), hour(20, 23, 2), hour(21, 0, 4)];
  expect(slots(week, 7, now).map((s) => s.vectors)).toEqual([
    1, 0, 0, 0, 0, 2, 4,
  ]);
  expect(slots([hour(21, 15, 3)], 1, now).at(-1)?.vectors).toBe(3);
});

test("Loaded models show a name, not a file hash", () => {
  expect(residentTitle("/m/granite-embedding-30m-english-f16.gguf")).toBe(
    "Granite 30M",
  );
  expect(residentTitle("/blobs/sha256-2b0cf8")).toBe("Model from Ollama");
  expect(residentTitle("C:\\m\\mine.gguf")).toBe("mine.gguf");
});
