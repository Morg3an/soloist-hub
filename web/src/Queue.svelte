<script lang="ts">
  import { pickCover } from "./lib/cover";
  import { live } from "./lib/live.svelte";
  import type { Entity } from "./lib/types";
  import TrackRow from "./ui/TrackRow.svelte";

  const prev = $derived(live.snap?.queue?.previous ?? []);
  const next = $derived(live.snap?.queue?.upcoming ?? []);
  const item = $derived(live.snap?.item);
  const TAGS: Record<string, string> = { queue: "Queued", autoplay: "Autoplay" };

  const artists = (e: Entity) =>
    e.decorations.creators?.map((c) => c.entity.decorations.identity.name).join(", ") ?? "";
  const art = (e: Entity) => pickCover(e.decorations.visual_identity.cover, "small");
</script>

<h1 class="view-title">Queue</h1>

{#if prev.length}
  <details>
    <summary>Played before ({prev.length})</summary>
    <ul class="rows">
      {#each prev as e, i (i)}
        <TrackRow
          cover={art(e.item)}
          title={e.item.decorations.identity.name}
          subtitle={artists(e.item)}
          uri={e.item.uri}
        />
      {/each}
    </ul>
  </details>
{/if}

<h2>Now</h2>
{#if item?.uri}
  <ul class="rows">
    <TrackRow
      current
      cover={art(item)}
      title={item.decorations.identity.name}
      subtitle={artists(item)}
      uri={item.uri}
    />
  </ul>
{:else}
  <p class="muted">Nothing is playing.</p>
{/if}

<h2>Up next</h2>
{#if next.length}
  <ul class="rows">
    {#each next as e, i (i)}
      <TrackRow
        cover={art(e.item)}
        title={e.item.decorations.identity.name}
        subtitle={artists(e.item)}
        uri={e.item.uri}
        tag={TAGS[e.source] ?? ""}
      />
    {/each}
  </ul>
{:else}
  <p class="muted">Nothing queued. Add songs from any Spotify app.</p>
{/if}
<p class="muted note">
  Reordering and jumping ahead aren't possible yet: Soloist doesn't support them.
</p>

<style>
  h2 {
    margin: 24px 0 8px;
    font-size: 18px;
  }
  details {
    margin-bottom: 8px;
  }
  .note {
    margin-top: 24px;
    color: var(--fg-2);
  }
</style>
