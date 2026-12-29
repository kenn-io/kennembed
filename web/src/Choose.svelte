<script lang="ts">
  import { onMount, tick as flush } from "svelte";
  import {
    Button,
    Checkbox,
    Chip,
    FitStages,
    NumberInput,
    PageHeader,
    SegmentedControl,
    SelectDropdown,
    Table,
    TableHeaderCell,
    TableSort,
  } from "@kenn-io/kit-ui";
  import {
    ArrowRight,
    ChartNoAxesColumn,
    Database,
    Cpu,
    FlaskConical,
    HardDrive,
  } from "@lucide/svelte";
  import { type AppSetup, type CatalogModel, type Setup, get } from "./api";
  import Compare from "./Compare.svelte";
  import Details from "./Details.svelte";
  import {
    type App,
    type Benchmark,
    type Model,
    type Need,
    apps,
    benchmarks,
    copyOf,
    duration,
    keywordQuality,
    machines,
    memoryBytes,
    method,
    minutes,
    models,
    quality,
    size,
    workload,
  } from "./choice";
  import { type Column, type Guide, guides } from "./guide";

  let error = $state("");
  let loading = $state(false);
  const MOST = 3;
  const guideOptions = Object.entries(guides).map(([value, { label }]) => ({
    value,
    label,
  }));
  const appOptions = Object.entries(apps).map(([value, { label }]) => ({
    value,
    label,
  }));
  let app = $state<App>("agentsview");
  let setup = $state<Setup>();
  let catalog = $state<CatalogModel[]>([]);
  let machine = $state(3);
  let guide = $state<Guide>("speed");
  let source = $state<"kenn" | Benchmark>("kenn");
  let showAll = $state(false);
  let archives = $state<Record<App, number>>({
    agentsview: apps.agentsview.archive,
    msgvault: apps.msgvault.archive,
    docbank: apps.docbank.archive,
    kata: apps.kata.archive,
  });
  let ticked = $state<string[]>([]);
  let opened = $state.raw<Model>();
  let mode = $state<"list" | "app" | "kit">("list");
  function move(next: typeof mode) {
    mode = next;
    flush().then(() => {
      window.scrollTo(0, 0);
      document
        .querySelector<HTMLElement>("main h1")
        ?.focus({ preventScroll: true });
    });
  }
  function changeApp(next: App) {
    app = next;
    ticked = [];
  }
  let need = $derived<Need>({
    app,
    otherLanguages: guide === "languages",
    machine,
    archive: archives[app],
    memory: setup && machines[machine] === setup.Hardware ? setup.Memory : 0,
  });
  let work = $derived(workload(need));
  const setupOf = (name: string) => setup?.Apps.find((a) => a.App === name);
  let current = $derived(setupOf(app));
  let now = $derived(models.find((m) => m.title === current?.Title));
  let shown = $derived(
    models.filter(
      (m) =>
        showAll ||
        local(m) ||
        m.offered ||
        m === now ||
        ticked.includes(m.title),
    ),
  );
  let chosen = $derived(models.filter((m) => ticked.includes(m.title)));
  const local = (model: Model) => copyOf(model, catalog, setup);
  const time = (model: Model) => minutes(model, need);
  let fastest = $derived(
    shown.filter((m) => time(m) != null).sort((a, b) => time(a)! - time(b)!)[0],
  );
  let last = $derived(
    models.find(
      (m) => m.title === [...ticked].reverse().find((t) => t !== now?.title),
    ),
  );
  let focus = $derived(last && last !== now ? last : fastest);
  let kitLabel = $derived(
    guide === "languages"
      ? "Six languages"
      : {
          agentsview: "Coding sessions",
          msgvault: "Email",
          docbank: "Documents",
          kata: "Five datasets",
        }[app],
  );
  let machineLabel = $derived(machines[machine].split(",")[0]);
  let qualityText = $derived(
    source === "kenn" ? "Kit hybrid" : benchmarks[source].label,
  );
  const score = (model: Model) =>
    source === "kenn" ? quality(model, need) : model.general[source];
  const where = {
    kennembed: "Kennembed",
    ollama: "Ollama",
    server: "another server",
    "": "",
  };
  function status(a: AppSetup | undefined) {
    if (!a) return "";
    if (a.Problem)
      return a.Problem.endsWith("not running")
        ? "Not running"
        : "Can't be read";
    return a.Model ? a.Title || a.Model : "Search by meaning is off";
  }
  let sorter = $derived(
    new TableSort<Model, Column>(
      {
        model: (m) => m.title,
        quality: { value: score, firstDirection: "desc" },
        time,
        memory: (m) => memoryBytes(m, need),
        download: (m) => (local(m) ? 0 : m.download),
        languages: (m) => (m.english ? 0 : 1),
        limit: { value: (m) => m.tokens, firstDirection: "desc" },
      },
      { key: guides[guide].column, direction: guides[guide].direction },
    ),
  );

  function tick(model: Model, on: boolean) {
    ticked = on
      ? [...ticked, model.title]
      : ticked.filter((title) => title !== model.title);
  }
  async function load() {
    loading = true;
    error = "";
    const [list, next] = await Promise.all([
      get<CatalogModel[]>("/api/models").catch(() => {
        error = "Could not check the model cache.";
        return [];
      }),
      get<Setup>("/api/setup").catch(() => undefined),
    ]);
    loading = false;
    catalog = list;
    if (!next) {
      setup = undefined;
      error = "Could not check local apps and hardware.";
      return;
    }
    if (!setup) machine = Math.max(0, machines.indexOf(next.Hardware));
    for (const a of next.Apps)
      if (a.Indexed && a.Indexed !== setupOf(a.App)?.Indexed)
        archives[a.App as App] = a.Indexed;
    setup = next;
  }
  // Usage links here to show how an app's texts can be counted.
  export function show(name: App) {
    changeApp(name);
    move("list");
    opened = models.find((m) => m.title === setupOf(name)?.Title);
  }
  onMount(load);
</script>

{#snippet appTabs()}
  <SegmentedControl
    class="apps"
    ariaLabel="App"
    value={app}
    options={appOptions}
    onchange={(value) => changeApp(value as App)}
  >
    {#snippet segment(option)}
      <span class="app">
        <strong>{option.label}</strong>
        <span>{status(setupOf(option.value)) || "\u00a0"}</span>
      </span>
    {/snippet}
  </SegmentedControl>
{/snippet}
{#snippet appMenu()}
  <SelectDropdown
    title="App"
    value={app}
    options={appOptions}
    onchange={(value) => changeApp(value as App)}
  />
{/snippet}
{#snippet orders()}
  <SegmentedControl
    ariaLabel="Priority"
    value={guide}
    options={guideOptions}
    onchange={(value) => (guide = value as Guide)}
  />
{/snippet}
{#snippet orderMenu()}
  <SelectDropdown
    title="Priority"
    value={guide}
    options={guideOptions}
    onchange={(value) => (guide = value as Guide)}
  />
{/snippet}

{#if mode !== "list"}
  <Compare
    {need}
    {chosen}
    kit={mode === "kit"}
    onback={() => {
      move("list");
      load();
    }}
    onplan={(m) => (opened = m)}
    {local}
  />
{:else}
  <div class="guide">
    <div class="line spread">
      <PageHeader title="Embedding models" />
      <div class="line">
        <Button busy={loading} onclick={load}>Refresh apps</Button><Button
          disabled={!chosen.length || loading}
          onclick={() => move("kit")}
        >
          <FlaskConical size={15} /> Run Kit trial
        </Button>
      </div>
    </div>
    <FitStages stages={[appTabs, appMenu]} />
    {#if error}<p role="alert">{error}</p>{:else if current?.Problem}<p
        class="quiet"
      >
        {current.Problem}. Select a model to try the built-in Kit questions.
      </p>{/if}
    {#if current?.Model}
      <div class="line context">
        <Database size={16} /><span>
          {work.label} uses
          <strong>
            {current.Title || current.Model}
          </strong>{#if current.Provider}
            through {where[current.Provider]}{/if}{#if current.Dimensions}
            · {current.Dimensions} dimensions{/if}{#if current.Indexed}
            · {current.Indexed.toLocaleString("en-US")}
            {work.items} indexed{/if}.
        </span>
      </div>
    {/if}
  </div>

  <section class="models">
    <div class="line focus">
      <h2>What matters most?</h2>
      <FitStages stages={[orders, orderMenu]} />
    </div>
    <div class="insight" aria-live="polite">
      <ChartNoAxesColumn size={19} />
      <div>
        {#if guide === "speed" && focus && time(focus) != null}
          <strong>
            Full rebuild · {duration(time(focus)!)} for {focus.title}
          </strong>
          {#if now && now !== focus && time(now) != null}
            vs. {duration(time(now)!)} for {now.title}{/if} on {machineLabel}.
          {focus.title} reads {focus.english
            ? "English only"
            : "multiple languages"}, up to {focus.tokens.toLocaleString(
            "en-US",
          )} tokens per passage.
        {:else if guide === "memory"}
          <strong>Memory and storage differ.</strong>{#if need.memory}
            This device has {size(need.memory)} of reported memory for inference.{/if}
          Memory is needed while a model runs. Raw vectors stay on disk after indexing.
        {:else if guide === "long"}
          <strong>Longer passages need fewer splits.</strong> Larger limits can preserve
          context across a whole document.
        {:else if guide === "languages"}
          <strong>Multilingual retrieval.</strong>
          {source === "kenn"
            ? "Kit tested six languages."
            : "Public scores do not isolate multilingual tasks."} Check the language
          coverage before weighing scores.
        {:else}
          <strong>Higher scores put relevant answers earlier.</strong>
          {source === "kenn"
            ? "Kit combines keyword and vector search."
            : "These tests measure vector search alone."}
        {/if}
        {#if source === "kenn"}
          <div>
            Keyword search alone scored {keywordQuality(need).toFixed(3)}. Try
            queries that use different words from the answer.
          </div>
        {/if}
      </div>
    </div>
    <div class="line controls">
      <label class="line input">
        Quality
        <SelectDropdown
          title="Quality"
          value={source}
          options={[
            { value: "kenn", label: kitLabel + " · hybrid" },
            ...Object.entries(benchmarks).map(([value, { label }]) => ({
              value,
              label,
            })),
          ]}
          onchange={(value) => (source = value as "kenn" | Benchmark)}
        />
      </label>
      <label class="line input">
        Estimate on
        <SelectDropdown
          title="Estimate on"
          value={String(machine)}
          options={machines.map((label, i) => ({ value: String(i), label }))}
          onchange={(value) => (machine = Number(value))}
        />
      </label>
      <label class="line input">
        {work.items[0].toUpperCase() + work.items.slice(1)} to index
        <NumberInput
          class="archive"
          min={1}
          max={100_000_000}
          value={archives[app]}
          onchange={(value) => (archives[app] = value ?? apps[app].archive)}
        />
      </label>
    </div>
    <div class="line legend">
      <Cpu size={15} /><span>
        Estimates use {machineLabel} benchmarks and one vector per {work.items.slice(
          0,
          -1,
        )}. Run a trial to measure performance on {setup?.Device ||
          "this device"}.
      </span>
    </div>
    <Table scroll="page" aria-label="Models">
      {#snippet header()}
        <TableHeaderCell>
          <span class="kit-sr-only">Compare</span>
        </TableHeaderCell>
        <TableHeaderCell label="Model" sort={sorter} column="model" />
        <TableHeaderCell
          label="nDCG@10"
          numeric
          sort={sorter}
          column="quality"
        />
        <TableHeaderCell
          label="Est. rebuild"
          numeric
          sort={sorter}
          column="time"
        />
        <TableHeaderCell label="Memory" numeric sort={sorter} column="memory" />
        <TableHeaderCell
          label="Model files"
          numeric
          sort={sorter}
          column="download"
        />
        <TableHeaderCell label="Languages" sort={sorter} column="languages" />
        <TableHeaderCell
          label="Passage limit"
          numeric
          sort={sorter}
          column="limit"
        />
      {/snippet}
      {#each sorter.sort(shown) as model (model.title)}
        {@const wait = time(model)}
        {@const copy = local(model)}
        {@const memory = memoryBytes(model, need)}
        <tr
          class:selected={ticked.includes(model.title)}
          class:using={model === now}
        >
          <td>
            <Checkbox
              ariaLabel={`Compare ${model.title}`}
              checked={ticked.includes(model.title)}
              disabled={!ticked.includes(model.title) && ticked.length >= MOST}
              onchange={(on) => tick(model, on)}
            />
          </td>
          <td>
            <span class="name">
              <a
                class="model-link"
                href={"#" + encodeURIComponent(model.title)}
                onclick={(e) => {
                  e.preventDefault();
                  opened = model;
                }}
              >
                {model.title}
              </a>
              {#if model === now}<Chip size="xs" uppercase={false} tone="info">
                  Current family
                </Chip>{/if}
            </span>
          </td>
          <td class="numeric">{score(model)?.toFixed(3) ?? "Not published"}</td>
          <td class="numeric">
            {wait == null ? "Doesn't fit" : duration(wait)}
          </td>
          <td class="numeric">
            {memory != null ? size(memory) : "Doesn’t fit"}
          </td>
          <td class="numeric">
            {#if copy}<span class="available">
                <HardDrive size={14} />{copy.from === "ollama"
                  ? "In Ollama"
                  : "Cached"}
              </span>{:else}{size(model.download)} to download{/if}
          </td>
          <td>{model.english ? "English" : "Multilingual"}</td>
          <td class="numeric">{model.tokens.toLocaleString("en-US")} tokens</td>
        </tr>
      {/each}
    </Table>
    <div class="line spread">
      {#if showAll || shown.length < models.length}<Button
          size="sm"
          onclick={() => (showAll = !showAll)}
        >
          {showAll
            ? "Show fewer models"
            : "Show all " + models.length + " models"}
        </Button>{/if}
      <span class="quiet">
        {qualityText} · Higher scores rank answers earlier · {source === "kenn"
          ? work.evidence
          : benchmarks[source].about}
        <a href={source === "kenn" ? method : benchmarks[source].link}>
          Method
        </a>
      </span>
    </div>
  </section>
  <div class="tray" class:empty={!ticked.length}>
    <div>
      <strong>
        {ticked.length
          ? ticked.join("  +  ")
          : "Compare on " + work.label + " " + work.items}
      </strong>
      <p>
        {current?.Problem
          ? "Start " +
            work.label +
            " and refresh apps to compare on your own data."
          : ticked.length < 2
            ? "Select one model for a Kit trial or two to three for a side-by-side search."
            : "Review the sample and downloads before running."}
      </p>
    </div>
    <div class="line">
      {#if ticked.length}<Button onclick={() => (ticked = [])}>
          Clear
        </Button>{/if}
      {#if ticked.length}<Button disabled={loading} onclick={() => move("kit")}>
          Kit trial
        </Button>{/if}
      <Button
        size="lg"
        tone="info"
        surface="solid"
        disabled={ticked.length < 2 ||
          !!current?.Problem ||
          !current ||
          loading}
        onclick={() => move("app")}
      >
        Compare{ticked.length >= 2 ? " " + ticked.length + " models" : ""}
        <ArrowRight size={16} />
      </Button>
    </div>
  </div>
{/if}

{#if opened}
  <Details
    model={opened}
    {need}
    minutes={time(opened)}
    {current}
    copy={local(opened)}
    onclose={() => (opened = undefined)}
  />
{/if}
