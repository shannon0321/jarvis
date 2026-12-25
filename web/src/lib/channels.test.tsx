// @vitest-environment jsdom
// useChannels after forgetChannels(): a list read already out is not cached, and mounted hooks read again.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { channelOf, forgetChannels, useChannels, type Channel } from "./channels";
import { getState } from "./store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Each GET /channels waits until the test resolves it.
const reads: { path: string; resolve: (v: { channels: Channel[] }) => void }[] = [];

vi.mock("./api", () => ({
  api: vi.fn((path: string) => new Promise((resolve) => reads.push({ path, resolve }))),
  enc: encodeURIComponent, onCredentialChange: () => () => {}, credentialOwner: () => "test-owner",
}));

const ch = (c: Partial<Channel> & Pick<Channel, "id">): Channel => ({
  name: c.id, kind: "im", source: "plugin", installed: true, enabled: true, state: "connected", capabilities: {}, bind: "qr", ...c,
});

const app = ch({ id: "app", name: "Persona", kind: "app", source: "builtin", bind: "none", read_only: true, surfaces: ["网页"] });
const wechat = ch({ id: "wechat", name: "微信", account: { name: "微信用户 a1b2c3" } });
const feishu = ch({ id: "feishu", name: "飞书机器人", source: "builtin", bind: "fields", state: "error", error: "长连接断了", account: { name: "示例用户" } });
describe("where a message came from", () => {
  const list = [app, wechat, feishu];
  it("reads the client_msg_id's prefix against the channels there are", () => {
    expect(channelOf("wechat-message:12", list)?.name).toBe("微信");
    expect(channelOf("feishu-om_1", list)?.id).toBe("feishu");
    expect(channelOf("3f2a9c1e-1111-4222-8333-444455556666", list)).toBeUndefined(); // the app's own
    expect(channelOf("telegram-9", list)).toBeUndefined();
    expect(channelOf("app-1", list)).toBeUndefined(); // the apps are not a source to mark
    expect(channelOf(undefined, list)).toBeUndefined();
  });
});

describe("useChannels and forgetChannels", () => {
  let root: Root;
  let host: HTMLDivElement;

  function Names() {
    return <span>{useChannels().map((c) => c.name).join(",")}</span>;
  }

  function mount(children = <Names />) {
    root = createRoot(host);
    act(() => root.render(children));
  }

  async function respond(index: number, name: string) {
    await act(async () => {
      const read = reads[index];
      expect(read.path).toBe("/channels");
      read.resolve({ channels: [{ ...wechat, name }] });
    });
  }

  beforeEach(() => {
    reads.length = 0;
    Object.assign(getState(), { features: ["channels"] });
    host = document.createElement("div");
  });

  afterEach(() => {
    act(() => root.unmount());
    forgetChannels();
  });

  it("shares each generation across subscribers and never caches a late response", async () => {
    mount(<><Names /><Names /></>);
    expect(reads).toHaveLength(1);
    act(forgetChannels);
    expect(reads).toHaveLength(2);
    await respond(0, "Old");
    expect(host.textContent).toBe("");

    // A new mount joins the current read even after the stale read completed.
    act(() => root.unmount());
    mount();
    expect(host.textContent).toBe("");
    expect(reads).toHaveLength(2);
    await respond(1, "New");
    expect(host.textContent).toBe("New");

    // A cache hit still subscribes to later changes.
    act(() => root.unmount());
    mount();
    expect(reads).toHaveLength(2);
    expect(host.textContent).toBe("New");
    act(forgetChannels);
    expect(reads).toHaveLength(3);
    await respond(2, "Renamed");
    expect(host.textContent).toBe("Renamed");
  });

  it("reads again when a read was forgotten with no hook left", async () => {
    mount();
    act(() => root.unmount());
    forgetChannels();
    await respond(0, "Old");
    mount();
    expect(reads).toHaveLength(2);
    expect(host.textContent).toBe("");
    await respond(1, "New");
    expect(host.textContent).toBe("New");
  });
});
