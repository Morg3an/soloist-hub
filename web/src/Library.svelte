<script lang="ts">
  import { Play } from "@lucide/svelte";
  import { untrack } from "svelte";
  import { ApiError, explain, get } from "./lib/api";
  import { spotifyImage } from "./lib/cover";
  import { live } from "./lib/live.svelte";
  import { send } from "./lib/player.svelte";
  import type { LibraryPage, SearchItem } from "./lib/types";
  import TrackRow from "./ui/TrackRow.svelte";

  // The connected Spotify account's playlists and saved albums (docs/ui.md §4.9), 50 at a time.
  type Kind = "playlists" | "albums";
  const KINDS: [Kind, string][] = [
    ["playlists", "Playlists"],
    ["albums", "Albums"],
  ];
  const empty = () => ({ items: [] as SearchItem[], next: 0, loading: false, error: "" });
  const lists = $state({ playlists: empty(), albums: empty() });
  let filter = $state("");

  const canUse = $derived(!!live.status?.you.scopes.some((s) => s === "search" || s === "admin"));
  const spotify = $derived(!!live.status?.spotify.connected);

  async function load(kind: Kind, offset = 0) {
    const l = lists[kind];
    l.loading = true;
    l.error = "";
    try {
      const p = await get<LibraryPage>(`/library/${kind}?offset=${offset}`);
      l.items = offset ? [...l.items, ...p.items] : p.items;
      l.next = p.next ?? 0;
    } catch (e) {
      // The hub's words for Spotify not being ready ("connect again", "slow down").
      l.error =
        e instanceof ApiError && e.status === 503
          ? e.message.charAt(0).toUpperCase() + e.message.slice(1)
          : explain(e);
    } finally {
      l.loading = false;
    }
  }

  $effect(() => {
    if (canUse && spotify) untrack(() => KINDS.forEach(([k]) => void load(k)));
  });

  const words = (it: SearchItem) => [it.name, it.owner ?? "", ...(it.artists ?? [])];
  const shown = (items: SearchItem[]) => {
    const f = filter.trim().toLowerCase();
    return f ? items.filter((it) => words(it).some((w) => w.toLowerCase().includes(f))) : items;
  };
</script>

<h1 class="view-title">Library</h1>

{#if !canUse}
  <p class="muted">
    Library shows the hub's Spotify account. This browser's key can't use it: pair it again with
    <b>search</b> ticked.
  </p>
{:else if !spotify}
  <p class="muted">
    No Spotify account is connected. An admin connects one in Settings, on the hub's computer.
  </p>
{:else}
  <input type="search" bind:value={filter} placeholder="Filter" aria-label="Filter your library" />
  {#each KINDS as [kind, label] (kind)}
    {@const l = lists[kind]}
    <h2>{label}</h2>
    {#if l.error}<p class="error" role="alert">{l.error}</p>{/if}
    <ul class="rows">
      {#each shown(l.items) as it (it.uri)}
        <TrackRow
          cover={spotifyImage(it.image)}
          title={it.name}
          subtitle={kind === "playlists" ? (it.owner ?? "") : (it.artists ?? []).join(", ")}
          uri={it.uri}
        >
          {#snippet actions()}
            <button
              class="icon-button"
              onclick={() => send(["play", { uri: it.uri }])}
              aria-label={`Play ${it.name}`}
            >
              <Play size={18} />
            </button>
          {/snippet}
        </TrackRow>
      {/each}
    </ul>
    {#if l.loading}
      <p class="muted">Loading…</p>
    {:else if !l.error && !l.items.length}
      <p class="muted">None yet.</p>
    {:else if l.next}
      <button class="more" onclick={() => load(kind, l.next)}>Show more</button>
    {/if}
  {/each}
{/if}

<style>
  input {
    width: min(100%, 360px);
    height: 44px;
    padding: 0 12px;
    border: 1px solid var(--bg-3);
    border-radius: var(--radius-input);
    background: var(--bg-2);
  }
  h2 {
    margin: 24px 0 8px;
    font-size: 18px;
  }
  .error {
    color: var(--danger);
  }
  .more {
    min-height: 44px;
    margin-top: 8px;
    padding: 0 16px;
    border: 1px solid var(--bg-3);
    border-radius: 999px;
    background: transparent;
    cursor: pointer;
  }
</style>
