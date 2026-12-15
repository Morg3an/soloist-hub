<script lang="ts">
  import { ListPlus, Play, X } from "@lucide/svelte";
  import { ApiError, command, explain, get, post } from "../lib/api";
  import { intentText, searchText } from "../lib/bar";
  import { spotifyImage } from "../lib/cover";
  import { live } from "../lib/live.svelte";
  import type { IntentReply, SearchItem, SearchResults } from "../lib/types";
  import TrackRow from "./TrackRow.svelte";

  // Search and text commands (docs/ui.md "Command bar"). Opens with / or Ctrl+K, or open().
  let dialog: HTMLDialogElement;
  let text = $state("");
  let results = $state<SearchResults | null>(null);
  let reply = $state("");
  let alts = $state<SearchItem[]>([]);
  let error = $state("");
  let busy = $state(false);
  let seq = 0; // answers to an older search are dropped

  const you = $derived(live.status?.you);
  const canSearch = $derived(!!you?.scopes.some((s) => s === "search" || s === "admin"));
  const spotify = $derived(!!live.status?.spotify.connected);
  const query = $derived(searchText(text));
  const GROUPS = [
    ["tracks", "Songs"],
    ["albums", "Albums"],
    ["playlists", "Playlists"],
    ["episodes", "Podcast episodes"],
  ] as const;

  export function open() {
    if (!dialog.open) dialog.showModal();
  }

  function onKey(e: KeyboardEvent) {
    const typing = (e.target as HTMLElement).closest("input, textarea, select, [contenteditable]");
    const slash = e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey && !typing;
    if (slash || (e.key.toLowerCase() === "k" && (e.ctrlKey || e.metaKey))) {
      e.preventDefault();
      open();
    }
  }

  function reset() {
    text = reply = error = "";
    results = null;
    alts = [];
  }

  // The hub's own words where they help (not understood, nothing found, Spotify off,
  // volume rails); the usual short text otherwise.
  const say = (e: unknown) =>
    e instanceof ApiError && [400, 404, 422, 503].includes(e.status)
      ? e.message.charAt(0).toUpperCase() + e.message.slice(1)
      : explain(e);

  const by = (it: SearchItem) => it.artists?.join(", ") || it.owner || "";
  const describe = (it: SearchItem) => (by(it) ? `${it.name} – ${by(it)}` : it.name);
  const subtitle = (it: SearchItem, kind: string) =>
    kind === "episodes"
      ? "Podcast episode"
      : kind === "playlists"
        ? `Playlist · ${by(it)}`
        : by(it);

  // Live results after a short pause in typing.
  $effect(() => {
    const q = query;
    if (q.length < 2 || !canSearch || !spotify) {
      results = null;
      return;
    }
    const t = setTimeout(async () => {
      const mine = ++seq;
      try {
        const r = await get<SearchResults>(`/search?q=${encodeURIComponent(q)}`);
        if (mine === seq) [results, error] = [r, ""];
      } catch (e) {
        if (mine === seq) error = say(e);
      }
    }, 400);
    return () => clearTimeout(t);
  });

  async function run(e: SubmitEvent) {
    e.preventDefault();
    if (!text.trim() || busy) return;
    busy = true;
    error = "";
    try {
      const r = await post<IntentReply>("/intent", { text: intentText(text) });
      [reply, alts] = [r.reply, r.alternatives ?? []];
    } catch (err) {
      [reply, alts, error] = ["", [], say(err)];
    } finally {
      busy = false;
    }
  }

  async function act(name: "play" | "add_to_queue", it: SearchItem) {
    error = "";
    try {
      await command(name, { uri: it.uri });
      reply = (name === "play" ? "Playing " : "Queued ") + describe(it);
    } catch (err) {
      error = say(err);
    }
  }
</script>

<svelte:window onkeydown={onKey} />

{#snippet row(it: SearchItem, kind: string)}
  <TrackRow
    cover={spotifyImage(it.image)}
    title={it.name}
    subtitle={subtitle(it, kind)}
    uri={it.uri}
    explicit={it.explicit}
  >
    {#snippet actions()}
      <button class="act" onclick={() => act("play", it)} aria-label={`Play ${it.name}`}>
        <Play size={18} />
      </button>
      {#if kind === "tracks"}
        <button
          class="act"
          onclick={() => act("add_to_queue", it)}
          aria-label={`Add ${it.name} to the queue`}
        >
          <ListPlus size={18} />
        </button>
      {/if}
    {/snippet}
  </TrackRow>
{/snippet}

<dialog bind:this={dialog} aria-label="Search and commands" onclose={reset}>
  <form class="head" onsubmit={run}>
    <input
      type="search"
      bind:value={text}
      aria-label="Search, or type a command"
      placeholder="Search, or type a command"
      autocomplete="off"
      enterkeyhint="go"
    />
    <button type="button" class="act" onclick={() => dialog.close()} aria-label="Close">
      <X size={20} />
    </button>
  </form>

  <div class="body">
    <p class="status" aria-live="polite">
      {#if busy}Working…{:else if reply}{reply}{/if}
    </p>
    {#if error}<p class="error" role="alert">{error}</p>{/if}

    {#if alts.length}
      <h2>Not this one?</h2>
      <ul class="rows">
        {#each alts as it (it.uri)}{@render row(
            it,
            it.uri.startsWith("spotify:track:") ? "tracks" : "",
          )}{/each}
      </ul>
    {/if}

    {#if query.length >= 2 && !canSearch}
      <p class="muted">
        This browser's key can't search Spotify. Pair it again with <b>search</b> ticked.
      </p>
    {:else if query.length >= 2 && !spotify}
      <p class="muted">Search needs a Spotify account: an admin connects one in Settings.</p>
    {:else if results}
      {#each GROUPS as [kind, label] (kind)}
        {#if results[kind].length}
          <h2>{label}</h2>
          <ul class="rows">
            {#each results[kind] as it (it.uri)}{@render row(it, kind)}{/each}
          </ul>
        {/if}
      {/each}
    {/if}

    <p class="hint muted">
      Enter runs a command, or plays the best match. Commands: play [album|playlist|song] …, queue
      …, pause, resume, next, previous, volume 0–100|up|down, shuffle on|off, repeat off|all|one.
    </p>
  </div>
</dialog>

<style>
  dialog {
    width: min(640px, calc(100vw - 16px));
    max-width: none;
    max-height: calc(100dvh - 32px);
    margin: 16px auto auto;
    padding: 0;
    border: 1px solid rgb(255 255 255 / 8%);
    border-radius: 12px;
    background: var(--bg-1);
    color: var(--fg-0);
  }
  dialog[open] {
    display: flex;
    flex-direction: column;
  }
  dialog::backdrop {
    background: rgb(0 0 0 / 60%);
  }
  .head {
    display: flex;
    gap: 8px;
    padding: 12px;
    border-bottom: 1px solid rgb(255 255 255 / 6%);
  }
  input {
    flex: 1;
    min-width: 0;
    height: 44px;
    padding: 0 12px;
    border: 1px solid var(--bg-3);
    border-radius: var(--radius-input);
    background: var(--bg-2);
  }
  .body {
    overflow-y: auto;
    padding: 4px 12px 16px;
  }
  h2 {
    margin: 16px 0 4px;
    color: var(--fg-1);
    font-size: 13px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }
  .status {
    margin: 8px 0 0;
    font-weight: 600;
  }
  .error {
    margin: 8px 0 0;
    color: var(--danger);
  }
  .hint {
    margin: 16px 0 0;
    font-size: 13px;
  }
  .act {
    display: grid;
    flex: none;
    place-items: center;
    width: 44px;
    height: 44px;
    border: 0;
    border-radius: 50%;
    background: transparent;
    color: var(--fg-1);
    cursor: pointer;
  }
  .act:hover {
    background: rgb(255 255 255 / 8%);
    color: var(--fg-0);
  }
</style>
