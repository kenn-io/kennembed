import type { Document } from "./sample";

export type CatalogModel = {
  Name: string;
  DownloadBytes: number;
  Cached: boolean;
};
export type Setup = {
  Hardware: string;
  Memory: number;
  AgentsView: {
    Model: string;
    Dimensions: number;
    Indexed: number;
    Endpoint: string;
    Reference: string;
  } | null;
};
export type Index = {
  Model: string;
  Device: string;
  Chunks: number;
  Dimensions: number;
  Tokens: number;
  LoadMS: number;
  IndexMS: number;
};
export type Finding = { Model: string; Hits: number[]; QueryMS: number };
export type { Document };

export async function get<T>(path: string): Promise<T> {
  return answer(await fetch(path));
}

export async function post<T>(
  path: string,
  body: unknown,
  signal?: AbortSignal,
): Promise<T> {
  return answer(
    await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
      signal,
    }),
  );
}

async function answer<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const text = (await res.text()).trim();
    throw Error(text ? text[0].toUpperCase() + text.slice(1) : res.statusText);
  }
  return res.json();
}

export const message = (e: unknown) =>
  e instanceof Error ? e.message : String(e);
