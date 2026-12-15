import { svelte } from "@sveltejs/vite-plugin-svelte";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [svelte()],
  // Everything as files under /assets: the CSP allows no inline scripts, styles or data: URLs.
  build: { assetsInlineLimit: 0, modulePreload: { polyfill: false } },
});
