<script lang="ts">
  import { Card, SegmentedControl } from "@kenn-io/kit-ui";
  import { PALETTES } from "@kenn-io/kit-ui/utils/palette";
  import {
    type Bucket,
    type Hour,
    type Metric,
    axis,
    buckets,
    clientNames,
  } from "./usage";

  // Plot size, bucket rules and styling follow AgentsView's Activity timeline.
  const TOP = 8;
  const PLOT = 160;
  const LEFT = 44;
  const RIGHT = 16;
  const BOTTOM = TOP + PLOT;

  let { hours, days, now }: { hours: Hour[]; days: number; now: Date } =
    $props();

  let metric = $state<Metric>("texts");
  let width = $state(600);
  let hovered = $state<number>();
  let cursor = $state(0);
  let bars = $state<SVGSVGElement>();
  let tipWidth = $state(0);

  // Kit's color-blind safe set, with gray for what is not an app.
  const [blue, orange, red, plum, gray, violet] = PALETTES.petroff6;
  const colors: Record<string, string> = {
    agentsview: blue,
    msgvault: orange,
    docbank: plum,
    kata: red,
    forge: violet,
    benchmark: gray,
    other: "var(--text-muted)",
    gpu: blue,
  };
  const names: Record<string, string> = {
    ...clientNames,
    gpu: "Text batch GPU time",
  };

  let shown = $derived(buckets(hours, days, metric, now));
  let first = $derived(+shown[0].start);
  let span = $derived(+shown.at(-1)!.end - first);
  let plot = $derived(Math.max(width - LEFT - RIGHT, 100));
  const x = (at: number) => LEFT + ((at - first) / span) * plot;
  const total = (b: Bucket) =>
    Object.values(b.values).reduce((a, v) => a + v, 0);
  let series = $derived(
    Object.keys(colors).filter((key) => shown.some((b) => b.values[key])),
  );
  let scale = $derived(axis(Math.max(0, ...shown.map(total))));
  let ticks = $derived(
    Array.from(
      { length: Math.round(scale.max / scale.step) + 1 },
      (_, i) => i * scale.step,
    ),
  );
  let drawn = $derived(
    shown.map((b) => {
      const left = x(+b.start);
      const cell = Math.max(x(+b.end) - left, 1);
      const gap = Math.min(cell * 0.2, 2);
      let y = BOTTOM;
      return {
        left,
        cell,
        x: left + gap / 2,
        width: Math.max(cell - gap, 1),
        parts: series.flatMap((key) => {
          const height = ((b.values[key] ?? 0) / scale.max) * PLOT;
          y -= height;
          return height ? [{ key, y, height }] : [];
        }),
      };
    }),
  );
  let past = $derived(shown.filter((b) => b.start <= now).length);

  const clock = (at: Date | number) =>
    new Date(at).toLocaleTimeString("en-US", {
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    });
  const date = (at: Date) =>
    at.toLocaleDateString("en-US", { month: "short", day: "numeric" });
  const compact = new Intl.NumberFormat("en-US", { notation: "compact" });
  const amount = (n: number) =>
    metric === "gpu" ? `${n.toFixed(1)} s` : n.toLocaleString("en-US");
  let labels = $derived(
    days === 1
      ? [0, 0.25, 0.5, 0.75, 1].map((f) => ({
          at: first + f * span,
          text: clock(first + f * span),
        }))
      : shown
          .filter((b) =>
            days > 14 ? b.start.getDay() === 1 : b.start.getHours() === 0,
          )
          .map((b) => ({ at: +b.start, text: date(b.start) })),
  );
  const range = (b: Bucket) =>
    days > 14
      ? b.start.toLocaleDateString("en-US", {
          weekday: "short",
          month: "short",
          day: "numeric",
        })
      : `${b.start.toLocaleDateString("en-US", { weekday: "short" })} ${clock(b.start)}–${clock(b.end)}`;
  function barLabel(b: Bucket) {
    const value = amount(total(b));
    if (metric === "gpu") return `${range(b)}, ${names.gpu} ${value}`;
    return [
      range(b),
      `${value} ${metric}`,
      ...series.map((key) => `${names[key]} ${amount(b.values[key] ?? 0)}`),
    ].join(", ");
  }
  let tip = $derived(hovered === undefined ? undefined : drawn[hovered]);
  let tipLeft = $derived(
    tip
      ? Math.min(
          Math.max(tip.left + tip.cell / 2 - tipWidth / 2, 0),
          width - tipWidth,
        )
      : 0,
  );

  function move(event: KeyboardEvent) {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!step) return;
    event.preventDefault();
    cursor = Math.min(Math.max(cursor + step, 0), past - 1);
    bars?.querySelectorAll<SVGElement>(".hit")[cursor]?.focus();
  }
  $effect(() => {
    if (cursor >= past) cursor = past - 1;
  });
  // A new period reuses these slots for other hours.
  $effect.pre(() => {
    days;
    metric;
    hovered = undefined;
  });
</script>

<Card>
  <div class="timeline">
    <SegmentedControl
      ariaLabel="Measure"
      value={metric}
      options={[
        { value: "texts", label: "Texts" },
        { value: "tokens", label: "Tokens" },
        { value: "gpu", label: names.gpu },
      ]}
      onchange={(value) => (metric = value as Metric)}
    />
    <div class="meta">
      <div class="legend">
        {#each series as key}
          <span><i style:background={colors[key]}></i>{names[key]}</span>
        {/each}
      </div>
      <span class="mono">
        {amount(shown.reduce((sum, b) => sum + total(b), 0))} total
      </span>
    </div>
    <div class="plot" bind:clientWidth={width}>
      <svg
        {width}
        height={BOTTOM + 18}
        bind:this={bars}
        role="group"
        aria-label={metric === "gpu"
          ? "GPU time for text batches only"
          : "Use over time"}
      >
        {#if past < shown.length}
          <rect
            class="future"
            x={x(+now)}
            y={TOP}
            width={x(first + span) - x(+now)}
            height={PLOT}
          />
        {/if}
        {#each ticks as tick}
          {@const y = BOTTOM - (tick / scale.max) * PLOT}
          <line x1={LEFT} x2={LEFT + plot} y1={y} y2={y} />
          <text x={LEFT - 4} y={y + 3} text-anchor="end">
            {compact.format(tick)}
          </text>
        {/each}
        {#each drawn as bar}
          {#each bar.parts as part}
            <rect
              class="part"
              x={bar.x}
              y={part.y}
              width={bar.width}
              height={part.height}
              fill={colors[part.key]}
            />
          {/each}
        {/each}
        {#each labels as { at, text }}
          <text
            x={x(at)}
            y={BOTTOM + 14}
            text-anchor={at === first
              ? "start"
              : at === first + span
                ? "end"
                : "middle"}
          >
            {text}
          </text>
        {/each}
        {#each drawn.slice(0, past) as bar, i}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
          <rect
            class="hit"
            x={bar.left}
            y={TOP}
            width={bar.cell}
            height={PLOT}
            role="img"
            tabindex={i === cursor ? 0 : -1}
            aria-label={barLabel(shown[i])}
            onmouseenter={() => (hovered = i)}
            onmouseleave={() => (hovered = undefined)}
            onfocus={() => (hovered = cursor = i)}
            onblur={() => (hovered = undefined)}
            onkeydown={move}
          />
        {/each}
      </svg>
      {#if tip && hovered !== undefined}
        <div
          class="tip"
          bind:clientWidth={tipWidth}
          style:left={`${tipLeft}px`}
        >
          <strong>{range(shown[hovered])}</strong>
          <dl>
            {#each series as key}
              <dt>{names[key]}</dt>
              <dd class="mono">{amount(shown[hovered].values[key] ?? 0)}</dd>
            {/each}
          </dl>
        </div>
      {/if}
    </div>
  </div>
</Card>

<style>
  .timeline,
  .plot {
    position: relative;
    min-width: 0;
  }
  .meta,
  .legend,
  .legend span {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2) var(--space-5);
  }
  .meta {
    justify-content: space-between;
    margin-block: 8px 4px;
    color: var(--text-muted);
    font-size: 11px;
  }
  .legend span {
    gap: 4px;
  }
  i {
    width: 8px;
    height: 8px;
    border-radius: 2px;
  }
  .mono,
  text {
    font-family: var(--font-mono);
    font-size: 11px;
  }
  svg {
    display: block;
  }
  text {
    fill: var(--text-secondary);
  }
  line {
    stroke: var(--border-muted);
    stroke-dasharray: 2 2;
  }
  .part {
    opacity: 0.75;
  }
  .future {
    fill: var(--bg-inset);
    opacity: 0.5;
  }
  .hit {
    fill: transparent;
  }
  .hit:hover {
    fill: var(--accent-blue);
    opacity: 0.08;
  }
  .hit:focus-visible {
    outline: 1px solid var(--accent-blue);
    outline-offset: -1px;
  }
  .tip {
    position: absolute;
    bottom: calc(100% - 4px);
    z-index: var(--z-tooltip);
    padding: 8px 10px;
    color: var(--bg-primary);
    background: var(--text-primary);
    border-radius: var(--radius-sm);
    font-size: 11px;
    white-space: nowrap;
    pointer-events: none;
  }
  .tip dl {
    display: grid;
    grid-template-columns: 1fr auto;
    gap: 4px 16px;
    margin: 6px 0 0;
  }
  .tip dt {
    color: inherit;
    opacity: 0.7;
  }
  .tip dd {
    margin: 0;
    font-weight: 600;
    text-align: right;
  }
</style>
