export interface Image {
  url: string;
  size: string;
}

// The cover URL to show, preferring one size. Only Spotify's image CDN is used: the CSP
// blocks every other image host anyway, this keeps the request from even being made.
export function pickCover(covers: Image[] | null | undefined, prefer: string): string | undefined {
  const list = covers ?? [];
  const url = (list.find((c) => c.size === prefer) ?? list[0])?.url;
  return url?.startsWith("https://i.scdn.co/") ? url : undefined;
}

// Darkens a colour until white text on it keeps ≥ 4.5:1 contrast (ui.md "Dynamic theming").
export function stageTint([r, g, b]: [number, number, number]): [number, number, number] {
  const k = Math.min(1, 96 / Math.max(r, g, b, 1));
  return [Math.round(r * k), Math.round(g * k), Math.round(b * k)];
}
