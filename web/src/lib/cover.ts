export interface Image {
  url: string;
  size: string;
}

// url if it is on Spotify's image CDNs (https://*.scdn.co, https://*.spotifycdn.com). The CSP
// blocks every other image host anyway; this keeps the request from even being made.
export function spotifyImage(url: string | undefined): string | undefined {
  try {
    const u = new URL(url ?? "");
    const ok =
      u.protocol === "https:" &&
      !u.port &&
      !u.username &&
      /\.(scdn\.co|spotifycdn\.com)$/.test(u.hostname);
    return ok ? url : undefined;
  } catch {
    return undefined;
  }
}

// The cover URL to show, preferring one size.
export function pickCover(covers: Image[] | null | undefined, prefer: string): string | undefined {
  const list = covers ?? [];
  return spotifyImage((list.find((c) => c.size === prefer) ?? list[0])?.url);
}

// Darkens a colour until white text on it keeps ≥ 4.5:1 contrast (ui.md "Dynamic theming").
export function stageTint([r, g, b]: [number, number, number]): [number, number, number] {
  const k = Math.min(1, 96 / Math.max(r, g, b, 1));
  return [Math.round(r * k), Math.round(g * k), Math.round(b * k)];
}
