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

export default defineConfig(({ command, mode }) => ({
  plugins: [svelte()],
  // Everything as files under /assets: the CSP allows no inline scripts, styles or data: URLs.
  build: { assetsInlineLimit: 0, modulePreload: { polyfill: false } },
  server:
    command === "serve" && mode !== "test" // vitest loads this file too; only `make dev` proxies
      ? {
          host: "localhost",
          port: 5173,
          strictPort: true, // the Origin swap below is for this exact origin
          proxy: {
            "/api": {
              target: {
                protocol: hub.protocol,
                host: hub.hostname,
                port: Number(hub.port || 443),
                ca: readFileSync(ca),
              },
              changeOrigin: true,
              configure: (proxy) =>
                proxy.on("proxyReq", (req) => {
                  if (req.getHeader("origin") === DEV) req.setHeader("origin", hub.origin);
                }),
            },
          },
        }
      : undefined,
}));
