<script lang="ts">
  import { onMount } from "svelte";
  import {
    Button,
    EmptyState,
    LoadError,
    MetricCard,
    Notice,
    PageHeader,
    SegmentedControl,
    Table,
    TableHeaderCell,
    TableSort,
    createRefreshScheduler,
  } from "@kenn-io/kit-ui";
  import { type Setup, get, message } from "./api";
  import { type App, apps, duration, size } from "./choice";
  import { type Activity, buckets, byClient, clientNames } from "./usage";
  import UsageChart from "./UsageChart.svelte";

  let { onmove }: { onmove: (app: App) => void } = $props();

  let activity = $state<Activity>();
  let elsewhere = $state<App[]>([]);
  let error = $state("");
  let days = $state(7);

  let now = $state(new Date());
  let from = $derived(+buckets([], days, "texts", now)[0].start);
  let hours = $derived(
    activity?.Hours.filter((h) => h.Start * 1000 >= from) ?? [],
  );
  let clients = $derived(byClient(hours));
  const sum = (pick: (h: Activity["Hours"][number]) => number) =>
    hours.reduce((total, h) => total + pick(h), 0);
  const count = (n: number) => n.toLocaleString("en-US");
  const work = (ms: number) =>
    ms < 60_000 ? `${(ms / 1000).toFixed(1)} seconds` : duration(ms / 60_000);
  const split = (key: string) => {
    const [client, model] = key.split(" / ");
    return { client: clientNames[client] ?? client, model };
  };

  async function load() {
    try {
      activity = await get<Activity>("/api/activity");
      now = new Date();
      error = "";
    } catch (e) {
      error = message(e);
    }
  }
  type Row = ReturnType<typeof split> & (typeof clients)[number][1];
  let rows = $derived<Row[]>(
    clients.map(([key, use]) => ({ ...split(key), ...use })),
  );
  const biggest = (value: (row: Row) => number) => ({
    value,
    firstDirection: "desc" as const,
  });
  const sorter = new TableSort<Row>(
    {
      client: (row) => row.client,
      model: (row) => row.model,
      texts: biggest((row) => row.Vectors),
      tokens: biggest((row) => row.Tokens),
      storage: biggest((row) => row.VectorBytes),
      latency: biggest((row) => row.LatencyMS / row.Requests),
      failed: biggest((row) => row.Failed),
    },
    { key: "texts", direction: "desc" },
  );

  onMount(() => {
    get<Setup>("/api/setup").then(
      (setup) =>
        (elsewhere = setup.Apps.filter((a) => a.Provider === "ollama").map(
          (a) => a.App as App,
        )),
      () => {},
    );
    const refresh = createRefreshScheduler(() => {
      if (!document.hidden) load();
    }, 3000);
    refresh.refreshNow("auto");
    return refresh.stop;
  });
</script>

<PageHeader title="Usage">
  {#snippet actions()}
    <SegmentedControl
      ariaLabel="Period"
      value={String(days)}
      options={[
        { value: "1", label: "24 hours" },
        { value: "7", label: "7 days" },
        { value: "30", label: "30 days" },
      ]}
      onchange={(value) => (days = Number(value))}
    />
  {/snippet}
</PageHeader>
{#if !activity && error}
  <LoadError
    title="Can't load usage"
    message={error}
    align="top"
    onretry={load}
  />
{:else if error || activity?.Warning}
  <Notice tone="warning" message={error || activity?.Warning} />
{/if}
{#each elsewhere as app}
  <div class="line">
    <span>
      {apps[app].label} uses Ollama directly. Kennembed can’t measure those requests.
    </span>
    <Button size="sm" onclick={() => onmove(app)}>View model</Button>
  </div>
{/each}
{#if activity}
  <p class="quiet">
    Request counts cover this Kennembed server. GPU time measures only text
    batches and excludes face processing. GPU memory includes all applications
    on the device.
  </p>
  <div class="facts">
    <MetricCard
      level="default"
      label="Text batch GPU time"
      value={work(sum((h) => h.GPUTimeMS))}
    />
    <MetricCard
      level="default"
      label="CPU time"
      value={work(sum((h) => h.CPUSeconds) * 1000)}
    />
    <MetricCard
      level="default"
      label="Peak memory"
      value={size(Math.max(0, ...hours.map((h) => h.PeakRSS)))}
    >
      {size(activity.Now.RSS)} now
    </MetricCard>
    <MetricCard
      level="default"
      label="Peak GPU memory (all apps)"
      value={hours.some((h) => h.PeakVRAM) || activity.Now.VRAM != null
        ? size(Math.max(0, ...hours.map((h) => h.PeakVRAM)))
        : "Unavailable"}
    />
    <MetricCard
      level="default"
      label="Loaded now"
      value={activity.Resident.map((m) => m.Model).join(", ") || "None"}
    >
      {[...new Set(activity.Resident.map((m) => m.Device))].join(", ")}
    </MetricCard>
  </div>
  {#if clients.length}
    <UsageChart {hours} {days} {now} />
    <Table scroll="page" aria-label="Use by app">
      {#snippet header()}
        <TableHeaderCell label="App" sort={sorter} column="client" />
        <TableHeaderCell label="Model" sort={sorter} column="model" />
        <TableHeaderCell label="Texts" numeric sort={sorter} column="texts" />
        <TableHeaderCell label="Tokens" numeric sort={sorter} column="tokens" />
        <TableHeaderCell
          label="Raw vectors"
          numeric
          sort={sorter}
          column="storage"
        />
        <TableHeaderCell
          label="Average request"
          numeric
          sort={sorter}
          column="latency"
        />
        <TableHeaderCell label="Failed" numeric sort={sorter} column="failed" />
      {/snippet}
      {#each sorter.sort(rows) as row}
        <tr>
          <td>{row.client}</td>
          <td>{row.model}</td>
          <td class="numeric">{count(row.Vectors)}</td>
          <td class="numeric">{count(row.Tokens)}</td>
          <td class="numeric">{size(row.VectorBytes)}</td>
          <td class="numeric">
            {(row.LatencyMS / row.Requests).toFixed(0)} ms
          </td>
          <td class="numeric">{count(row.Failed)}</td>
        </tr>
      {/each}
    </Table>
  {:else}
    <EmptyState title="No embeddings in this period" />
  {/if}
{/if}
