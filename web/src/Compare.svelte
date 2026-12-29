<script lang="ts">
  import { onDestroy } from "svelte";
  import {
    Button,
    Card,
    Checkbox,
    Chip,
    Disclosure,
    Notice,
    PageHeader,
    SearchInput,
    SegmentedControl,
    SelectDropdown,
    Table,
  } from "@kenn-io/kit-ui";
  import { ArrowLeft } from "@lucide/svelte";
  import { type Need, type Model, apps, size, copyOf } from "./choice";
  import { type Document, message, post } from "./api";
  import { elapsed, onlyIn } from "./results";

  let {
    need,
    chosen,
    kit,
    onback,
    onplan,
    local,
  }: {
    need: Need;
    chosen: Model[];
    kit: boolean;
    onback: () => void;
    onplan: (m: Model) => void;
    local: (m: Model) => ReturnType<typeof copyOf>;
  } = $props();
  const methods = ["Keyword", "Vector", "Hybrid"] as const;
  type Method = (typeof methods)[number];
  type Comparison = { Question: string; Relevant: number[] } & Record<
    Method,
    { Hits: number[]; NDCG: number | null }
  >;
  type Result = {
    Device: string;
    Documents: string[];
    Comparisons: Comparison[];
    LoadMS: number;
    IndexMS: number;
    QueryMS: number;
    CPUSeconds: number;
    GPUTimeMS: number;
    RSS: number;
    VRAM: number | null;
    VectorBytes: number;
    Dimensions: number;
    Chunks: number;
    Tokens: number;
    ModelBytes: number;
  };
  let method = $state<Method>("Hybrid");
  let qi = $state(0);
  let full = $state(false);
  let docs = $state.raw<Document[]>([]);
  let query = $state("");
  let relevant = $state<number[]>([]);
  let runs = $state.raw<Result[]>([]);
  let error = $state("");
  let busy = $state("");
  let controller: AbortController;
  let download = $derived(
    chosen.reduce((n, m) => n + (local(m) ? 0 : m.download), 0),
  );
  let work = $derived(apps[need.app]);
  let hits = $derived(runs.map((run) => run.Comparisons[qi][method].Hits));
  function mean(run: Result, name: Method) {
    const scores = run.Comparisons.flatMap((c) => c[name].NDCG ?? []);
    return scores.length
      ? (scores.reduce((a, b) => a + b, 0) / scores.length).toFixed(3)
      : "Unjudged";
  }
  onDestroy(() => controller?.abort());

  async function compare() {
    if (busy) return;
    error = "";
    runs = [];
    qi = 0;
    controller = new AbortController();
    const { signal } = controller;
    try {
      if (!kit && !docs.length) {
        busy = "Reading " + work.label;
        docs = await post<Document[]>(
          "/api/samples",
          { App: need.app },
          signal,
        );
        return;
      }
      const sample = kit
        ? {}
        : {
            Documents: docs.map((d) => d.Text),
            Query: query,
            Relevant: [...relevant],
          };
      for (const model of chosen) {
        signal.throwIfAborted();
        const copy = local(model);
        busy = (copy ? "Testing " : "Downloading and testing ") + model.title;
        const result = await post<Result>(
          "/api/benchmark",
          {
            ...sample,
            Model: copy?.reference ?? model.name,
            Download: !copy,
            QueryPrefix: model.queryPrefix,
            DocumentPrefix: model.documentPrefix,
          },
          signal,
        );
        runs = [...runs, result];
      }
    } catch (e) {
      error = signal.aborted ? "Cancelled." : busy + " failed. " + message(e);
    } finally {
      busy = "";
    }
  }
</script>

<div class="line">
  <Button onclick={onback}><ArrowLeft size={14} /> Models</Button>
  <Chip tone="info" uppercase={false}>Local trial</Chip>
</div>
<section>
  <PageHeader title={kit ? "Kit trial" : work.label + " comparison"} />
  <div class="line">
    {#each chosen as m}<Chip uppercase={false}>
        {m.title} · {local(m)?.reference ?? size(m.download) + " to download"}
      </Chip>{/each}
  </div>
  {#if kit}
    <p>
      Run the same 12 questions with known answers on each model. This small
      trial is separate from the published benchmarks.
    </p>
  {:else if !docs.length}
    <p>
      Read {work.sample} from the local {work.label} daemon. The trial keeps text
      in memory and leaves your index unchanged. Return to Models to discard the sample.
    </p>
  {:else if !runs.length && !busy}
    <div>
      <SearchInput
        block
        bind:value={query}
        placeholder={"Search " + docs.length + " " + work.items}
      />
    </div>
    <Disclosure
      title={"Review " +
        docs.length +
        " items · " +
        relevant.length +
        " marked relevant"}
    >
      <p>
        The trial searches only the first 1,900 characters of each item. For
        nDCG@10, mark items whose displayed excerpt answers your query. Leave
        all items unmarked to inspect the rankings without a score.
      </p>
      <div class="sample">
        {#each docs as doc, i}
          <div class="line">
            <Checkbox
              ariaLabel={"Relevant item " + (i + 1)}
              checked={relevant.includes(i)}
              onchange={(on) =>
                (relevant = on
                  ? [...relevant, i]
                  : relevant.filter((x) => x !== i))}
            />
            <Disclosure
              variant="plain"
              title={doc.Title + " · " + doc.Text.slice(0, 90)}
            >
              <p class="whole">{doc.Text}</p>
            </Disclosure>
          </div>
        {/each}
      </div>
    </Disclosure>
  {/if}
  {#if error}<Notice tone="warning" message={error} />{/if}
  <div class="line">
    {#if busy}
      <span role="status">{busy}…</span><Button
        onclick={() => controller.abort()}
      >
        Cancel
      </Button>
    {:else if runs.length}
      <Button
        onclick={() => {
          runs = [];
          qi = 0;
          error = "";
          relevant = [];
        }}
      >
        {kit ? "Repeat trial" : "New query"}
      </Button>
    {:else}
      <Button
        tone="info"
        surface="solid"
        disabled={!kit && docs.length > 0 && !query.trim()}
        onclick={compare}
      >
        {#if !kit && !docs.length}Read sample{:else}{download
            ? "Download " + size(download) + " and run"
            : "Run locally"}{/if}
      </Button>
    {/if}
  </div>
</section>
{#if runs.length}
  <section class="evidence">
    <div class="line spread">
      <h2>Ranked results</h2>
      <SegmentedControl
        ariaLabel="Search method"
        value={method}
        options={methods.map((value) => ({ value, label: value }))}
        onchange={(value) => (method = value as Method)}
      />
    </div>
    {#if kit}
      <div class="line">
        <SelectDropdown
          title="Trial question"
          value={String(qi)}
          options={runs[0].Comparisons.map((c, i) => ({
            value: String(i),
            label: c.Question,
          }))}
          onchange={(v) => (qi = Number(v))}
        />
        <Button onclick={() => (qi = (qi + 1) % runs[0].Comparisons.length)}>
          Next question
        </Button>
      </div>
    {:else}
      <strong>{runs[0].Comparisons[qi].Question}</strong>
    {/if}
    <div class="sides" style:--sides={runs.length}>
      {#each runs as run, i}
        {@const comparison = run.Comparisons[qi]}
        {@const score = comparison[method].NDCG}
        {@const rank =
          hits[i].findIndex((hit) => comparison.Relevant.includes(hit)) + 1}
        <Card
          title={chosen[i].title}
          class="side"
          meta={score == null ? "Unjudged" : "nDCG@10 · " + score.toFixed(3)}
        >
          {#if score != null}<strong>
              {rank
                ? "First answer at rank " + rank
                : "No answer in the top 10"}
            </strong>{/if}
          {#each hits[i].slice(0, full ? 10 : Math.max(3, rank)) as hit, j}
            <div class="hit" class:answer={comparison.Relevant.includes(hit)}>
              <b>{j + 1}</b>
              <div class="whole">
                {#if !kit}<strong>{docs[hit].Title}</strong>{/if}
                {#if runs.length > 1 && onlyIn(hits, i, hit)}<Chip
                    size="xs"
                    uppercase={false}
                  >
                    Only here
                  </Chip>{/if}
                {#if run.Documents[hit].length > 220}<Disclosure
                    variant="plain"
                    title={run.Documents[hit].slice(0, 165) + "…"}
                  >
                    {run.Documents[hit]}
                  </Disclosure>{:else}{run.Documents[hit]}{/if}
              </div>
            </div>
          {:else}<p>No matches</p>{/each}
          <Button onclick={() => onplan(chosen[i])}>
            Review {work.label} setup
          </Button>
        </Card>
      {/each}
    </div>
    {#if hits.some((list) => list.length > 3)}<div>
        <Button onclick={() => (full = !full)}>
          {full ? "Show fewer hits" : "Show all returned hits"}
        </Button>
      </div>{/if}
    <h2>
      {kit
        ? runs[0].Comparisons.length + " questions · mean nDCG@10"
        : "nDCG@10"} and measured cost
    </h2>
    <Table scroll="page" unsorted aria-label="Local measurements">
      {#snippet header()}<th>Model</th>{#each methods as name}<th>
            {name}
          </th>{/each}<th>Load</th><th>Index</th><th>Median query</th><th>
          CPU time
        </th><th>GPU time</th><th>RAM</th><th>VRAM</th>{/snippet}
      {#each runs as r, i}<tr>
          <td>{chosen[i].title}</td>{#each methods as name}<td>
              {mean(r, name)}
            </td>{/each}<td>{elapsed(r.LoadMS)}</td><td>
            {elapsed(r.IndexMS)}
          </td><td>{elapsed(r.QueryMS)}</td><td>
            {elapsed(r.CPUSeconds * 1000)}
          </td><td>{elapsed(r.GPUTimeMS)}</td><td>{size(r.RSS)}</td><td>
            {r.VRAM == null ? "Unavailable" : size(r.VRAM)}
          </td>
        </tr>{/each}
    </Table>
    {#each runs as r, i}
      <p>
        {chosen[i].title} · {r.Device} · {size(r.ModelBytes)} model · {r.Chunks} chunks
        · {r.Tokens} tokens · {r.Dimensions} dimensions · {size(r.VectorBytes)} raw
        vectors
      </p>
    {/each}
    <p class="quiet">
      Load includes a warm-up query. CPU and GPU time can overlap and include
      other requests on this server. Pause other clients for a fair cost
      comparison. RAM covers the server process and VRAM covers the whole
      device.
    </p>
  </section>
{/if}
