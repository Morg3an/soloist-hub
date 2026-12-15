<script lang="ts">
  import { ExternalLink } from "@lucide/svelte";
  import { webPlayerUrl } from "../lib/spotify";

  let { uri, label = false }: { uri: string | undefined; label?: boolean } = $props();
  const url = $derived(webPlayerUrl(uri));
</script>

<!-- New tab, no opener and no referrer: Spotify learns nothing about the hub. -->
{#if url}
  <a
    class:pill={label}
    href={url}
    target="_blank"
    rel="noopener noreferrer"
    aria-label={label ? undefined : "Open in Spotify"}
    title="Open in Spotify"
  >
    <ExternalLink size={16} />{#if label}Open in Spotify{/if}
  </a>
{/if}

<style>
  a {
    display: inline-grid;
    grid-auto-flow: column;
    place-items: center;
    gap: 6px;
    min-width: 32px;
    min-height: 32px;
    border-radius: 999px;
    color: var(--fg-1);
    text-decoration: none;
  }
  a:hover {
    color: var(--fg-0);
  }
  .pill {
    justify-self: start;
    padding: 0 12px;
    border: 1px solid var(--bg-3);
    color: var(--fg-0);
    font-size: 13px;
    font-weight: 600;
  }
  .pill:hover {
    border-color: var(--fg-1);
  }
</style>
