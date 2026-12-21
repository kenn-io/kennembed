<script lang="ts">
  import { onDestroy } from "svelte";
  import {
    Button,
    Chip,
    Notice,
    SearchInput,
    SelectDropdown,
    Spinner,
  } from "@kenn-io/kit-ui";
  import {
    type CatalogModel,
    type Document,
    type Finding,
    type Index,
    message,
    post,
  } from "./api";
  import { type Vote, elapsed, identical, preferred, tally } from "./blind";
  import {
    type Model,
    type Need,
    models,
    quality,
    size,
    workload,
  } from "./choice";
  import { sample } from "./sample";

  let {
    need,
    pick,
    now,
    nowReference,
    catalog,
    agentsview,
    oncached,
    onchoose,
  }: {
    need: Need;
    pick: Model;
    now: Model | undefined;
    nowReference: string | undefined;
    catalog: CatalogModel[];
    agentsview: boolean;
    oncached: () => void;
    onchoose: (title: string) => void;
  } = $props();

  type Side = { model: Model; reference: string };
  type Round = { query: string; sides: [number, number]; hits: number[][] };

  let rival = $state<string>();
  let files = $state<File[]>([]);
  let fileInput = $state<HTMLInputElement>();
  let stage = $state<"setup" | "indexing" | "testing" | "revealed">("setup");
  let progress = $state("");
  let error = $state("");
  let abort: AbortController | undefined;

  // Raw keeps each model identical to the one in the published list.
  let contenders = $state.raw<[Side, Side]>();
  let documents = $state<Document[]>([]);
  let indexes = $state<Index[]>([]);
  let query = $state("");
  let searching = $state(false);
  let round = $state<Round>();
  let votes = $state<Vote[]>([]);

  let live = $derived(need.app === "agentsview" && agentsview && !files.length);
  let opponent = $derived(
    models.find((m) => m.title === rival && m !== pick) ??
      (now !== pick ? now : undefined) ??
      models
        .filter((m) => m.offered && m !== pick)
        .reduce((a, b) => (quality(b, need) > quality(a, need) ? b : a)),
  );
  const refer = (model: Model): Side => ({
    model,
    reference: model === now && nowReference ? nowReference : model.name,
  });
  const missing = ({ reference, model }: Side) =>
    !reference.startsWith("ollama:") &&
    !catalog.find((m) => m.Name === reference)?.Cached
      ? model.download
      : 0;
  let download = $derived(missing(refer(pick)) + missing(refer(opponent)));
  let suggestions = $derived(
    [...new Set(documents.map((d) => d.Title))]
      .filter((t) => t && t.length < 60 && !votes.some((v) => v.query === t))
      .slice(0, 5),
  );
  let result = $derived(tally(votes));
  let favorite = $derived(preferred(votes));

  async function start() {
    const signal = (abort = new AbortController()).signal;
    const sides: [Side, Side] = [refer(pick), refer(opponent)];
    contenders = sides;
    stage = "indexing";
    error = "";
    votes = [];
    indexes = [];
    round = undefined;
    try {
      progress = live ? "Reading recent sessions" : "Reading files";
      const chosen: Document[] = [];
      for (const file of files)
        chosen.push(...sample(file.name, await file.text()));
      const trial = await post<{ Documents: Document[] }>(
        "/api/trial",
        live
          ? { AgentsView: true }
          : { Documents: chosen.filter((d) => d.Text.trim()).slice(0, 400) },
        signal,
      );
      documents = trial.Documents;
      for (const side of sides) {
        progress = `Indexing ${documents.length} ${workload(need).items} with ${side.model.title}`;
        indexes.push(
          await post<Index>(
            "/api/trial/index",
            {
              Model: side.reference,
              Download: missing(side) > 0,
              QueryPrefix: side.model.queryPrefix,
              DocumentPrefix: side.model.documentPrefix,
            },
            signal,
          ),
        );
      }
      oncached();
      stage = "testing";
    } catch (e) {
      if (!signal.aborted) error = message(e);
      stage = "setup";
    }
  }

  async function search(text: string) {
    if (!text.trim() || !contenders || searching) return;
    query = text;
    searching = true;
    error = "";
    try {
      const found = await post<Finding[]>("/api/trial/search", { Query: text });
      const hits = contenders.map(
        (side) => found.find((f) => f.Model === side.reference)!.Hits,
      );
      // Shuffle sides each time so a position never gives a model away.
      const first = crypto.getRandomValues(new Uint8Array(1))[0] & 1;
      round = { query: text, sides: [first, 1 - first], hits };
      if (identical(hits[0], hits[1]))
        votes.push({ query: text, winner: null, identical: true });
    } catch (e) {
      error = message(e);
    } finally {
      searching = false;
    }
  }

  function vote(side: number | null) {
    if (!round) return;
    votes.push({
      query: round.query,
      winner: side === null ? null : (round.sides[side] as 0 | 1),
      identical: false,
    });
    next();
  }
  function next() {
    round = undefined;
    query = "";
  }
  function keys(event: KeyboardEvent) {
    if (stage !== "testing" || !round || same) return;
    if (event.target instanceof HTMLInputElement) return;
    const side = { ArrowLeft: 0, ArrowRight: 1, ArrowDown: null }[event.key];
    if (side === undefined) return;
    event.preventDefault();
    vote(side);
  }
  let same = $derived(
    round !== undefined && identical(round.hits[0], round.hits[1]),
  );
  // Both sides embed the same text, so their times compare directly.
  let faster = $derived(
    indexes.length === 2 && indexes[1].IndexMS < indexes[0].IndexMS ? 1 : 0,
  );
  let lead = $derived(
    indexes.length === 2
      ? indexes[1 - faster].IndexMS / indexes[faster].IndexMS
      : 1,
  );
  const onlyHere = (hit: number, side: number) =>
    !same && !round!.hits[round!.sides[1 - side]].includes(hit);
  onDestroy(() => abort?.abort());
</script>

<svelte:window onkeydown={keys} />

<h2>Blind test</h2>
{#if error}<Notice tone="error" message={error} />{/if}

{#if stage === "setup"}
  <p class="lead">
    Search your own {workload(need).items}, pick the better results, then see
    which model found them.
  </p>
  <div class="setup">
    <span>{pick.title} against</span>
    <SelectDropdown
      title="Other model"
      value={opponent.title}
      options={models
        .filter((m) => m !== pick)
        .map((m) => ({ value: m.title, label: m.title }))}
      onchange={(value) => (rival = value)}
    />
    <input
      bind:this={fileInput}
      type="file"
      multiple
      hidden
      accept=".jsonl,.md,.txt"
      onchange={() => (files = [...(fileInput?.files ?? [])])}
    />
    {#if live || files.length}
      <Button tone="info" surface="solid" onclick={start}
        >{download
          ? `Download ${size(download)} and start`
          : "Start blind test"}</Button
      >
    {/if}
    <Button onclick={() => fileInput?.click()}
      >{files.length
        ? `${files.length} file${files.length === 1 ? "" : "s"} chosen`
        : live
          ? "Use files instead"
          : "Choose files"}</Button
    >
    {#if files.length && need.app === "agentsview" && agentsview}
      <Button onclick={() => (files = [])}>Use recent sessions</Button>
    {/if}
  </div>
  <p class="quiet">
    {live
      ? "Reads up to 384 messages from your 24 latest sessions."
      : "Markdown, text, Kata exports or AgentsView exports, up to 4 MB."}
    The sample stays in memory on this computer and is dropped after 30 idle minutes.
  </p>
{:else if stage === "indexing"}
  <div class="setup" role="status">
    <Spinner size={16} />
    <span>{progress}</span>
    <Button size="sm" onclick={() => abort?.abort()}>Cancel</Button>
  </div>
{:else if stage === "testing"}
  <form
    class="search"
    onsubmit={(event) => {
      event.preventDefault();
      search(query);
    }}
  >
    <SearchInput
      block
      size="lg"
      bind:value={query}
      placeholder={`Search ${documents.length} ${workload(need).items}`}
    />
    <Button type="submit" tone="info" surface="solid" size="lg" busy={searching}
      >Search</Button
    >
  </form>
  {#if round}
    {#if same}
      <div class="verdict-row">
        <strong>Both models found the same results.</strong>
        <Button tone="info" surface="solid" onclick={next}>Next search</Button>
      </div>
    {/if}
    <div class="sides" class:one={same}>
      {#each same ? [0] : [0, 1] as side}
        <div class="side">
          <ol>
            {#each round.hits[round.sides[side]] as hit}
              <li>
                <strong>{documents[hit].Title}</strong>
                {#if onlyHere(hit, side)}<Chip
                    size="xs"
                    uppercase={false}
                    tone="info">Only here</Chip
                  >{/if}
                <p>{documents[hit].Text}</p>
              </li>
            {/each}
          </ol>
          {#if !same}
            <Button size="lg" onclick={() => vote(side)}
              >{side === 0 ? "← Left is better" : "Right is better →"}</Button
            >
          {/if}
        </div>
      {/each}
    </div>
    {#if !same}
      <Button class="tie" onclick={() => vote(null)}>↓ No difference</Button>
    {/if}
  {:else if suggestions.length}
    <div class="suggestions">
      <span>Try a recent topic</span>
      {#each suggestions as text}
        <Button size="sm" onclick={() => search(text)}>{text}</Button>
      {/each}
    </div>
  {/if}
  {#if votes.length && (!round || same)}
    <div class="verdict-row">
      <span>
        {votes.length} search{votes.length === 1 ? "" : "es"} compared
      </span>
      <Button onclick={() => (stage = "revealed")}>Reveal the models</Button>
    </div>
  {/if}
{:else if contenders}
  <p class="verdict">
    {#if favorite !== null}
      You preferred {contenders[favorite].model.title}
    {:else if result.ties === votes.length}
      You saw no difference
    {:else}
      No clear favorite
    {/if}
  </p>
  {#if lead >= 1.5}
    <p class="lead">
      {contenders[faster].model.title} was about {Math.round(lead)} times faster on
      this computer.
    </p>
  {/if}
  <div class="score">
    {#each contenders as side, i}
      <div>
        <strong>{side.model.title}</strong>
        <span class="wins">
          better in {result.wins[i]} of {votes.length}
        </span>
        <span>
          Indexed the sample in {elapsed(indexes[i].IndexMS)}
        </span>
        <Button
          tone={favorite === i ? "info" : "neutral"}
          surface={favorite === i ? "solid" : "outline"}
          onclick={() => onchoose(side.model.title)}
          >{side.model === now
            ? `Keep ${side.model.title}`
            : `Use ${side.model.title}`}</Button
        >
      </div>
    {/each}
  </div>
  <ol class="ballots">
    {#each votes as { query, winner, identical }}
      <li>
        <span>{query}</span>
        <span>
          {winner !== null
            ? contenders[winner].model.title
            : identical
              ? "Same results"
              : "No difference"}
        </span>
      </li>
    {/each}
  </ol>
  <div class="setup">
    <Button onclick={() => (stage = "testing")}>Search again</Button>
    <Button onclick={() => (stage = "setup")}>New blind test</Button>
  </div>
{/if}
