<script lang="ts">
  import { pickCover } from "../lib/cover";
  import { live } from "../lib/live.svelte";
  import Controls from "./Controls.svelte";
  import Seek from "./Seek.svelte";
  import Volume from "./Volume.svelte";

  const d = $derived(live.snap?.item?.decorations);
  const cover = $derived(pickCover(d?.visual_identity.cover, "small"));
  const artists = $derived(d?.creators?.map((c) => c.entity.decorations.identity.name).join(", "));
</script>

<!-- Mini player on every view but the Stage; the cover and title lead back to it. -->
<div class="bar">
  <a class="now" href="#/stage" aria-label="Open the stage">
    <span class="art">
      {#if cover}<img src={cover} alt="" />{/if}
    </span>
    <span class="text">
      <b>{d?.identity.name ?? "Nothing playing"}</b>
      <span>{artists ?? ""}</span>
    </span>
  </a>
  <div class="controls"><Controls /></div>
  <div class="seek"><Seek inline /></div>
  <div class="volume"><Volume /></div>
</div>

<style>
  .bar {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: center;
    gap: 8px 16px;
    padding: 8px 12px;
    border: 1px solid rgb(255 255 255 / 8%);
    border-radius: 16px;
    background: rgb(18 18 20 / 85%);
    backdrop-filter: blur(16px);
    box-shadow: 0 8px 32px rgb(0 0 0 / 40%);
  }
  .now {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
    color: inherit;
    text-decoration: none;
  }
  .art {
    flex: none;
    width: 40px;
    height: 40px;
    border-radius: 4px;
    background: var(--bg-2);
    overflow: hidden;
  }
  img {
    display: block;
    width: 100%;
    height: 100%;
  }
  .text {
    display: grid;
    min-width: 0;
  }
  .text b,
  .text span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .text b {
    font-size: 14px;
  }
  .text span {
    color: var(--fg-1);
    font-size: 12px;
  }
  .seek,
  .volume {
    display: none;
  }
  /* Phones: cover, title and transport only; side toggles hide. */
  .controls :global(.side) {
    display: none;
  }
  @media (min-width: 900px) {
    .bar {
      grid-template-columns: minmax(160px, 1fr) auto minmax(200px, 2fr) 180px;
    }
    .seek,
    .volume {
      display: block;
    }
    .controls :global(.side) {
      display: grid;
    }
  }
</style>
