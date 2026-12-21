<script lang="ts">
  import { onMount } from "svelte";
  import {
    EmptyState,
    Notice,
    PageHeader,
    SegmentedControl,
    Table,
  } from "@kenn-io/kit-ui";
  import { get, message } from "./api";
  import { duration, identify, size } from "./choice";
  import { type Activity, byClient, slots } from "./usage";

  let activity = $state<Activity>();
  let error = $state("");
  let days = $state(7);

  let columns = $derived(slots(activity?.Hours ?? [], days, new Date()));
  let hours = $derived(
    activity?.Hours.filter(
      (h) => h.Start * 1000 >= columns[0].start.getTime(),
    ) ?? [],
  );
  let clients = $derived(byClient(hours));
  let peak = $derived(Math.max(1, ...columns.map((c) => c.vectors)));
  const sum = (pick: (h: Activity["Hours"][number]) => number) =>
    hours.reduce((total, h) => total + pick(h), 0);
  const count = (n: number) => n.toLocaleString("en-US");
  const work = (ms: number) =>
    ms < 60_000 ? `${(ms / 1000).toFixed(1)} seconds` : duration(ms / 60_000);
  const label = (at: Date) =>
    at.toLocaleString(
      "en-US",
      days === 1
        ? { hour: "numeric" }
        : { weekday: days === 7 ? "short" : undefined, month: "short", day: "numeric" },
    );
  const names: Record<string, string> = {
    agentsview: "AgentsView",
    docbank: "Docbank",
    kata: "Kata",
    msgvault: "msgvault",
    forge: "Forge",
    trial: "Blind tests",
    other: "Other clients",
  };
  const split = (key: string) => {
    const [client, model] = key.split(" / ");
    return { client: names[client] ?? client, model };
  };

  onMount(() => {
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      if (!document.hidden)
        try {
          activity = await get<Activity>("/api/activity");
          error = "";
        } catch (e) {
          error = message(e);
        }
      timer = setTimeout(refresh, 3000);
    };
    refresh();
    return () => clearTimeout(timer);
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
{#if error || activity?.Warning}
  <Notice tone="warning" message={error || activity?.Warning} />
{/if}
{#if activity}
  <dl class="facts">
    <div>
      <dt>GPU time</dt>
      <dd>{work(sum((h) => h.GPUTimeMS))}</dd>
    </div>
    <div>
      <dt>CPU time</dt>
      <dd>{work(sum((h) => h.CPUSeconds) * 1000)}</dd>
    </div>
    <div>
      <dt>Peak memory</dt>
      <dd>{size(Math.max(0, ...hours.map((h) => h.PeakRSS)))}</dd>
      <dd class="was">{size(activity.Now.RSS)} now</dd>
    </div>
    <div>
      <dt>Loaded now</dt>
      {#each activity.Resident as model}
        <dd>
          {identify(model.Model)?.title ?? model.Model.split(/[\\/]/).pop()}
        </dd>
        <dd class="was">{model.Device}</dd>
      {:else}<dd>None</dd>{/each}
    </div>
  </dl>
  {#if clients.length}
    <figure>
      <figcaption>
        Texts embedded per {days === 1 ? "hour" : "day"}
        <span>{count(peak)} at peak</span>
      </figcaption>
      <div class="columns">
        {#each columns as column}
          <div
            class="column"
            title={`${label(column.start)}: ${count(column.vectors)}`}
          >
            <span style:height={`${(column.vectors / peak) * 100}%`}></span>
          </div>
        {/each}
      </div>
      <div class="ends">
        <span>{label(columns[0].start)}</span>
        <span>{label(columns[columns.length - 1].start)}</span>
      </div>
    </figure>
    <Table unsorted scroll="page" aria-label="Use by app">
      {#snippet header()}
        <th>App</th><th>Model</th><th>Texts</th><th>Tokens</th><th>
          Vector storage
        </th><th>Average request</th><th>Failed</th>
      {/snippet}
      {#each clients as [key, use]}
        {@const { client, model } = split(key)}
        <tr>
          <td>{client}</td><td>{model}</td><td>{count(use.Vectors)}</td><td>
            {count(use.Tokens)}
          </td><td>{size(use.VectorBytes)}</td><td>
            {(use.LatencyMS / use.Requests).toFixed(0)} ms
          </td><td>{count(use.Failed)}</td>
        </tr>
      {/each}
    </Table>
  {:else}
    <EmptyState title="No embeddings in this period" />
  {/if}
{/if}
