// The web player link for a Spotify URI. Only known types with a 22-character base62 ID pass,
// so the link can only point at open.spotify.com: no other host, scheme or path tricks.
const URI = /^spotify:(track|album|artist|playlist|episode|show):([0-9A-Za-z]{22})$/;

export function webPlayerUrl(uri: string | undefined): string | undefined {
  const m = uri ? URI.exec(uri) : null;
  return m ? `https://open.spotify.com/${m[1]}/${m[2]}` : undefined;
}
