<script lang="ts">
  import { Chip, DetailDrawer } from "@kenn-io/kit-ui";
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
    // Set when the app uses this model today.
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
      {#if current}<Chip uppercase={false} tone="warning">In use</Chip>{/if}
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
        )} vectors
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

    <h3>{work.label} setup</h3>
    {#if current}
      <p>
        Already in use through {current.Provider === "ollama"
          ? "Ollama"
          : current.Provider === "kennembed"
            ? "Kennembed"
            : "another server"}. Keeping the existing index requires no rebuild.
      </p>
    {:else}
      <p>
        {copy
          ? "Use the existing weights"
          : "Download " + size(model.download)}, set {work.label} to {model.title}
        with {model.dimensions} dimensions and rebuild the index for {need.archive.toLocaleString(
          "en-US",
        )}
        {work.items}.
      </p>
    {/if}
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
