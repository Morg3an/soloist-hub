// The subset of GET /api/v1/state (internal/state.Snapshot) the dashboard reads.
export interface Entity {
  uri: string;
  decorations: {
    identity: { name: string };
    visual_identity: { cover: { url: string; size: string }[] | null };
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
  status: "" | "idle" | "playing" | "paused" | "buffering";
  item: Entity;
  position: Position;
  volume: number;
  options: { shuffle: boolean; repeat: Repeat };
  available_actions: Record<string, { step_ms?: number }> | null;
}

export type Repeat = "off" | "context" | "track";
