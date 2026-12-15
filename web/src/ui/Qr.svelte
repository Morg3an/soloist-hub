<script lang="ts">
  import { encode } from "uqr";

  let { text, label }: { text: string; label: string } = $props();
  // One path of 1×1 squares; drawn with SVG attributes, so the CSP needs no inline styles.
  const qr = $derived(encode(text, { ecc: "M", border: 2 }));
  const d = $derived(
    qr.data
      .flatMap((row, y) => row.flatMap((on, x) => (on ? [`M${x} ${y}h1v1h-1z`] : [])))
      .join(""),
  );
</script>

<svg
  viewBox={`0 0 ${qr.size} ${qr.size}`}
  role="img"
  aria-label={label}
  shape-rendering="crispEdges"
>
  <rect width={qr.size} height={qr.size} fill="#fff" />
  <path {d} fill="#000" />
</svg>

<style>
  svg {
    display: block;
    width: 200px;
    height: 200px;
    border-radius: 8px;
  }
</style>
