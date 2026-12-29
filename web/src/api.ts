export type Document = { Title: string; Text: string };
export type CatalogModel = {
  Name: string;
  Title: string;
  Cached: boolean;
};
export type OllamaModel = { Reference: string; Title: string; Bytes: number };
export type AppSetup = {
  App: string;
  Model: string;
  Dimensions: number;
  Indexed: number;
  Provider: "kennembed" | "ollama" | "server" | "";
  Title: string;
  Problem: string;
};
export type Setup = {
  Hardware: string;
  Device: string;
  Memory: number;
  Ollama: OllamaModel[];
  Apps: AppSetup[];
};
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
    const reason = text
      ? text[0].toUpperCase() + text.slice(1)
      : res.statusText;
    throw Error(reason);
  }
  return res.json();
}

export const message = (e: unknown) =>
  e instanceof Error ? e.message : String(e);
