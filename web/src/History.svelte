<script lang="ts">
  import { explain, get } from "./lib/api";
  import { pickCover, type Image } from "./lib/cover";
  import { dateTime } from "./lib/format";
  import { live } from "./lib/live.svelte";
  import { clock } from "./lib/position";
  import TrackRow from "./ui/TrackRow.svelte";

  interface Play {
    started_at: string;
    uri: string;
    name: string;
    artists: string;
    album: string;
    source: string;
    listened_ms: number;
    skipped: boolean;
    cover: Image[] | null;
  }

  let rows = $state<Play[] | null>(null);
  let error = $state("");
  let filter = $state("");
  let skippedOnly = $state(false);

  // Reload when the track changes: the play that just ended has been saved.
  const uri = $derived(live.snap?.item?.uri);
  $effect(() => {
    void uri;
    get<Play[]>("/history?limit=200").then(
      (r) => ((rows = r), (error = "")),
      (e) => (error = explain(e)),
    );
  });

  const shown = $derived(
    (rows ?? []).filter(
      (r) =>
        (!skippedOnly || r.skipped) &&
        `${r.name} ${r.artists} ${r.album}`.toLowerCase().includes(filter.trim().toLowerCase()),
    ),
  );
</script>

<h1 class="view-title">History</h1>

<div class="filters">
  <input
    type="search"
    bind:value={filter}
    placeholder="Filter by title, artist or album"
    aria-label="Filter"
  />
  <label><input type="checkbox" bind:checked={skippedOnly} /> Skipped only</label>
</div>

{#if error}
  <p class="muted" role="alert">{error}</p>
{:else if rows === null}
  <p class="muted">Loading…</p>
{:else if !shown.length}
  <p class="muted">
    {rows.length
      ? "No plays match."
      : "No plays yet. They appear here once a song has played for 30 seconds."}
  </p>
{:else}
  <ul class="rows">
    {#each shown as r, i (i)}
      <TrackRow
        cover={pickCover(r.cover, "small")}
        title={r.name}
        subtitle={r.album ? `${r.artists} · ${r.album}` : r.artists}
        uri={r.uri}
        tag={r.skipped ? "Skipped" : r.source === "autoplay" ? "Autoplay" : ""}
        meta={`${dateTime(new Date(r.started_at))} · ${clock(r.listened_ms)}`}
      />
    {/each}
  </ul>
{/if}

<style>
  .filters {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px 16px;
    margin-bottom: 16px;
  }
  input[type="search"] {
    flex: 1 1 240px;
    min-height: 44px;
    padding: 0 12px;
    border: 1px solid transparent;
    border-radius: var(--radius-input);
    background: var(--bg-3);
  }
  label {
    display: flex;
    align-items: center;
    gap: 6px;
    color: var(--fg-1);
    font-size: 14px;
  }
</style>
