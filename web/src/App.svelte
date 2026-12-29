<script lang="ts">
  import { onMount } from "svelte";
  import { Chip, ThemeToggle, TopBar } from "@kenn-io/kit-ui";
  import { Boxes } from "@lucide/svelte";
  import Choose from "./Choose.svelte";
  import Usage from "./Usage.svelte";
  import "./style.css";

  let page = $state("choose");
  let chooser = $state<Choose>();
  let online = $state<boolean>();

  onMount(() => {
    const check = async () => {
      online = await fetch("/api/ping").then(
        (r) => r.ok,
        () => false,
      );
    };
    check();
    const timer = setInterval(check, 5000);
    return () => clearInterval(timer);
  });
</script>

<TopBar
  tabs={[
    { id: "choose", label: "Choose a model" },
    { id: "usage", label: "Usage" },
  ]}
  bind:active={page}
  ariaLabel="Kennembed"
>
  {#snippet left()}
    <strong class="brand"><Boxes size={18} />Kennembed</strong>
  {/snippet}
  {#snippet right()}
    {#if online === false}<Chip dot uppercase={false} tone="danger">
        Server stopped
      </Chip>{/if}
    <ThemeToggle size="sm" />
  {/snippet}
</TopBar>
<!-- Keep the chooser mounted so a comparison survives a look at Usage. -->
<main hidden={page !== "choose"}><Choose bind:this={chooser} /></main>
{#if page === "usage"}<main>
    <Usage
      onmove={(app) => {
        page = "choose";
        chooser?.show(app);
      }}
    />
  </main>{/if}
