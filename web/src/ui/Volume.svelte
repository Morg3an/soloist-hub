<script lang="ts">
  import { Volume1, VolumeX } from "@lucide/svelte";
  import { maxVolume } from "../lib/live.svelte";
  import * as p from "../lib/player.svelte";
</script>

<label class="volume">
  {#if p.volume() === 0}<VolumeX size={20} />{:else}<Volume1 size={20} />{/if}
  <input
    type="range"
    min="0"
    max="100"
    list="ceiling"
    value={p.volume()}
    disabled={!p.ready()}
    aria-label="Volume"
    oninput={(e) => p.setVolume(+e.currentTarget.value)}
  />
  <datalist id="ceiling"><option value={maxVolume()} label="ceiling"></option></datalist>
  <span>{p.volume()}</span>
</label>

<style>
  .volume {
    display: flex;
    align-items: center;
    gap: 10px;
    color: var(--fg-1);
  }
  span {
    min-width: 3ch;
    font-size: 12px;
    font-variant-numeric: tabular-nums;
    text-align: right;
  }
</style>
