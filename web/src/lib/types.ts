import type { Image } from "./cover";

// The subset of GET /api/v1/state (internal/state.Snapshot) the dashboard reads.
export interface Entity {
  uri: string;
  decorations: {
    identity: { name: string };
    visual_identity: { cover: Image[] | null };
    parent?: { entity: Entity };
    creators?: { entity: Entity }[];
    playback: { duration_ms: number; content_ratings: string[] | null };
  };
}

export interface Position {
  position_ms: number;
  timestamp_ms: number;
  speed: number;
}

export interface Snapshot {
  connected: boolean;
  logged_in: boolean;
  device_name: string;
  is_active: boolean;
  status: "" | "idle" | "playing" | "paused" | "buffering";
  item: Entity;
  position: Position;
  volume: number;
  options: { shuffle: boolean; repeat: Repeat };
  available_actions: Record<string, { step_ms?: number }> | null;
  queue: { previous: QueueEntry[] | null; upcoming: QueueEntry[] | null };
}

export interface QueueEntry {
  uid: string;
  source: "context" | "queue" | "autoplay" | "";
  item: Entity;
}

// GET /api/v1/status
export interface Status {
  upstream_connected: boolean;
  events_dropped: number;
  max_volume: number;
  hub: { version: string; started_at: string };
  upstream?: { connects: number; events: number; unknown: number; invalid: number };
  soloist?: { version: string; built_at: string; expires_at: string };
  cert?: { expires_at: string };
  spotify: { configured: boolean; connected: boolean }; // the Web API account (M5) // the hub's HTTPS certificate; browsers refuse it after this
  you: { name: string; scopes: string[]; admin: boolean }; // admin: effective (loopback, or a client certificate)
  settings: {
    volume_step: number;
    play_threshold_ms: number;
    session_idle_hours: number;
    session_days: number;
    audit_days: number;
    pairing_minutes: number;
  };
}

export type Repeat = "off" | "context" | "track";

// GET /search (webapi.Item): up to 5 of each kind.
export interface SearchItem {
  uri: string;
  name: string;
  artists?: string[];
  album?: string;
  owner?: string;
  explicit?: boolean;
  duration_ms?: number;
  image?: string;
}
export interface SearchResults {
  tracks: SearchItem[];
  albums: SearchItem[];
  playlists: SearchItem[];
  episodes: SearchItem[];
}
// POST /intent
export interface IntentReply {
  reply: string;
  confirmed: boolean;
  item?: SearchItem;
  alternatives?: SearchItem[];
}
// GET /library/playlists|albums: next is the following page's offset, absent on the last.
export interface LibraryPage {
  items: SearchItem[];
  next?: number;
}
