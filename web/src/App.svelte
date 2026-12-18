<script lang="ts">
  import { onMount } from "svelte";
  import { Button, Tabs, Table } from "@kenn-io/kit-ui";
  import { Activity, Boxes, Play, Square } from "@lucide/svelte";
  import Reference from "./Reference.svelte";
  import { sample } from "./sample";
  import "./style.css";

  type Model = {
    Name: string;
    Title: string;
    Dimensions: number;
    MaxTokens: number;
    Languages: string;
    DownloadBytes: number;
    Cached: boolean;
    Bytes: number;
    Problem: string;
  };
  type Usage = {
    Requests: number;
    Failed: number;
    Inputs: number;
    Tokens: number;
    Vectors: number;
    VectorBytes: number;
    LatencyMS: number;
  };
  type Hour = {
    Start: number;
    CPUSeconds: number;
    PeakRSS: number;
    PeakVRAM: number;
    GPUTimeMS: number;
    Clients: Record<string, Usage>;
  };
  type State = {
    Warning: string;
    Now: {
      RSS: number;
      CPUSeconds: number;
      GPUPercent: number | null;
      VRAM: number | null;
    };
    Hours: Hour[];
    Resident: { Model: string; Device: string; Dimensions: number }[];
  };
  type Ranking = { NDCG: number | null; Hits: number[] };
  type Method = "Keyword" | "Vector" | "Hybrid";
  type Result = {
    Model: string;
    Device: string;
    Documents: string[];
    Comparisons: ({ Question: string; Relevant: number[] } & Record<
      Method,
      Ranking
    >)[];
    Chunks: number;
    Dimensions: number;
    Tokens: number;
    LoadMS: number;
    IndexMS: number;
    QueryMS: number;
    VectorBytes: number;
    ModelBytes: number;
    CPUSeconds: number;
    GPUTimeMS: number;
    RSS: number;
    VRAM: number | null;
  };
  const tabs = [
    { id: "compare", label: "Compare" },
    { id: "models", label: "Models" },
    { id: "activity", label: "Activity" },
    { id: "reference", label: "Published benchmarks" },
  ];
  const methods: Method[] = ["Keyword", "Vector", "Hybrid"];
  let page = $state("compare");
  let models = $state<Model[]>([]),
    selected = $state<string[]>([]);
  let activity = $state<State>(),
    pressure = $state<Record<string, number>>();
  let error = $state(""),
    serverError = $state(""),
    modelError = $state("");
  let custom = $state(""),
    qPrefix = $state(""),
    dPrefix = $state("");
  let source = $state("kit"),
    docs = $state<string[]>([]),
    query = $state(""),
    relevant = $state<number[]>([]);
  let results = $state<Result[]>([]),
    question = $state(0),
    method = $state<Method>("Hybrid");
  let controller = $state<AbortController>(),
    progress = $state(""),
    loading = $state(false),
    allow = $state(false);
  let period = $state(24),
    projected = $state(50000);
  let choices = $derived([
    ...selected,
    ...(custom.trim() ? [custom.trim()] : []),
  ]);
  let missing = $derived(
    models.filter((m) => selected.includes(m.Name) && !m.Cached),
  );
  let download = $derived(missing.reduce((a, m) => a + m.DownloadBytes, 0));
  let hours = $derived(
    activity?.Hours.filter(
      (h) => h.Start >= (Math.floor(Date.now() / 3600000) - period + 1) * 3600,
    ) ?? [],
  );
  let usage = $derived.by(() => {
    const rows = new Map<string, Usage>();
    for (const h of hours)
      for (const [app, v] of Object.entries(h.Clients)) {
        const sum = rows.get(app) ?? {
          Requests: 0,
          Failed: 0,
          Inputs: 0,
          Tokens: 0,
          Vectors: 0,
          VectorBytes: 0,
          LatencyMS: 0,
        };
        for (const k of Object.keys(v) as (keyof Usage)[]) sum[k] += v[k];
        rows.set(app, sum);
      }
    return [...rows.entries()].sort((a, b) => b[1].Vectors - a[1].Vectors);
  });
  const mb = (n: number) =>
    n >= 1e9
      ? (n / 1e9).toFixed(2) + " GB"
      : n >= 1e6
        ? (n / 1e6).toFixed(1) + " MB"
        : (n / 1000).toFixed(1) + " kB";
  const mib = (n: number | null | undefined) =>
    n == null ? "Unavailable" : (n / 1048576).toFixed(0) + " MiB";
  const title = (name: string) =>
    models.find((m) => m.Name === name)?.Title ?? name;
  const time = (ms: number) =>
    ms < 1000
      ? ms.toFixed(1) + " ms"
      : ms < 60000
        ? (ms / 1000).toFixed(1) + " s"
        : ms < 3600000
          ? (ms / 60000).toFixed(1) + " min"
          : (ms / 3600000).toFixed(1) + " h";
  const score = (r: Result, m: Method) =>
    r.Comparisons[0][m].NDCG === null
      ? "Unjudged"
      : (
          r.Comparisons.reduce((a, q) => a + (q[m].NDCG ?? 0), 0) /
          r.Comparisons.length
        ).toFixed(3);
  async function read(url: string, opts?: RequestInit) {
    const res = await fetch(url, opts);
    if (!res.ok) throw Error(await res.text());
    return res.json();
  }
  async function catalog(first = false) {
    try {
      models = await read("/api/models");
      if (first && models.length && !selected.length && !custom.trim())
        selected = [(models.find((m) => m.Cached) ?? models[0]).Name];
      modelError = "";
    } catch (e) {
      modelError = String(e);
    }
  }
  onMount(() => {
    const theme = matchMedia("(prefers-color-scheme: dark)");
    function apply() {
      document.documentElement.classList.toggle("dark", theme.matches);
    }
    apply();
    theme.addEventListener("change", apply);
    let active = true,
      timer: number;
    async function refresh() {
      if (!document.hidden)
        try {
          const [a, p] = await Promise.all([
            read("/api/activity"),
            read("/api/ping"),
          ]);
          activity = a;
          pressure = p.pressure;
          serverError = "";
        } catch (e) {
          serverError = String(e);
        }
      if (active) timer = window.setTimeout(refresh, 3000);
    }
    refresh();
    catalog(true);
    return () => {
      active = false;
      clearTimeout(timer);
      controller?.abort();
      theme.removeEventListener("change", apply);
    };
  });
  async function load(files: FileList | null) {
    docs = [];
    relevant = [];
    error = "";
    loading = true;
    try {
      if (!files?.length) return;
      if (Array.from(files).reduce((n, f) => n + f.size, 0) > 4 * 1024 * 1024)
        throw Error("Select a sample under 4 MiB.");
      const parsed: string[] = [];
      for (const file of files)
        parsed.push(...sample(file.name, await file.text()));
      const nonempty = parsed.filter((x) => x.trim());
      if (nonempty.length < 2)
        throw Error("Select at least two nonempty documents or messages.");
      docs = nonempty.slice(0, 256);
    } catch (e) {
      error = String(e);
    } finally {
      loading = false;
    }
  }
  async function run() {
    const abort = new AbortController();
    controller = abort;
    error = "";
    results = [];
    question = 0;
    const names = Array.from(new Set(choices));
    try {
      for (const [i, name] of names.entries()) {
        progress =
          "Testing " + title(name) + " · " + (i + 1) + " of " + names.length;
        const payload = {
          Model: name,
          Download: allow && missing.some((m) => m.Name === name),
          QueryPrefix: qPrefix,
          DocumentPrefix: dPrefix,
          ...(source === "own"
            ? { Query: query, Documents: docs, Relevant: relevant }
            : {}),
        };
        try {
          const answer = await read("/api/benchmark", {
            method: "POST",
            body: JSON.stringify(payload),
            headers: { "Content-Type": "application/json" },
            signal: abort.signal,
          });
          results.push(answer);
        } catch (e) {
          if (abort.signal.aborted) {
            error += "Comparison stopped.";
            break;
          }
          error += title(name) + " · " + String(e) + "\n";
        }
      }
    } finally {
      progress = "";
      controller = undefined;
      allow = false;
      catalog();
    }
  }
</script>

<header>
  <div>
    <Boxes size={20} /><strong>Kennembed</strong><span>Local server</span>
    <span class="live" class:warn={serverError}>
      <Activity size={15} />{serverError
        ? "Connection lost"
        : activity
          ? pressure?.pending_requests
            ? pressure.pending_requests + " in flight"
            : "Ready"
          : "Connecting"}
    </span>
  </div>
</header>
<main>
  {#if serverError || activity?.Warning}<p role="alert">
      {serverError || activity?.Warning}
    </p>{/if}
  <Tabs bind:value={page} {tabs} ariaLabel="Kennembed views">
    {#if page === "reference"}
      <Reference />
    {:else if page === "activity"}
      <h2>Server activity</h2>
      {#if activity && pressure}
        <p>
          Current process · {mib(activity.Now.RSS)} resident memory · {activity.Now.CPUSeconds.toFixed(
            1,
          )} CPU seconds · {pressure.queued_inputs} queued inputs · {pressure.active_gpu_batches}
          GPU batches running
        </p>
        <p>
          Whole device · GPU use {activity.Now.GPUPercent == null
            ? "unavailable"
            : activity.Now.GPUPercent + "%"} · VRAM {mib(activity.Now.VRAM)} · Sampled
          every two seconds where supported
        </p>
        <h3>Loaded models</h3>
        {#each activity.Resident as r}<p class="path">
            {r.Model} · {r.Dimensions} dimensions · {r.Device}
          </p>{:else}<p>
            No text model loaded. Models load on the first request.
          </p>{/each}
        <div class="controls">
          <h3>Inference volume</h3>
          <label>
            Window<select bind:value={period}>
              <option value={1}>This hour</option><option value={24}>
                24 hours
              </option><option value={168}>7 days</option><option value={720}>
                30 days
              </option>
            </select>
          </label>
        </div>
        <p>
          {hours.reduce((n, h) => n + h.CPUSeconds, 0).toFixed(2)} process CPU seconds
          · {time(hours.reduce((n, h) => n + h.GPUTimeMS, 0))} summed GPU batch time
          · {mib(Math.max(0, ...hours.map((h) => h.PeakRSS)))} peak RAM · {mib(
            Math.max(0, ...hours.map((h) => h.PeakVRAM)) || null,
          )} peak device VRAM
        </p>
        {#if usage.length}
          <Table unsorted scroll="page" aria-label="Embedding work by client">
            {#snippet header()}<th>Client / model</th><th>Requests</th><th>
                Failed
              </th><th>Inputs</th><th>Tokens</th><th>Vectors</th><th>
                Float32
              </th><th>Mean time</th>{/snippet}
            {#each usage as [name, v]}<tr>
                <td>{name}</td><td>{v.Requests}</td><td>{v.Failed}</td><td>
                  {v.Inputs}
                </td><td>{v.Tokens}</td><td>{v.Vectors}</td><td>
                  {mb(v.VectorBytes)}
                </td><td>{time(v.LatencyMS / v.Requests)}</td>
              </tr>{/each}
          </Table>
          <p>
            Totals include the current partial hour. Clients without a known
            application label appear under “other”. Vector bytes exclude
            database overhead.
          </p>
          <h3>Hourly history</h3>
          {#each hours
            .slice()
            .reverse()
            .filter((h) => Object.keys(h.Clients).length)
            .slice(0, 48) as h}
            {@const total = Object.values(h.Clients).reduce(
              (n, v) => n + v.Vectors,
              0,
            )}
            <div class="hour">
              <span>
                {new Date(h.Start * 1000).toLocaleString(undefined, {
                  month: "short",
                  day: "numeric",
                  hour: "numeric",
                })}
              </span>
              <meter
                min="0"
                max={Math.max(
                  1,
                  ...hours.map((h) =>
                    Object.values(h.Clients).reduce((n, v) => n + v.Vectors, 0),
                  ),
                )}
                value={total}
                aria-label="Vectors"
              ></meter>{total} vectors
            </div>
          {/each}
        {:else}<p>
            No requests in this window. Run a comparison or connect an
            application to start recording local activity.
          </p>{/if}
      {/if}
    {:else}
      {#if modelError}<p role="alert">{modelError}</p>{/if}
      {#if page === "models"}
        <h2>Available models</h2>
        <p>
          These models run locally. Checking the cache does not download
          weights.
        </p>
        <Table unsorted scroll="page" aria-label="Text models">
          {#snippet header()}<th>Model</th><th>Cache</th><th>Languages</th><th>
              Context
            </th><th>Width</th><th>Weights</th>{/snippet}
          {#each models as m}<tr>
              <td>{m.Title}<small>{m.Name}</small></td><td title={m.Problem}>
                {m.Cached ? "Ready" : "Unavailable offline"}
              </td><td>{m.Languages}</td><td>{m.MaxTokens}</td><td>
                {m.Dimensions}
              </td><td>{mb(m.Cached ? m.Bytes : m.DownloadBytes)}</td>
            </tr>{/each}
        </Table>
        <p>
          Weights show measured file size when present and expected download
          size otherwise. The comparison also accepts a local GGUF path or an
          Ollama reference.
        </p>
        <Button label="Refresh cache" onclick={() => catalog()} />
      {:else}
        <h2>Compare on this machine</h2>
        <p>
          Try a search across models before rebuilding an index. The server runs
          one model at a time and may evict a loaded model.
        </p>
        <form
          onsubmit={(e) => {
            e.preventDefault();
            run();
          }}
        >
          <fieldset disabled={!!controller}>
            <div class="columns">
              <section>
                <h3>Text models</h3>
                {#each models as m}
                  <label class="row">
                    <input
                      type="checkbox"
                      bind:group={selected}
                      value={m.Name}
                      onchange={() => (allow = false)}
                    />
                    <span>
                      {m.Title}<small>
                        {m.Dimensions} dimensions · {m.Languages}
                      </small>
                    </span>
                    <span class="cost">
                      {m.Cached ? "Cached" : mb(m.DownloadBytes)}<small>
                        {m.Cached ? mb(m.Bytes) : "download"}
                      </small>
                    </span>
                  </label>
                {:else}<p>Checking the local model cache…</p>{/each}
                <details>
                  <summary>Local GGUF or Ollama model</summary>
                  <label>
                    Path or reference<input
                      type="text"
                      placeholder="ollama:model or /path/model.gguf"
                      bind:value={custom}
                    />
                  </label>
                  <label>
                    Query prefix<input type="text" bind:value={qPrefix} />
                  </label>
                  <label>
                    Document prefix<input type="text" bind:value={dPrefix} />
                  </label>
                </details>
              </section>
              <section>
                <h3>Test data</h3>
                <label>
                  Source<select bind:value={source}>
                    <option value="kit">Kit guide trial</option><option
                      value="own"
                    >
                      Sample from an application
                    </option>
                  </select>
                </label>
                {#if source === "kit"}
                  <p>
                    12 passages and 12 questions with known answers, adapted
                    from Kit guides. The published scores use five different
                    datasets.
                  </p>
                  <blockquote>
                    Can I search without an internet connection?
                  </blockquote>
                  <p>
                    Compare keyword search, vector search and the combined
                    ranking. Inspect each question to see which documents moved
                    up.
                  </p>
                {:else}
                  <label>
                    Export files<input
                      type="file"
                      multiple
                      accept=".jsonl,.ndjson,.md,.txt"
                      onchange={(e) => load(e.currentTarget.files)}
                    />
                  </label>
                  <p>
                    AgentsView conversation JSONL, Kata issue JSONL or DocBank
                    Markdown and text. Up to 4 MiB. Uses the first 256
                    documents.
                  </p>
                  <label>
                    Search query<input type="text" bind:value={query} />
                  </label>
                  {#if docs.length}
                    <details>
                      <summary>
                        {docs.length} documents · {relevant.length} marked relevant
                      </summary>
                      <p>
                        Mark the expected results to measure ranking quality.
                      </p>
                      <div class="scroll">
                        {#each docs as text, i}<label class="row">
                            <input
                              type="checkbox"
                              bind:group={relevant}
                              value={i}
                            />{text.slice(0, 150)}
                          </label>{/each}
                      </div>
                    </details>
                  {/if}
                {/if}
                <p>
                  Documents and queries stay on this machine. Only aggregate
                  resource counts are saved.
                </p>
              </section>
            </div>
            {#if download}<label class="consent">
                <input type="checkbox" bind:checked={allow} /> Allow up to
                approximately {mb(download)} of missing model downloads from Hugging
                Face
              </label>{/if}
          </fieldset>
          <div class="controls">
            {#if controller}<Button
                tone="danger"
                onclick={() => controller?.abort()}
                label="Stop"
              >
                <Square size={13} />
              </Button><span role="status">{progress}</span>
            {:else}<Button
                type="submit"
                tone="info"
                surface="solid"
                disabled={loading ||
                  !choices.length ||
                  (!!download && !allow) ||
                  (source === "own" && (!docs.length || !query.trim()))}
                label="Run comparison"
              >
                <Play size={14} />
              </Button>{/if}
          </div>
        </form>
        {#if error}<p role="alert">{error}</p>{/if}
        {#if results.length}
          <h2>Local results</h2>
          <p>
            {results[0].Documents.length} documents · {results[0].Chunks} chunks ·
            {results[0].Comparisons.length} queries · nDCG@10 on judged queries
          </p>
          <p>
            Scores range from 0 to 1. A score of 1 puts every expected answer at
            the top. Unjudged queries show rankings only.
          </p>
          <Table unsorted scroll="page" aria-label="Local benchmark">
            {#snippet header()}<th>Model</th><th>Keyword</th><th>Vector</th><th>
                Hybrid
              </th><th>First query</th><th>Chunks/s</th><th>Query p50</th><th>
                Tokens
              </th><th>Vector size</th>{/snippet}
            {#each results as r}<tr>
                <td>
                  {title(r.Model)}<small>{r.Device}</small>
                </td>{#each methods as k}<td>{score(r, k)}</td>{/each}
                <td>{time(r.LoadMS)}</td><td>
                  {((r.Chunks * 1000) / r.IndexMS).toFixed(1)}
                </td><td>{time(r.QueryMS)}</td><td>{r.Tokens}</td><td>
                  {mb(r.VectorBytes)}
                </td>
              </tr>{/each}
          </Table>
          <h3 class="cost-heading">Resource use during each run</h3>
          <Table unsorted scroll="page" aria-label="Resources by run">
            {#snippet header()}<th>Model</th><th>Weights</th><th>
                CPU time
              </th><th>GPU batches</th><th>Server RAM</th><th>
                Device VRAM
              </th>{/snippet}
            {#each results as r}<tr>
                <td>{title(r.Model)}</td><td>{mb(r.ModelBytes)}</td><td>
                  {time(r.CPUSeconds * 1000)}
                </td><td>{time(r.GPUTimeMS)}</td><td>{mib(r.RSS)}</td><td>
                  {mib(r.VRAM)}
                </td>
              </tr>{/each}
          </Table>
          <p>
            CPU and GPU batch times include other server traffic. RAM and
            whole-device VRAM are readings at the end of each run.
          </p>
          <div class="controls">
            <label>
              Project to chunks<input
                type="number"
                min="1"
                max="1000000000"
                bind:value={projected}
              />
            </label>
            {#if projected > 0}{#each results as r}<span>
                  {title(r.Model)} · {time((r.IndexMS * projected) / r.Chunks)} ·
                  {mb(projected * r.Dimensions * 4)}
                </span>{/each}{/if}
          </div>
          <p>
            Estimates assume the same chunk lengths and float32 storage. First
            query includes warm-up. Indexing excludes model load, downloads and
            database writes.
          </p>
          <div class="controls">
            <label>
              Question<select bind:value={question}>
                {#each results[0].Comparisons as q, i}<option value={i}>
                    {q.Question}
                  </option>{/each}
              </select>
            </label>
            <label>
              Ranking<select bind:value={method}>
                {#each methods as k}<option>{k}</option>{/each}
              </select>
            </label>
          </div>
          <div class="ranks">
            {#each results as r}
              <section>
                <h3>{title(r.Model)}</h3>
                {#if r.Comparisons[question][method].NDCG != null}
                  <p>
                    nDCG@10 · {r.Comparisons[question][method].NDCG?.toFixed(3)}
                  </p>
                {/if}
                <ol>
                  {#each r.Comparisons[question][method].Hits as id}<li>
                      {#if r.Comparisons[question].Relevant.includes(id)}<strong
                          class="target"
                        >
                          Expected answer
                        </strong>{/if}
                      {r.Documents[id].slice(0, 350)}
                    </li>{:else}<li>No matches</li>{/each}
                </ol>
              </section>
            {/each}
          </div>
        {/if}
      {/if}
    {/if}
  </Tabs>
</main>
