<script lang="ts">
  import OpenInSpotify from "./OpenInSpotify.svelte";

  let {
    cover,
    title,
    subtitle,
    uri,
    tag = "",
    meta = "",
    current = false,
  }: {
    cover: string | undefined;
    title: string;
    subtitle: string;
    uri: string;
    tag?: string;
    meta?: string;
    current?: boolean;
  } = $props();
</script>

<li class:current>
  <div class="art">
    {#if cover}<img src={cover} alt="" loading="lazy" />{/if}
  </div>
  <div class="text">
    <b>{title}</b>
    <span>{subtitle}</span>
  </div>
  {#if tag}<em>{tag}</em>{/if}
  {#if meta}<small>{meta}</small>{/if}
  <OpenInSpotify {uri} />
</li>

<style>
  li {
    display: flex;
    align-items: center;
    gap: 12px;
    min-height: 56px;
    padding: 4px 8px;
    border-radius: var(--radius-input);
  }
  li:hover {
    background: rgb(255 255 255 / 5%);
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
    flex: 1;
    min-width: 0;
  }
  b,
  span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  b {
    font-size: 15px;
    font-weight: 600;
  }
  .current b {
    color: var(--accent);
  }
  span,
  small {
    color: var(--fg-1);
    font-size: 13px;
  }
  small {
    flex: none;
    font-variant-numeric: tabular-nums;
  }
  em {
    flex: none;
    padding: 2px 8px;
    border-radius: 999px;
    background: var(--bg-3);
    color: var(--fg-1);
    font-size: 11px;
    font-style: normal;
  }
</style>
