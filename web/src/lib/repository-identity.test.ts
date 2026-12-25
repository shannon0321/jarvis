import { expect, it } from "vitest";
import fixtures from "../../../spec/fixtures/repository-remotes.json";
import { parseRepository } from "./repository-identity";

// Prefix + URL keeps Git transport users separate from email-like fixture text.
const byCanonical = new Map<string, typeof fixtures.valid>();
for (const remote of fixtures.valid) {
  const key = remote.identity.canonical_url;
  const group = byCanonical.get(key);
  if (group) group.push(remote);
  else byCanonical.set(key, [remote]);
}
for (const [canonical, variants] of byCanonical) {
  it(`converges on one stable identity for ${canonical}`, () => {
    const stable = parseRepository(canonical, variants[0].identity.provider);
    for (const { url, provider, identity, prefix = "" } of variants) {
      expect(parseRepository(prefix + url, provider), url).toEqual(identity);
      expect(stable, url).toEqual(identity);
    }
  });
}
for (const { url, provider, prefix = "" } of fixtures.invalid) {
  it(`refuses ${JSON.stringify(url)}`, () => expect(parseRepository(prefix + url, provider)).toBeUndefined());
}

