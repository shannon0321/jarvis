import { afterAll, vi } from "vitest";

if (typeof document === "undefined") {
  // Node suites pay for the real client catalog only if their module graph imports i18n.
  vi.doMock(import("../i18n"), async (original) => {
    const client = await original();
    await client.initI18n(client.SOURCE_LANG);
    return client;
  });
} else {
  await import("../i18n/test-setup");
}

// Finish any lazy imports before Vitest tears down the file's environment.
afterAll(() => vi.dynamicImportSettled());
