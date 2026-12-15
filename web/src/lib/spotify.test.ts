import { expect, it } from "vitest";
import { webPlayerUrl } from "./spotify";

it.each([
  ["spotify:track:6rqhFgbbKwnb9MLmUQDhG6", "https://open.spotify.com/track/6rqhFgbbKwnb9MLmUQDhG6"],
  ["spotify:album:6rqhFgbbKwnb9MLmUQDhG6", "https://open.spotify.com/album/6rqhFgbbKwnb9MLmUQDhG6"],
  ["spotify:local:Artist:Album:Song:215", undefined], // local files have no web page
  ["spotify:track:6rqhFgbbKwnb9MLmUQDhG", undefined], // 21 characters
  ["spotify:track:6rqhFgbbKwnb9MLmUQDhG6/../../x", undefined],
  ["spotify:track:6rqhFgbbKwnb9MLmUQDhG6?x=javascript:alert(1)", undefined],
  ["javascript:alert(1)", undefined],
  ["spotify:user:6rqhFgbbKwnb9MLmUQDhG6", undefined],
  ["", undefined],
  [undefined, undefined],
])("%s", (uri, want) => expect(webPlayerUrl(uri)).toBe(want));
