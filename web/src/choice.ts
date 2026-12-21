import data from "./published.json";

export type App = "agentsview" | "msgvault" | "docbank" | "kata";
type Set = "sessions" | "mail" | "long" | "languages" | "scans";
export type Model = (typeof data.models)[number];

export const models: Model[] = data.models;
export const method =
  "https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md";

// Public leaderboards rank the original weights on meaning alone. Kenn apps
// run compressed weights and add keyword search, so only the tests above
// decide the suggestion. A null score was never published for that model.
export type Benchmark = "lmeb" | "rteb" | "mteb";
export const benchmarks: Record<
  Benchmark,
  { label: string; about: string; link: string }
> = {
  lmeb: {
    label: "LMEB",
    about:
      "Recalling facts from long conversations, documents and past work. 22 English datasets, published in 2026.",
    link: "https://arxiv.org/abs/2603.12572",
  },
  rteb: {
    label: "RTEB",
    about:
      "Search over law, finance, code and health text. The 17 public datasets from a benchmark presented at NeurIPS 2026.",
    link: "https://huggingface.co/blog/rteb",
  },
  mteb: {
    label: "MTEB",
    about:
      "The most widely reported benchmark. The 10 search datasets in its English v2 set.",
    link: "https://huggingface.co/spaces/mteb/leaderboard",
  },
};

export const machines = [
  "AMD EPYC 7763, one CPU core",
  "NVIDIA T600, 4 GB",
  "NVIDIA RTX A4000, 16 GB",
  "Apple M4, 24 GB",
];

type Workload = {
  label: string;
  items: string;
  sets: Set[];
  // Completes "About as good at ...".
  task: string;
  evidence: string;
  archive: number;
};

export const apps: Record<App, Workload> = {
  agentsview: {
    label: "AgentsView",
    items: "messages",
    sets: ["sessions"],
    task: "finding coding sessions",
    evidence: "60 searches over 1,000 real coding sessions",
    archive: 50_000,
  },
  msgvault: {
    label: "msgvault",
    items: "messages",
    sets: ["mail"],
    task: "finding email",
    evidence: "60 searches over 500 Enron emails",
    archive: 100_000,
  },
  docbank: {
    label: "Docbank",
    items: "passages",
    sets: ["long", "scans"],
    task: "finding documents",
    evidence: "110 searches over long documents and scanned pages",
    archive: 50_000,
  },
  kata: {
    label: "Kata",
    items: "issues",
    sets: ["sessions", "mail", "long", "languages", "scans"],
    task: "search overall",
    evidence:
      "470 searches across all five published sets, none of them issue trackers",
    archive: 5_000,
  },
};

const multilingual = {
  task: "search in other languages",
  evidence: "240 searches in six languages",
};

export type Need = {
  app: App;
  otherLanguages: boolean;
  machine: number;
  archive: number;
  // Bytes a model may use on this computer. Zero when unknown, or when the
  // person is looking at another machine's costs.
  memory: number;
};

export function workload(need: Need) {
  return need.otherLanguages
    ? { ...apps[need.app], ...multilingual, sets: ["languages"] as Set[] }
    : apps[need.app];
}

function average(scores: Record<Set, number>, need: Need) {
  const { sets } = workload(need);
  return sets.reduce((sum, set) => sum + scores[set], 0) / sets.length;
}
export const quality = (model: Model, need: Need) =>
  average(model.quality, need);
export const keywordQuality = (need: Need) => average(data.keyword, need);

// Losing the right answer completely in 2 of 60 searches moves the score by
// 0.033, so a smaller gap than this is within what these sets can measure.
export const CLOSE = 0.03;
const close = (gap: number) => gap <= CLOSE + 1e-9;

// Published times and vector sizes scale with the archive. Null means the
// model did not fit on that machine.
export const minutes = (model: Model, need: Need) => {
  const time = model.minutes[need.machine];
  return time == null ? null : (time * need.archive) / 50_000;
};
export const indexBytes = (dimensions: number, archive: number) =>
  dimensions * 4 * archive;
export const memoryBytes = (model: Model, need: Need) => {
  const mebibytes = model.memory[need.machine];
  return mebibytes == null ? null : mebibytes * 1_048_576;
};

// A search model runs beside everything else on the computer, so it should
// leave at least half of the memory free.
export function fits(model: Model, need: Need): boolean {
  const memory = memoryBytes(model, need);
  if (memory == null) return false;
  return !need.memory || memory <= need.memory / 2;
}

// The fastest model Kenn apps offer whose quality is close to the best of them.
export function suggest(need: Need): Model {
  const readable = models.filter(
    (m) => m.offered && !(need.otherLanguages && m.english),
  );
  const fitting = readable.filter((m) => fits(m, need));
  // Nothing fits on a very small computer, so name the one that comes closest.
  if (!fitting.length)
    return readable.reduce((a, b) => (b.download < a.download ? b : a));
  const best = Math.max(...fitting.map((m) => quality(m, need)));
  return fitting
    .filter((m) => close(best - quality(m, need)))
    .reduce((a, b) => (minutes(b, need)! < minutes(a, need)! ? b : a));
}

// Apps report Ollama tags and Hugging Face names for the same weights.
export function identify(name: string): Model | undefined {
  const exact = models.find((m) => m.name === name);
  if (exact) return exact;
  const patterns: [RegExp, string][] = [
    [/nomic-embed-text/i, "Nomic Text v1.5"],
    [/granite-embedding[:-]30m/i, "Granite 30M"],
    [/arctic-embed[^/]*(xs|:22m)/i, "Arctic Embed XS"],
    [/arctic-embed-?(2|l-v2)/i, "Arctic Embed L v2"],
    [/embeddinggemma-?2/i, "EmbeddingGemma 2"],
    [/embeddinggemma/i, "EmbeddingGemma 300M"],
    [/qwen3-embedding[:-]0\.6b/i, "Qwen3 0.6B"],
    [/qwen3-embedding[:-]4b/i, "Qwen3 4B"],
    [/nemotron-3\.5-embed[:-]1b/i, "Nemotron 1B"],
    [/nemotron-3\.5-embed[:-]8b/i, "Nemotron 8B"],
  ];
  const title = patterns.find(([pattern]) => pattern.test(name))?.[1];
  return models.find((m) => m.title === title);
}

export function compare(pick: Model, now: Model, need: Need): string {
  const gap = quality(pick, need) - quality(now, need);
  const { task } = workload(need);
  if (close(Math.abs(gap))) return `About as good at ${task} as ${now.title}.`;
  return gap > 0
    ? `Better at ${task} than ${now.title}.`
    : `Worse at ${task} than ${now.title}.`;
}

const plural = (n: number, unit: string) =>
  `${n.toLocaleString("en-US")} ${unit}${n === 1 ? "" : "s"}`;

export function duration(min: number): string {
  if (min < 1) return "under a minute";
  if (min < 90) return plural(Math.round(min), "minute");
  if (min < 48 * 60) return plural(Math.round(min / 60), "hour");
  return plural(Math.round(min / 1440), "day");
}

export function size(bytes: number): string {
  if (bytes >= 1e9) return (bytes / 1e9).toFixed(1) + " GB";
  return Math.round(bytes / 1e6).toLocaleString("en-US") + " MB";
}
