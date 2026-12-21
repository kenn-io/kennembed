<script lang="ts">
  import { onMount } from "svelte";
  import {
    Button,
    Checkbox,
    Chip,
    CopyButton,
    NumberInput,
    SegmentedControl,
    SelectDropdown,
  } from "@kenn-io/kit-ui";
  import { ExternalLink } from "@lucide/svelte";
  import { get, type CatalogModel, type Setup } from "./api";
  import BlindTest from "./BlindTest.svelte";
  import {
    CLOSE,
    type App,
    type Benchmark,
    type Model,
    type Need,
    apps,
    benchmarks,
    compare,
    duration,
    fits,
    identify,
    indexBytes,
    keywordQuality,
    machines,
    memoryBytes,
    method,
    minutes,
    models,
    quality,
    size,
    suggest,
    workload,
  } from "./choice";
  import { switchSteps } from "./switch";

  type Cost = "time" | "index" | "memory" | "download";
  const NOTHING = "Nothing yet";
  const scores =
    "https://github.com/kenn-io/kennembed/blob/main/docs/benchmarks.md";

  let app = $state<App>("agentsview");
  let setup = $state<Setup>();
  let catalog = $state<CatalogModel[]>([]);
  let machine = $state(3);
  let otherLanguages = $state(false);
  let cost = $state<Cost>("time");
  let archives = $state<Record<App, number>>({
    agentsview: apps.agentsview.archive,
    msgvault: apps.msgvault.archive,
    docbank: apps.docbank.archive,
    kata: apps.kata.archive,
  });
  let current = $state<Record<App, string>>({
    agentsview: NOTHING,
    msgvault: NOTHING,
    docbank: NOTHING,
    kata: NOTHING,
  });
  let source = $state<"kenn" | Benchmark>("kenn");
  let showAll = $state(false);
  // Null follows the suggestion as the answers above it change.
  let picked = $state<string | null>(null);

  let need = $derived<Need>({
    app,
    otherLanguages,
    machine,
    archive: archives[app],
    memory:
      setup && machines[machine] === setup.Hardware ? setup.Memory : 0,
  });
  let work = $derived(workload(need));
  let suggested = $derived(suggest(need));
  let pick = $derived(models.find((m) => m.title === picked) ?? suggested);
  let now = $derived(models.find((m) => m.title === current[app]));
  let keyword = $derived(keywordQuality(need));

  function amount(model: Model, kind: Cost): number | null {
    if (kind === "time") return minutes(model, need);
    if (kind === "memory") return memoryBytes(model, need);
    if (kind === "download") return here(model) ? 0 : model.download;
    return indexBytes(model.dimensions, need.archive);
  }
  function show(value: number | null, kind: Cost): string {
    if (value == null) return "Doesn't fit";
    if (kind === "time") return duration(value);
    return kind === "download" && !value ? "Already here" : size(value);
  }
  const here = (model: Model) =>
    (model === now && nowReference !== undefined) ||
    catalog.some((m) => m.Name === model.name && m.Cached);
  const gigabytes = (bytes: number) => `${Math.round(bytes / 2 ** 30)} GB`;

  const score = (model: Model) =>
    source === "kenn" ? quality(model, need) : model.general[source];

  let rows = $derived(
    models
      .filter((m) => showAll || m.offered || m === now || m === pick)
      .sort(
        (a, b) => (amount(a, cost) ?? Infinity) - (amount(b, cost) ?? Infinity),
      ),
  );
  let highest = $derived(Math.max(...models.map((m) => amount(m, cost) ?? 0)));

  let headline = $derived(
    now === pick
      ? `Keep ${work.label} on ${pick.title}`
      : `${now ? "Move" : "Start"} ${work.label} ${now ? "to" : "on"} ${pick.title}`,
  );
  let facts = $derived(
    (
      [
        [now ? "Rebuild the index" : "Build the index", "time"],
        ["Index size", "index"],
        ["Memory while running", "memory"],
      ] as [string, Cost][]
    ).map(([label, kind]) => ({
      kind,
      label,
      value: show(amount(pick, kind), kind),
      was: now && now !== pick ? show(amount(now, kind), kind) : "",
    })),
  );
  // Ollama already holds the weights AgentsView uses, so run those.
  let nowReference = $derived(
    app === "agentsview" &&
      setup?.AgentsView?.Reference &&
      identify(setup.AgentsView.Model) === now
      ? setup.AgentsView.Reference
      : undefined,
  );

  async function loadCatalog() {
    catalog = await get<CatalogModel[]>("/api/models").catch(() => []);
  }
  onMount(async () => {
    loadCatalog();
    setup = await get<Setup>("/api/setup").catch(() => undefined);
    if (!setup) return;
    machine = Math.max(0, machines.indexOf(setup.Hardware));
    if (setup.AgentsView) {
      archives.agentsview = setup.AgentsView.Indexed || archives.agentsview;
      current.agentsview = identify(setup.AgentsView.Model)?.title ?? NOTHING;
    }
  });
</script>

<div class="question">
  <SegmentedControl
    ariaLabel="App"
    value={app}
    options={Object.entries(apps).map(([value, { label }]) => ({
      value,
      label,
    }))}
    onchange={(value) => {
      app = value as App;
      picked = null;
    }}
  />
  <label>
    Now using
    <SelectDropdown
      title="Current model"
      value={current[app]}
      options={[NOTHING, ...models.map((m) => m.title)].map((value) => ({
        value,
        label: value,
      }))}
      onchange={(value) => (current[app] = value)}
    />
  </label>
  <label>
    {work.items[0].toUpperCase() + work.items.slice(1)} to index
    <NumberInput
      class="archive"
      min={1}
      max={100_000_000}
      value={archives[app]}
      onchange={(value) => (archives[app] = value ?? apps[app].archive)}
    />
  </label>
  <Checkbox
    bind:checked={otherLanguages}
    label="Languages other than English"
    onchange={() => (picked = null)}
  />
</div>

<section class="answer" aria-live="polite">
  <div>
    <h1>{headline}</h1>
    <p>
      {#if now && now !== pick}
        {compare(pick, now, need)}
      {:else if pick === suggested}
        The fastest built-in model that scores within {CLOSE} of the best.
      {:else}
        {compare(pick, suggested, need)}
      {/if}
      {#if otherLanguages && pick.english}It only understands English.{/if}
    </p>
  </div>
  <div class="actions">
    <Button
      tone="info"
      surface="solid"
      size="lg"
      onclick={() =>
        document.getElementById("blind")?.scrollIntoView({ behavior: "smooth" })}
      >Try it on my searches</Button
    >
    {#if picked && pick !== suggested}
      <Button size="lg" onclick={() => (picked = null)}
        >Back to {suggested.title}</Button
      >
    {/if}
  </div>
  <dl>
    {#each facts as fact}
      <div>
        <dt>{fact.label}</dt>
        <dd>{fact.value}</dd>
        {#if fact.was}<dd class="was">{fact.was} with {now?.title}</dd>{/if}
        {#if fact.kind === "memory" && need.memory}<dd class="was">
            This computer has {gigabytes(need.memory)}
          </dd>{/if}
      </div>
    {/each}
    <div>
      <dt>Download</dt>
      <dd>
        {show(amount(pick, "download"), "download")}
      </dd>
      <dd class="was">
        <a href={`https://huggingface.co/${pick.name.split(":")[0]}`}
          >Hugging Face <ExternalLink size={12} /></a
        >
      </dd>
    </div>
  </dl>
</section>

<section class="field-chart" aria-labelledby="field-title">
  <h2 id="field-title" class="kit-sr-only">All models</h2>
  <div class="heads">
    <div class="quality-head">
      <strong>Search quality</strong>
      <SegmentedControl
        ariaLabel="Quality measured by"
        value={source}
        options={[
          { value: "kenn", label: "Kenn tests" },
          ...Object.entries(benchmarks).map(([value, { label }]) => ({
            value,
            label,
          })),
        ]}
        onchange={(value) => (source = value as typeof source)}
      />
    </div>
    <span></span>
    <div class="cost-head">
      <SegmentedControl
        ariaLabel="Cost"
        value={cost}
        options={[
          { value: "time", label: "Indexing time" },
          { value: "index", label: "Index size" },
          { value: "memory", label: "Memory" },
          { value: "download", label: "Download" },
        ]}
        onchange={(value) => (cost = value as Cost)}
      />
    </div>
  </div>
  <div class="rows" role="radiogroup" aria-label="Model">
    {#each rows as model (model.title)}
      {@const value = amount(model, cost)}
      {@const points = score(model)}
      <label
        class="row"
        class:pick={model === pick}
        class:now={model === now}
        class:unfit={!fits(model, need) || (otherLanguages && model.english)}
      >
        <!-- kit-ui-check-ignore: RadioGroup options hold a text label, not chart bars -->
        <input
          type="radio"
          name="model"
          class="kit-sr-only"
          checked={model === pick}
          onchange={() => (picked = model.title)}
          aria-label={`${model.title}, quality ${points?.toFixed(3) ?? "not published"}, ${show(value, cost)}`}
        />
        <span class="gain">
          <span class="number">{points?.toFixed(3) ?? "No score"}</span>
          <span class="track">
            <span class="bar" style:width={`${(points ?? 0) * 100}%`}></span>
            {#if source === "kenn"}<span
                class="keyword"
                style:right={`${keyword * 100}%`}
              ></span>{/if}
          </span>
        </span>
        <span class="name">
          <span class="title">
            {model.title}
            {#if model === now}<Chip size="xs" uppercase={false} tone="warning"
                >Now</Chip
              >{/if}
            {#if model === suggested}<Chip
                size="xs"
                uppercase={false}
                tone="info">Suggested</Chip
              >{/if}
          </span>
          <span class="reason">
            {#if fits(model, need) || !need.memory}
              {model.reason}
            {:else}
              Needs {show(amount(model, "memory"), "memory")} of your {gigabytes(
                need.memory,
              )}
            {/if}
          </span>
        </span>
        <span class="cost">
          <span class="track">
            <span
              class="bar"
              style:width={`${value == null ? 0 : Math.max(0.4, (value / highest) * 100)}%`}
            ></span>
          </span>
          <span class="number">{show(value, cost)}</span>
        </span>
      </label>
    {/each}
  </div>
  <div class="notes">
    <Button size="sm" onclick={() => (showAll = !showAll)}
      >{showAll
        ? "Show built-in models only"
        : "Show other tested models"}</Button
    >
    {#if source === "kenn"}
      <p>
        <span class="keyword-key"></span>Keyword search alone scores
        {keyword.toFixed(3)}{#if keyword >= quality(pick, need)}, because these
          searches reuse words from the text they look for. Your own searches may
          not.{:else}.{/if}
      </p>
      <p>
        Scores are nDCG@10 from {work.evidence}. 1 means every right answer came
        first. <a href={method}>Method and limits</a>
      </p>
    {:else}
      <p>
        {benchmarks[source].about}
        <a href={benchmarks[source].link}>About {benchmarks[source].label}</a>
      </p>
      <p>
        Scores are nDCG@10 for meaning alone, from the original weights. Kenn
        apps also match keywords. In Kenn tests that cut the gap between Granite
        30M and Nemotron 8B from 0.120 to 0.049.
        <a href={scores}>Where the scores come from</a>
      </p>
    {/if}
    <label>
      Costs measured on
      <SelectDropdown
        title="Benchmark machine"
        value={String(machine)}
        options={machines.map((label, i) => ({ value: String(i), label }))}
        onchange={(value) => (machine = Number(value))}
      />
    </label>
  </div>
</section>

<section id="blind">
  {#key app}
    <BlindTest
      {need}
      {pick}
      {now}
      {nowReference}
      {catalog}
      agentsview={Boolean(setup?.AgentsView)}
      oncached={loadCatalog}
      onchoose={(title) => {
        picked = title;
        document
          .getElementById("switch")
          ?.scrollIntoView({ behavior: "smooth" });
      }}
    />
  {/key}
</section>

{#if now !== pick}
  <section id="switch">
    <h2>
      {now ? "Switch" : "Set up"}
      {work.label}
      {now ? "to" : "with"}
      {pick.title}
    </h2>
    {#each switchSteps(app, pick) as step}
      <div class="step">
        <h3>{step.title}</h3>
        <CopyButton text={step.code} ariaLabel={`Copy: ${step.title}`} />
        <pre>{step.code}</pre>
      </div>
    {/each}
  </section>
{/if}
