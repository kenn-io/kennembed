<script lang="ts">
  import { onMount } from "svelte";
  import {
    Button,
    Card,
    Checkbox,
    Chip,
    Disclosure,
    EmptyState,
    Notice,
    NumberInput,
    PageHeader,
    SegmentedControl,
    SelectDropdown,
    Spinner,
    Table,
    TextInput,
    ThemeToggle,
    TopBar,
  } from "@kenn-io/kit-ui";
  import { Boxes, Play, RefreshCw, Square, Upload } from "@lucide/svelte";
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
    projected = $state<number | null>(50000);
  let fileInput = $state<HTMLInputElement>();
  function toggle<T>(items: T[], item: T, checked: boolean) {
    return checked ? [...items, item] : items.filter((value) => value !== item);
  }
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
    };
  });
  function clearSample() {
    docs = [];
    relevant = [];
    results = [];
    error = "";
    query = "";
    question = 0;
  }
  async function loadAgentsView() {
    clearSample();
    loading = true;
    try {
      docs = await read("/api/samples/agentsview", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: "{}",
      });
    } catch (e) {
      error = String(e);
    } finally {
      loading = false;
    }
  }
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
          ...(source !== "kit"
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

<TopBar {tabs} bind:active={page} ariaLabel="Kennembed views">
  {#snippet left()}<strong class="brand">
      <Boxes size={18} />Kennembed
    </strong>{/snippet}
  {#snippet right()}
    <span class="connection">
      <Chip
        dot
        uppercase={false}
        tone={serverError ? "danger" : activity ? "success" : "neutral"}
      >
        {serverError
          ? "Offline"
          : activity
            ? pressure?.pending_requests
              ? pressure.pending_requests + " in flight"
              : "Local server"
            : "Connecting"}
      </Chip>
    </span>
    <ThemeToggle size="sm" />
  {/snippet}
</TopBar>
<main>
  {#if serverError || activity?.Warning}<Notice
      tone="warning"
      message={serverError || activity?.Warning}
    />{/if}
  {#if page === "reference"}
    <Reference />
  {:else if page === "activity"}
    <PageHeader
      title="Server activity"
      description="Process and device readings update every two seconds. GPU utilization and VRAM include other applications."
    />
    {#if activity && pressure}
      <div class="columns">
        <Card
          title="Server process"
          meta={pressure.queued_inputs + " queued inputs"}
        >
          <div class="pair">
            <span>Resident memory</span><strong>{mib(activity.Now.RSS)}</strong>
          </div>
          <div class="pair">
            <span>CPU time</span><strong>
              {activity.Now.CPUSeconds.toFixed(1)} s
            </strong>
          </div>
        </Card>
        <Card
          title="Whole device"
          meta={pressure.active_gpu_batches + " active GPU batches"}
        >
          <div class="pair">
            <span>GPU utilization</span><strong>
              {activity.Now.GPUPercent == null
                ? "Unavailable"
                : activity.Now.GPUPercent + "%"}
            </strong>
          </div>
          <div class="pair">
            <span>VRAM</span><strong>{mib(activity.Now.VRAM)}</strong>
          </div>
        </Card>
      </div>
      <PageHeader title="Loaded models" level={2} size="medium" />
      {#each activity.Resident as r}<p class="path" title={r.Model}>
          {r.Model.split(/[\\/]/).pop()} · {r.Dimensions} dimensions · {r.Device}
        </p>{:else}<p>
          No text model loaded. Models load on the first request.
        </p>{/each}
      <PageHeader title="Inference volume" level={2} size="medium">
        {#snippet actions()}<SegmentedControl
            ariaLabel="Activity window"
            value={String(period)}
            options={[
              { value: "1", label: "This hour" },
              { value: "24", label: "24 hours" },
              { value: "168", label: "7 days" },
              { value: "720", label: "30 days" },
            ]}
            onchange={(v) => (period = Number(v))}
          />{/snippet}
      </PageHeader>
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
          application label appear under “other”. Vector bytes exclude database
          overhead.
        </p>
        <PageHeader title="Hourly history" level={2} size="medium" />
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
      {:else}<EmptyState
          title="No requests in this window"
          description="Run a comparison or connect an application to record local activity."
        />{/if}
    {/if}
  {:else}
    {#if modelError}<Notice tone="error" message={modelError} />{/if}
    {#if page === "models"}
      <PageHeader
        title="Available models"
        description="Checking the cache does not download weights."
      >
        {#snippet actions()}<Button
            label="Refresh cache"
            onclick={() => catalog()}
          >
            <RefreshCw size={14} />
          </Button>{/snippet}
      </PageHeader>
      <Table unsorted scroll="page" aria-label="Text models">
        {#snippet header()}<th>Model</th><th>Cache</th><th>Languages</th><th>
            Context
          </th><th>Width</th><th>Weights</th>{/snippet}
        {#each models as m}<tr>
            <td>{m.Title}<small>{m.Name}</small></td><td title={m.Problem}>
              <Chip tone={m.Cached ? "success" : "muted"} uppercase={false}>
                {m.Cached ? "Cached" : "Download required"}
              </Chip>
            </td><td>{m.Languages}</td><td>{m.MaxTokens}</td><td>
              {m.Dimensions}
            </td><td>{mb(m.Cached ? m.Bytes : m.DownloadBytes)}</td>
          </tr>{/each}
      </Table>
      <p>
        Weights show measured file size when present and expected download size
        otherwise. The comparison also accepts a local GGUF path or an Ollama
        reference.
      </p>
    {:else}
      <PageHeader
        title="Compare on this machine"
        description="Run the same searches across local models. Testing a model may unload another."
      />
      <form
        onsubmit={(e) => {
          e.preventDefault();
          run();
        }}
      >
        <fieldset disabled={!!controller}>
          <div class="columns">
            <Card title="Text models" meta={choices.length + " selected"}>
              <div class="choices">
                {#each models as m}
                  <Checkbox
                    class="choice"
                    checked={selected.includes(m.Name)}
                    value={m.Name}
                    onchange={(checked) => {
                      selected = toggle(selected, m.Name, checked);
                      allow = false;
                    }}
                  >
                    <span class="model">
                      <span>
                        <strong>{m.Title}</strong><small>
                          {m.Dimensions} dimensions · {m.Languages}
                        </small>
                      </span>
                      <span class="cost">
                        {#if m.Cached}<Chip
                            tone="success"
                            size="sm"
                            uppercase={false}
                          >
                            Cached
                          </Chip>{:else}Download{/if}<small>
                          {mb(m.Cached ? m.Bytes : m.DownloadBytes)}
                        </small>
                      </span>
                    </span>
                  </Checkbox>
                {:else}{#if !modelError}<Spinner
                      size={16}
                      label="Checking model cache"
                    />{/if}{/each}
              </div>
              <Disclosure title="Local GGUF or Ollama model" variant="plain">
                <div class="stack">
                  <label>
                    Path or reference<TextInput
                      block
                      placeholder="ollama:model or /path/model.gguf"
                      bind:value={custom}
                    />
                  </label>
                  <label>
                    Query prefix<TextInput block bind:value={qPrefix} />
                  </label>
                  <label>
                    Document prefix<TextInput block bind:value={dPrefix} />
                  </label>
                </div>
              </Disclosure>
            </Card>
            <Card title="Test data">
              <div class="stack">
                <SegmentedControl
                  block
                  ariaLabel="Source"
                  value={source}
                  onchange={(v) => {
                    clearSample();
                    source = v;
                  }}
                  disabled={!!controller || loading}
                  options={[
                    { value: "kit", label: "Kit trial" },
                    { value: "agentsview", label: "AgentsView" },
                    { value: "own", label: "Files" },
                  ]}
                />
                {#if source === "kit"}
                  <p>
                    12 passages and 12 questions with known answers, adapted
                    from Kit guides. The published benchmark uses a separate set
                    of 470 queries.
                  </p>
                  <Card
                    level="inset"
                    eyebrow="Example query"
                    title="Can I search without an internet connection?"
                  />
                  <p>
                    Compare keyword, vector and hybrid search. Inspect
                    individual answers to see where the rankings differ.
                  </p>
                {:else}
                  {#if source === "agentsview"}
                    <p>
                      Load up to 32 messages from each of eight recent sessions
                      in your local AgentsView daemon. Messages may contain
                      sensitive text. Review them before running a comparison.
                    </p>
                    <div class="controls">
                      <Button
                        label={docs.length ? "Refresh sample" : "Load sample"}
                        busy={loading}
                        busyLabel="Loading from AgentsView"
                        onclick={loadAgentsView}
                      >
                        <RefreshCw size={14} />
                      </Button>
                      {#if docs.length}
                        <Button label="Clear sample" onclick={clearSample} />
                      {/if}
                    </div>
                  {:else}
                    <input
                      hidden
                      type="file"
                      multiple
                      bind:this={fileInput}
                      accept=".jsonl,.ndjson,.md,.txt"
                      onchange={(e) => load(e.currentTarget.files)}
                    />
                    <div>
                      <Button
                        label="Choose export files"
                        onclick={() => fileInput?.click()}
                      >
                        <Upload size={14} />
                      </Button>
                    </div>
                    <p>
                      Use AgentsView conversations or Kata issues in JSONL, or
                      Markdown and text from DocBank. Up to 4 MiB and the first
                      256 documents.
                    </p>
                  {/if}
                  <label>
                    Search query<TextInput
                      disabled={loading}
                      block
                      bind:value={query}
                      placeholder="What do you want to find?"
                    />
                  </label>
                  {#if docs.length}
                    <Disclosure
                      title={docs.length +
                        " documents · " +
                        relevant.length +
                        " marked relevant"}
                      variant="plain"
                      open={source === "agentsview"}
                    >
                      <p>Mark the expected results to score this query.</p>
                      <div class="choices scroll">
                        {#each docs as text, i}
                          <Checkbox
                            class="choice"
                            checked={relevant.includes(i)}
                            onchange={(checked) =>
                              (relevant = toggle(relevant, i, checked))}
                            label={source === "agentsview"
                              ? text
                              : text.slice(0, 150)}
                          />
                        {/each}
                      </div>
                    </Disclosure>
                  {/if}
                {/if}
              </div>
              {#snippet footer()}<small>
                  Documents and queries stay on this machine. History stores
                  aggregate counts only.
                </small>{/snippet}
            </Card>
          </div>
          {#if download}
            <Checkbox
              bind:checked={allow}
              label={`Allow approximately ${mb(download)} of missing model downloads from Hugging Face`}
            />
          {/if}
        </fieldset>
        <div class="controls">
          {#if controller}<Button
              tone="danger"
              onclick={() => controller?.abort()}
              label="Stop"
            >
              <Square size={13} />
            </Button><Spinner size={14} label={progress} /><span>
              {progress}
            </span>
          {:else}<Button
              type="submit"
              tone="info"
              surface="solid"
              disabled={loading ||
                !choices.length ||
                (!!download && !allow) ||
                (source !== "kit" && (!docs.length || !query.trim()))}
              label="Run comparison"
            >
              <Play size={14} />
            </Button>{/if}
        </div>
      </form>
      {#if error}<Notice tone="error" message={error} />{/if}
      {#if results.length}
        <PageHeader
          title="Local results"
          level={2}
          description={`${results[0].Documents.length} documents · ${results[0].Chunks} chunks · ${results[0].Comparisons.length} queries · nDCG@10 on judged queries`}
        />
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
        <PageHeader
          title="Resource use during each run"
          level={2}
          size="medium"
        />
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
            Project to chunks<NumberInput
              min={1}
              max={1000000000}
              bind:value={projected}
            />
          </label>
          {#if projected && projected > 0}{#each results as r}<span>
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
          <div class="field question">
            Question<SelectDropdown
              title="Question"
              value={String(question)}
              options={results[0].Comparisons.map((q, i) => ({
                value: String(i),
                label: q.Question,
              }))}
              onchange={(v) => (question = Number(v))}
            />
          </div>
          <div class="field">
            Ranking<SegmentedControl
              ariaLabel="Ranking"
              value={method}
              options={methods.map((m) => ({ value: m, label: m }))}
              onchange={(v) => (method = v as Method)}
            />
          </div>
        </div>
        <div class="ranks">
          {#each results as r}
            <Card title={title(r.Model)}>
              {#if r.Comparisons[question][method].NDCG != null}
                <p>
                  nDCG@10 · {r.Comparisons[question][method].NDCG?.toFixed(3)}
                </p>
              {/if}
              <ol>
                {#each r.Comparisons[question][method].Hits as id}<li>
                    {#if r.Comparisons[question].Relevant.includes(id)}<Chip
                        size="sm"
                        tone="success"
                        uppercase={false}
                      >
                        Expected answer
                      </Chip>
                    {/if}
                    {r.Documents[id].slice(0, 350)}
                  </li>{:else}<li>No matches</li>{/each}
              </ol>
            </Card>
          {/each}
        </div>
      {/if}
    {/if}
  {/if}
</main>
