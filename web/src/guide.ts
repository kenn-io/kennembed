export type Column =
  "model" | "quality" | "time" | "memory" | "download" | "languages" | "limit";
export type Guide = "speed" | "quality" | "memory" | "languages" | "long";

export const guides: Record<
  Guide,
  { label: string; column: Column; direction: "asc" | "desc" }
> = {
  speed: { label: "Indexing time", column: "time", direction: "asc" },
  quality: { label: "Search quality", column: "quality", direction: "desc" },
  memory: { label: "Memory", column: "memory", direction: "asc" },
  languages: { label: "Other languages", column: "quality", direction: "desc" },
  long: { label: "Long text", column: "limit", direction: "desc" },
};
