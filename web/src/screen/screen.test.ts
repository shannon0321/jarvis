import { describe, expect, it } from "vitest";
import { accountOf, screenSocket, screenTarget } from "./screen";

describe("the live screen's page", () => {
  it("is /screen/<machine>, with this browser's token", () => {
    const at = (path: string) => screenTarget(path, () => "stored");
    expect(at("/screen/macbook")).toEqual({ mid: "macbook", token: "stored" });
    expect(at("/screen/mac%20mini/")?.mid).toBe("mac mini");
    expect(at("/screen/%ZZ")?.mid).toBe("%ZZ");
    expect(at("/screen")).toBeNull();
    expect(at("/machines/macbook")).toBeNull();
  });

  it("connects through the hub's port relay", () => {
    expect(screenSocket({ protocol: "http:", host: "hub.example:18660" }, "mac book", "a&b")).toBe(
      "ws://hub.example:18660/api/v1/machines/mac%20book/ports/5900/connect?token=a%26b",
    );
    expect(screenSocket({ protocol: "https:", host: "hub.example" }, "m", "t")).toMatch(/^wss:\/\//);
  });

  it("guesses the account from the home directory", () => {
    expect(accountOf("/Users/me")).toBe("me");
    expect(accountOf("/home/me")).toBe("");
    expect(accountOf(undefined)).toBe("");
  });
});
