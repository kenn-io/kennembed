import type { CatalogModel, Setup } from "./api";
import data from "../../internal/lab/published.json";

export type App = "agentsview" | "msgvault" | "docbank" | "kata";
type Set = "sessions" | "mail" | "long" | "languages" | "scans";
export type Model = (typeof data.models)[number];

export const models: Model[] = data.models;
export const method =
  "https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md";

// Public leaderboards rank the original weights on meaning alone. Kenn apps
// run compressed weights and add keyword search, so the
// tests above are closer to what people get. A null score was never published for that model.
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
  sample: string;
  sets: Set[];
  evidence: string;
  archive: number;
};

export const apps: Record<App, Workload> = {
  agentsview: {
    label: "AgentsView",
    items: "messages",
    sample: "up to 256 messages from your 24 latest sessions",
    sets: ["sessions"],
    evidence: "60 searches over 1,000 real coding sessions",
    archive: 50_000,
  },
  msgvault: {
    label: "msgvault",
    items: "messages",
    sample: "your 200 latest messages",
    sets: ["mail"],
    evidence: "60 searches over 500 Enron emails",
    archive: 100_000,
  },
  docbank: {
    label: "Docbank",
    items: "passages",
    sample: "the start of your 200 latest documents",
    sets: ["long", "scans"],
    evidence: "110 searches over long documents and scanned pages",
    archive: 50_000,
  },
  kata: {
    label: "Kata",
    items: "issues",
    sample: "up to 256 recent issues",
    sets: ["sessions", "mail", "long", "languages", "scans"],
    evidence:
      "470 searches across all five published sets, none of them issue trackers",
    archive: 5_000,
  },
};

const multilingual = {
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

// Finds a copy of the model that is already on this computer. Ollama also
// offers other builds under the same name, and the measurements do not cover
// those, so only a file of about the published size counts.
export function copyOf(
  model: Model,
  catalog: CatalogModel[],
  setup: Setup | undefined,
): { reference: string; from: "kennembed" | "ollama" } | undefined {
  const own = catalog.find((m) => m.Title === model.title && m.Cached);
  if (own) return { reference: own.Name, from: "kennembed" };
  const other = setup?.Ollama.find(
    (m) =>
      m.Title === model.title && Math.abs(m.Bytes / model.download - 1) < 0.05,
  );
  return other && { reference: other.Reference, from: "ollama" };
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
  if (bytes < 1000) return bytes + " B";
  if (bytes < 1e6) return (bytes / 1000).toFixed(1) + " kB";
  if (bytes >= 1e9) return (bytes / 1e9).toFixed(1) + " GB";
  return Math.round(bytes / 1e6).toLocaleString("en-US") + " MB";
}
