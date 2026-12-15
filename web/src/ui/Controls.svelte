<script lang="ts">
  import { Pause, Play, Repeat, Repeat1, Shuffle, SkipBack, SkipForward } from "@lucide/svelte";
  import { can } from "../lib/controls";
  import { live } from "../lib/live.svelte";
  import * as p from "../lib/player.svelte";

  let { big = false }: { big?: boolean } = $props();
  const off = $derived(!p.hasTrack() || p.player.busy);
</script>

<div class="controls" class:big>
  <button
    class="icon toggle side"
    class:on={p.shuffle()}
    disabled={off || !can(live.snap, "shuffle")}
    onclick={p.toggleShuffle}
    aria-label="Shuffle"
    aria-pressed={p.shuffle()}
  >
    <Shuffle size={big ? 20 : 18} />
  </button>
  <button
    class="icon"
    disabled={off || !can(live.snap, "skip_prev")}
    onclick={() => p.send(["skip_prev"])}
    aria-label="Previous"
  >
    <SkipBack size={big ? 24 : 20} />
  </button>
  <button
    class="play"
    disabled={!p.ready() || p.player.busy}
    onclick={p.togglePlay}
    aria-label={p.playing() ? "Pause" : "Play"}
  >
    {#if p.playing()}<Pause size={big ? 28 : 20} />{:else}<Play size={big ? 28 : 20} />{/if}
  </button>
  <button
    class="icon"
    disabled={off || !can(live.snap, "skip_next")}
    onclick={() => p.send(["skip_next"])}
    aria-label="Next"
  >
    <SkipForward size={big ? 24 : 20} />
  </button>
  <button
    class="icon toggle side"
    class:on={p.repeat() !== "off"}
    disabled={off || !can(live.snap, "set_repeat")}
    onclick={p.cycleRepeat}
    aria-label={`Repeat: ${p.repeat()}`}
  >
    {#if p.repeat() === "track"}<Repeat1 size={big ? 20 : 18} />{:else}<Repeat
        size={big ? 20 : 18}
      />{/if}
  </button>
</div>

<style>
  .controls {
    display: flex;
    justify-content: center;
    align-items: center;
    gap: 8px;
  }
  .big {
    gap: 24px;
  }
  button {
    display: grid;
    place-items: center;
    border: 0;
    border-radius: 50%;
    cursor: pointer;
    transition: transform var(--ease);
  }
  button:disabled {
    opacity: 0.4;
    cursor: default;
  }
  .icon {
    width: 44px;
    height: 44px;
    background: transparent;
    color: var(--fg-1);
  }
  .icon:hover:not(:disabled) {
    color: var(--fg-0);
  }
  .toggle.on {
    color: var(--accent);
  }
  .play {
    width: 40px;
    height: 40px;
    background: var(--fg-0);
    color: var(--bg-0);
  }
  .big .play {
    width: 64px;
    height: 64px;
    background: var(--accent);
  }
  .play:hover:not(:disabled) {
    transform: scale(1.05);
  }
</style>
