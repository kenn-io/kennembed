<script lang="ts">
  import { Table } from "@kenn-io/kit-ui";
  import data from "./reference.json";
  let set = $state(5),
    mode = $state(1),
    host = $state(2);
  const sets = [
    "Coding sessions",
    "Enron mail",
    "Long documents",
    "Multilingual",
    "Document OCR",
    "Five-set average",
  ];
  const hosts = [
    "EPYC 7763 · 1 core",
    "T600 · 4 GB",
    "RTX A4000 · 16 GB",
    "Apple M4 · 24 GB",
  ];
  const memory = ["Peak RAM", "Peak VRAM", "VRAM increase", "Unified RAM"];
  let rows = $derived(
    [...data.models].sort((a, b) => b.scores[set][mode] - a.scores[set][mode]),
  );
</script>

<h2>Published benchmarks</h2>
<p>
  Kit lab · 16 December 2026 · Kennembed v0.2.1 · 470 queries across five
  datasets
</p>
<div class="controls">
  <label>
    Retrieval set<select bind:value={set}>
      {#each sets as s, i}<option value={i}>{s}</option>{/each}
    </select>
  </label>
  <label>
    Search method<select bind:value={mode}>
      <option value={1}>Hybrid</option><option value={0}>Vector only</option>
    </select>
  </label>
  <label>
    Indexing hardware<select bind:value={host}>
      {#each hosts as h, i}<option value={i}>{h}</option>{/each}
    </select>
  </label>
</div>
<Table unsorted scroll="page" aria-label="Published model measurements">
  {#snippet header()}<th>Model</th><th>nDCG@10</th><th>50k chunks</th><th>
      {memory[host]}
    </th><th>Download</th><th>Dimensions</th>{/snippet}
  {#each rows as m}
    {@const score = m.scores[set][mode]}
    <tr>
      <td title={m.name}>{m.title}</td><td>
        <div class="score">
          <div class="track">
            <div style:width={score * 100 + "%"}></div>
            <i style:left={data.bm25[set] * 100 + "%"}></i>
          </div>
          {score.toFixed(3)}
        </div>
      </td>
      <td class:warn={m.times[host] === "OOM"}>
        {m.times[host] === "OOM" ? "Out of memory" : m.times[host]}
      </td>
      <td>{m.memory[host]}</td><td>{m.download}</td><td>{m.dims}</td>
    </tr>
  {/each}
</Table>
<p>
  The vertical mark shows keyword search (BM25) at {data.bm25[set].toFixed(3)}.
  Higher scores mean relevant documents appear earlier in the first ten results.
</p>
<p>
  Times project a first index of 50,000 chunks. {[
    "CPU samples contain 5–50 chunks.",
    "T600 samples contain 100 chunks.",
    "VRAM increase is relative to a desktop using 2,651 MiB.",
    "Unified memory includes CPU and GPU use.",
  ][host]} Changing hardware only affects the cost columns.
  <a
    href="https://github.com/kenn-io/kit/blob/500523f70281e9728953af921b9f71517464a689/docs/embedding-models.md"
    target="_blank"
    rel="noreferrer"
  >
    Method and limits
  </a>
</p>

<style>
  .score {
    display: flex;
    gap: 10px;
    align-items: center;
  }
  .track {
    position: relative;
    height: 6px;
    background: var(--bg-inset);
    width: clamp(70px, 14vw, 200px);
  }
  .track div {
    height: 100%;
    background: var(--accent-teal);
  }
  i {
    position: absolute;
    width: 2px;
    height: 14px;
    background: var(--text-primary);
    top: -4px;
  }
</style>
