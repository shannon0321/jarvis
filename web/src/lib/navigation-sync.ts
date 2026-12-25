// The hub keeps the arrangement of the extensions' cards for every device of the owner (`overview` of GET
// /api/v1/navigation, its default manager's). The web only reads it, at each hello and on each push, into this browser's
// copy (lib/overview-cards.ts), so the cards draw before the hub answers, and where it has no such route.
import { api } from "./api";
import { feedCacheScope } from "./feed-cache";
import { adoptOverview } from "./overview-cards";
import { isResumed } from "./reconnect";
import { onHubEvent } from "./store";

let latest = 0; // bumped by each hello that did not resume and each push: a read begun before one is older
// the sign-in of the last hello (lib/feed-cache.ts): a push before the next one's is the old socket's
let helloScope: string | null | undefined;

onHubEvent("hello", (msg) => {
  const scope = feedCacheScope();
  helloScope = scope;
  if (isResumed(msg)) return;
  const read = ++latest;
  api<{ overview?: unknown }>("/navigation").then(
    (r) => {
      if (read === latest && scope === feedCacheScope() && Array.isArray(r.overview)) adoptOverview(r.overview);
    },
    () => {}, // the copy here stays
  );
});
onHubEvent("navigation", (msg) => {
  if (!Array.isArray(msg.overview) || helloScope !== feedCacheScope()) return;
  latest++;
  adoptOverview(msg.overview);
});
