<script lang="ts">
  import { can } from "../lib/controls";
  import { live } from "../lib/live.svelte";
  import * as p from "../lib/player.svelte";
  import { clock } from "../lib/position";

  let { inline = false }: { inline?: boolean } = $props();
  const shown = $derived(p.player.seekDraft ?? p.position());
</script>

<div class="seek" class:inline>
  {#if inline}<span>{clock(shown)}</span>{/if}
  <input
    type="range"
    min="0"
    max={p.duration() || 1}
    step="1000"
    value={shown}
    disabled={!p.hasTrack() || !can(live.snap, "seek") || p.player.busy}
    aria-label="Track position"
    aria-valuetext={clock(shown)}
    oninput={(e) => (p.player.seekDraft = +e.currentTarget.value)}
    onchange={async (e) => {
      await p.seekTo(+e.currentTarget.value);
      p.player.seekDraft = null;
    }}
  />
  {#if inline}
    <span>{clock(p.duration())}</span>
  {:else}
    <p><span>{clock(shown)}</span><span>{clock(p.duration())}</span></p>
  {/if}
</div>

<style>
  .seek {
    display: grid;
    gap: 2px;
  }
  .inline {
    grid-template-columns: auto 1fr auto;
    align-items: center;
    gap: 8px;
  }
  p {
    display: flex;
    justify-content: space-between;
    margin: 0;
  }
  span {
    color: var(--fg-2);
    font-size: 12px;
    font-variant-numeric: tabular-nums;
  }
</style>
