// Hash routes (#/queue …): no server routes needed, and reloads keep the view.
export const VIEWS = [
  "stage",
  "queue",
  "library",
  "stats",
  "history",
  "device",
  "access",
  "settings",
] as const;
export type View = (typeof VIEWS)[number];

const parse = (): View => {
  const v = location.hash.replace(/^#\//, "") as View;
  return VIEWS.includes(v) ? v : "stage";
};

export const route = $state({ view: parse() });

addEventListener("hashchange", () => (route.view = parse()));
