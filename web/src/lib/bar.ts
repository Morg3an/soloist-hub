// The command bar's reading of what was typed. Mirrors internal/intent's grammar.
const FIXED =
  /^(pause|resume|next|previous|play|volume (\d{1,3}|up|down)|shuffle (on|off)|repeat (off|all|one))$/i;
const NAMED = /^(?:play(?: (?:album|playlist|song))?|queue) (\S.*)$/i;

const tidy = (text: string) => text.trim().replace(/\s+/g, " ");

// What Enter sends to /intent: a command as typed; anything else plays the best match.
export function intentText(text: string): string {
  const t = tidy(text);
  return FIXED.test(t) || NAMED.test(t) ? t : `play ${t}`;
}

// What to search for while typing: the name in play/queue, nothing for other commands.
export function searchText(text: string): string {
  const t = tidy(text);
  return FIXED.test(t) ? "" : (NAMED.exec(t)?.[1] ?? t);
}
