import { ApiError, getState, getStatus } from "./api";
import type { Snapshot, Status } from "./types";

// Shared live state: one EventSource feeds it, every view reads it.
export const live = $state({
  snap: null as Snapshot | null,
  signedIn: null as boolean | null, // null until the first answer
  stream: "connecting" as "live" | "connecting",
  status: null as Status | null,
  now: Date.now(), // one animation-frame clock for every view
});

export const maxVolume = () => live.status?.max_volume ?? 100;

export async function loadStatus(): Promise<void> {
  try {
    live.status = await getStatus();
  } catch {
    // keep the last one; the slider stops at 100 and the hub's 422 explains
  }
}

// Events the hub relays from Soloist. The UI doesn't patch the snapshot from them: it
// re-reads GET /state, at most twice a second (the read limit is 120/min).
// shortcut: a refetch per burst of events; apply events locally if the 500 ms lag shows.
const EVENTS = [
  "auth_state",
  "playback_state",
  "track_changed",
  "playback_changed",
  "volume_changed",
  "device_changed",
  "context_changed",
  "options_changed",
  "position_sync",
  "queue_changed",
  "connected",
  "disconnected",
];

let es: EventSource | undefined;
let pending: ReturnType<typeof setTimeout> | undefined;
let retry: ReturnType<typeof setTimeout> | undefined;

export async function refresh(): Promise<void> {
  try {
    live.snap = await getState();
    live.signedIn = true;
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      stop();
      live.signedIn = false;
      live.snap = null;
    }
  }
}

function soon() {
  pending ??= setTimeout(() => {
    pending = undefined;
    void refresh();
  }, 500);
}

export function start(): void {
  stop();
  void loadStatus();
  es = new EventSource("/api/v1/events");
  es.addEventListener("snapshot", (e) => {
    live.snap = JSON.parse((e as MessageEvent<string>).data) as Snapshot;
    live.signedIn = true;
    live.stream = "live";
  });
  for (const name of EVENTS) es.addEventListener(name, soon);
  es.onerror = () => {
    live.stream = "connecting";
    // The browser retries network drops itself; an HTTP error (401, 429) closes the stream.
    if (es?.readyState === EventSource.CLOSED) {
      void refresh().then(() => {
        if (live.signedIn) retry = setTimeout(start, 5_000);
      });
    }
  };
}

export function stop(): void {
  es?.close();
  es = undefined;
  clearTimeout(pending);
  clearTimeout(retry);
  pending = retry = undefined;
}
