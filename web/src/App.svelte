<script lang="ts">
  import { onMount } from "svelte";
  import { live, refresh, start, stop } from "./lib/live.svelte";
  import Pair from "./Pair.svelte";
  import Shell from "./Shell.svelte";

  onMount(() => {
    void refresh().then(() => live.signedIn && start());
    return stop;
  });
</script>

{#if live.signedIn === false}
  <Pair />
{:else if live.signedIn}
  <Shell />
{/if}
