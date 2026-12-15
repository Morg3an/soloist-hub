<script lang="ts">
  import { pickCover } from "./lib/cover";
  import { live } from "./lib/live.svelte";
  import * as p from "./lib/player.svelte";
  import Controls from "./ui/Controls.svelte";
  import OpenInSpotify from "./ui/OpenInSpotify.svelte";
  import Seek from "./ui/Seek.svelte";
  import Volume from "./ui/Volume.svelte";

  const item = $derived(live.snap?.item);
  const d = $derived(item?.decorations);
  const cover = $derived(pickCover(d?.visual_identity.cover, "large"));
  const artists = $derived(d?.creators?.map((c) => c.entity.decorations.identity.name).join(", "));
  const album = $derived(d?.parent?.entity.decorations.identity.name);
  const light = $derived(!live.snap?.connected ? "off" : p.playing() ? "on" : "dim");
</script>

<section class="stage {light}">
  <div class="cover">
    {#if p.hasTrack() && cover}<img src={cover} alt={album ? `Cover of ${album}` : ""} />{/if}
  </div>

  {#if p.hasTrack() && d}
    <h1>
      {d.identity.name}
      {#if d.playback.content_ratings?.includes("explicit")}
        <span class="badge" title="Explicit">E</span>
      {/if}
    </h1>
    <p class="meta">{artists}{album ? ` · ${album}` : ""}</p>
    <p class="sr-only" aria-live="polite">Now playing {d.identity.name} by {artists}</p>
    <OpenInSpotify uri={item?.uri} label />
  {:else if p.ready()}
    <p class="meta">The stage is empty. Start something from any Spotify app.</p>
  {/if}

  <div class="seek"><Seek /></div>
  <Controls big />
  <div class="volume"><Volume /></div>
</section>

<style>
  .stage {
    position: relative;
    display: grid;
    gap: 8px;
    width: min(100%, 520px);
    margin: 0 auto;
    padding: 8px 0 24px;
  }
  /* The Soloist touch: a stage light on the performer, dimmed when paused, off when down. */
  .stage::before {
    content: "";
    position: absolute;
    inset: -40px 0 auto;
    height: 70%;
    background: radial-gradient(ellipse at top, rgb(245 196 81 / 12%), transparent 70%);
    pointer-events: none;
    transition: opacity var(--ease);
  }
  .dim::before {
    opacity: 0.3;
  }
  .off::before {
    opacity: 0;
  }
  .cover {
    aspect-ratio: 1;
    width: min(100%, 400px);
    margin: 0 auto 16px;
    border-radius: var(--radius-card);
    background: var(--bg-2);
    overflow: hidden;
    box-shadow: 0 16px 48px rgb(0 0 0 / 50%);
  }
  img {
    display: block;
    width: 100%;
    height: 100%;
  }
  .off img {
    filter: grayscale(1);
  }
  h1 {
    margin: 0;
    font-size: clamp(24px, 5vw, 32px);
    line-height: 1.15;
  }
  .badge {
    display: inline-block;
    margin-left: 8px;
    padding: 0 5px;
    border-radius: 2px;
    background: var(--fg-1);
    color: var(--bg-0);
    font-size: 11px;
    font-weight: 700;
    vertical-align: middle;
  }
  .meta {
    margin: 0;
    color: var(--fg-1);
    font-size: 14px;
  }
  .seek {
    margin-top: 12px;
  }
  .volume {
    width: min(100%, 320px);
    margin: 8px auto 0;
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
</style>
