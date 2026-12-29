<script lang="ts">
  import { DetailDrawer } from "@kenn-io/kit-ui";
  import { ExternalLink } from "@lucide/svelte";
  import {
    type Benchmark,
    type Model,
    type Need,
    benchmarks,
    duration,
    indexBytes,
    memoryBytes,
    quality,
    size,
    workload,
  } from "./choice";
  import type { AppSetup } from "./api";

  let {
    model,
    need,
    minutes: time,
    current,
    copy,
    onclose,
  }: {
    model: Model;
    need: Need;
    minutes: number | null;
    current: AppSetup | undefined;
    copy: { reference: string; from: "kennembed" | "ollama" } | undefined;
    onclose: () => void;
  } = $props();

  let work = $derived(workload(need));
  let memory = $derived(memoryBytes(model, need));
  const page = (name: string) => `https://huggingface.co/${name.split(":")[0]}`;
</script>

<DetailDrawer title={model.title} {onclose}>
  <div class="details">
    <div class="line">
      <a href={page(model.name)}>Hugging Face <ExternalLink size={12} /></a>
    </div>
    <dl>
      <dt>Kit hybrid nDCG@10</dt>
      <dd>
        {quality(model, need).toFixed(3)}
        <span class="quiet">in {work.evidence}</span>
      </dd>
      <dt>Est. indexing time</dt>
      <dd>{time == null ? "Doesn't fit" : duration(time)}</dd>
      <dt>Benchmark memory</dt>
      <dd>{memory == null ? "Doesn't fit" : size(memory)}</dd>
      <dt>Raw vectors</dt>
      <dd>
        {size(indexBytes(model.dimensions, need.archive))} for {need.archive.toLocaleString(
          "en-US",
        )} vectors at {model.dimensions} dimensions
      </dd>
      <dt>Download</dt>
      <dd>{copy ? "On this computer" : size(model.download)}</dd>
      <dt>Languages</dt>
      <dd>{model.english ? "English" : "Multilingual"}</dd>
      <dt>Reads at once</dt>
      <dd>{model.tokens.toLocaleString("en-US")} tokens</dd>
    </dl>

    <h3>Public benchmarks</h3>
    <dl>
      {#each Object.entries(benchmarks) as [name, { label, link, about }]}
        {@const score = model.general[name as Benchmark]}
        <dt><a href={link}>{label}</a></dt>
        <dd>
          {score?.toFixed(3) ?? "Not published"}
          <span class="quiet">{about}</span>
        </dd>
      {/each}
    </dl>

    {#if current?.Model}
      <h3>Current {work.label} index</h3>
      <dl>
        <dt>Model ID</dt>
        <dd class="whole">{current.Model}</dd>
        <dt>Dimensions</dt>
        <dd>{current.Dimensions || "Unknown"}</dd>
      </dl>
    {/if}

    <h3>Proposed Kennembed setup for {work.label}</h3>
    <p>
      {copy ? "Use the existing weights" : "Download " + size(model.download)}.
      Rebuild the index if you change the weights, dimensions or prefixes, even
      within the same model family.
    </p>
    <dl>
      <dt>Server URL</dt>
      <dd class="whole">{location.origin}/{need.app}/v1</dd>
      <dt>Model ID</dt>
      <dd class="whole">{copy?.reference ?? model.name}</dd>
      <dt>Dimensions</dt>
      <dd>{model.dimensions}</dd>
      {#if model.queryPrefix}<dt>Query prefix</dt>
        <dd class="whole">{JSON.stringify(model.queryPrefix)}</dd>{/if}
      {#if model.documentPrefix}<dt>Document prefix</dt>
        <dd class="whole">{JSON.stringify(model.documentPrefix)}</dd>{/if}
    </dl>
    <p class="quiet">
      Use this URL to group requests under {work.label} in Usage. For a stable port,
      start Kennembed with <code>--listen 127.0.0.1:8421</code>. Trials leave
      your settings and indexes unchanged.
    </p>
  </div>
</DetailDrawer>
