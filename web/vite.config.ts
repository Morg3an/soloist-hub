import { svelte } from "@sveltejs/vite-plugin-svelte";
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { defineConfig } from "vite";

// `make dev`: /api goes to a running hub (the systemd service unless HUB_URL says otherwise),
// verified against the hub's own CA. The hub accepts only its own Origin, so requests from
// this dev page (and only those) get the hub's Origin; the session cookie, CSRF token and
// Sec-Fetch-Site checks still apply as usual.
const DEV = "http://localhost:5173";
const hub = new URL(process.env.HUB_URL ?? "https://127.0.0.1:8443");
const ca = process.env.HUB_CA ?? `${homedir()}/.local/share/soloist-hub/tls/ca.pem`;

const target = { protocol: hub.protocol, host: hub.hostname, port: Number(hub.port || 443) };

export default defineConfig({
  plugins: [svelte()],
  // Everything as files under /assets: the CSP allows no inline scripts, styles or data: URLs.
  build: { assetsInlineLimit: 0, modulePreload: { polyfill: false } },
  server: {
    host: "localhost",
    port: 5173,
    strictPort: true, // the Origin swap below is for this exact origin
    // vitest runs a server of its own; it needs no proxy.
    proxy: process.env.VITEST
      ? undefined
      : {
          "/api": {
            target,
            changeOrigin: true,
            // Runs only when the dev server starts its proxy, so svelte-check and the build,
            // which load this file too, never need the CA.
            configure: (proxy) => {
              Object.assign(target, { ca: readFileSync(ca) });
              proxy.on("proxyReq", (req) => {
                if (req.getHeader("origin") === DEV) req.setHeader("origin", hub.origin);
              });
            },
          },
        },
  },
});
