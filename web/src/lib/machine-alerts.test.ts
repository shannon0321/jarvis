// The Machines page's alert model (#8037): which alerts a computer has, worst first; none for a computer the card
// explains itself (pending, never connected, its assistant offline); the cards' order (the apps' MachineConcern);
// and how far apart two builds are.
import { describe, expect, it } from "vitest";
import { alertLabel, buildGap, buildTime, concernOf, gapText, machineAlerts, offlineReason, orderMachines, peripheralBlocks, worst, type MachineAlert } from "./machine-alerts";
import type { Machine, MachineMetrics } from "./types";

const GB = 1024 ** 3;
const machine = (over: Partial<Machine> = {}): Machine => ({ id: "m", name: "Studio", online: true, system: { cores: 8, memory: 16 * GB }, ...over });
const metrics = (latest: NonNullable<MachineMetrics["latest"]>, over: Partial<MachineMetrics> = {}): MachineMetrics => ({ machine_id: "m", online: true, points: [], latest, ...over });
const kinds = (a: MachineAlert[]) => a.map((x) => `${x.kind}:${x.severity}`);

describe("machineAlerts", () => {
  it("has none for a healthy computer", () => {
    expect(machineAlerts({ machine: machine(), metrics: metrics({ t: 1, cpu: 20, mem_used: 4 * GB, mem_total: 16 * GB, disk_used: 10, disk_total: 100, load: 2 }) })).toEqual([]);
  });

  it("reads the thresholds of docs/server/machines.md, at and over each line", () => {
    const at = (latest: NonNullable<MachineMetrics["latest"]>) => kinds(machineAlerts({ machine: machine(), metrics: metrics(latest) }));
    expect(at({ t: 1, cpu: 74.9 })).toEqual([]);
    expect(at({ t: 1, cpu: 75 })).toEqual(["cpu:warning"]);
    expect(at({ t: 1, cpu: 90 })).toEqual(["cpu:critical"]);
    expect(at({ t: 1, mem_used: 12.8 * GB, mem_total: 16 * GB })).toEqual(["memory:warning"]);
    expect(at({ t: 1, mem_used: 14.4 * GB, mem_total: 16 * GB })).toEqual(["memory:critical"]);
    expect(at({ t: 1, disk_used: 80, disk_total: 100 })).toEqual(["disk:warning"]);
    expect(at({ t: 1, disk_used: 95, disk_total: 100 })).toEqual(["disk:critical"]);
    // load per core: 8 cores, 8 is 1× (warning), 16 is 2× (critical)
    expect(at({ t: 1, load: 7.9 })).toEqual([]);
    expect(at({ t: 1, load: 8 })).toEqual(["load:warning"]);
    expect(at({ t: 1, load: 16 })).toEqual(["load:critical"]);
  });

  it("takes the memory total from the sample, then the metrics' system, then the machine's", () => {
    const a = machineAlerts({ machine: machine({ system: { memory: 100 } }), metrics: metrics({ t: 1, mem_used: 95 }) });
    expect(kinds(a)).toEqual(["memory:critical"]);
    expect(a[0].value).toBe(95);
  });

  it("puts the worst first: critical, warning, info, then by kind", () => {
    const a = machineAlerts({
      machine: machine({ node_mismatch: true }),
      metrics: metrics({ t: 1, cpu: 80, mem_used: 15 * GB, mem_total: 16 * GB, disk_used: 85, disk_total: 100 }),
      launchers: 2,
    });
    expect(kinds(a)).toEqual(["memory:critical", "disk:warning", "cpu:warning", "launcher:warning", "mismatch:info"]);
    expect(a.find((x) => x.kind === "launcher")?.count).toBe(2);
    expect(worst(a)).toBe("critical");
  });

  it("gives an offline computer its reason and no metric alerts", () => {
    const m = machine({ online: false, error: "ssh: connect to host nas port 22: Operation timed out" });
    const a = machineAlerts({ machine: m, metrics: metrics({ t: 1, cpu: 99 }, { online: false }) });
    expect(a).toEqual([{ kind: "offline", severity: "critical", reason: "timeout" }]);
    expect(offlineReason(machine({ online: false, error_code: "node_service_down", error: "timed out" }))).toBe("node_service_down");
    expect(offlineReason(machine({ online: false, error: "something else" }))).toBe("unknown");
  });

  it("has none for a computer the card explains itself", () => {
    expect(machineAlerts({ machine: machine({ trust: "pending", online: false }) })).toEqual([]);
    expect(machineAlerts({ machine: machine({ online: false, error_code: "never_connected" }) })).toEqual([]);
    expect(machineAlerts({ machine: machine({ online: false, error: "timed out" }), managerOffline: true })).toEqual([]);
  });

  it("does not call a planned restart offline, and says a failed update", () => {
    expect(machineAlerts({ machine: machine({ online: false, deploy_phase: "restarting", deploying: true, node_mismatch: true }) })).toEqual([{ kind: "mismatch", severity: "info", busy: true }]);
    expect(kinds(machineAlerts({ machine: machine({ node_mismatch: true, deploy_error: "copy failed" }) }))).toEqual(["deploy_failed:warning"]);
  });

  it("labels each alert with its number, and an offline card's chip with what it opens", () => {
    expect(alertLabel({ kind: "memory", severity: "critical", value: 95.2 })).toBe("内存紧张 · 95%");
    expect(alertLabel({ kind: "launcher", severity: "warning", count: 2 })).toBe("启动器异常 · 2");
    expect(alertLabel({ kind: "load", severity: "warning", value: 1.24 })).toBe("负载偏高 · 每核 1.2");
    expect(alertLabel({ kind: "offline", severity: "critical" })).toBe("离线");
    expect(alertLabel({ kind: "offline", severity: "critical" }, true)).toBe("离线 · 排查");
  });
});

describe("a Mac the assistant cannot drive", () => {
  const computer = (over: object) => ({ enabled: true, installed: true, daemon: true, accessibility: "granted", screen_recording: "granted", desktop: "active", screen_sharing: true, ready: false, ...over }) as Machine["computer"];
  const browser = (over: object) => ({ enabled: true, installed: true, set_up: true, ready: false, screen_sharing: true, ...over }) as Machine["browser"];
  const locked = computer({ accessibility: "missing", desktop: "locked" });

  it("says one warning for what stops it, the desktop's reason first, and keeps every reason for the sheet", () => {
    const m = machine({ computer: locked, browser: browser({ ready: true }) });
    expect(machineAlerts({ machine: m })).toEqual([{ kind: "peripheral", severity: "warning", peripheralReason: "screen_locked" }]);
    expect(peripheralBlocks(machine({ computer: locked, browser: browser({ set_up: false }) }))).toEqual([
      { part: "computer", reason: "screen_locked" }, { part: "computer", reason: "permissions" }, { part: "browser", reason: "browser_setup" },
    ]);
  });

  it.each([
    ["a missing permission", { computer: computer({ screen_recording: "missing" }) }, "permissions"],
    ["no driver", { computer: computer({ installed: false, daemon: false, accessibility: undefined, screen_recording: undefined }) }, "not_ready"],
    ["no desktop of this user", { computer: computer({ desktop: "away" }) }, "not_ready"],
    ["an LCU with a part missing", { computer: computer({ backend: "lcu", accessibility: undefined, screen_recording: undefined }) }, "not_ready"],
    ["ego not set up", { browser: browser({ set_up: false }) }, "browser_setup"],
    ["ego not installed", { browser: browser({ installed: false, set_up: false }) }, "not_ready"],
    ["ego-browser failing", { browser: browser({}) }, "not_ready"],
  ])("reads %s", (_, over, reason) => {
    expect(machineAlerts({ machine: machine(over) }).map((a) => a.peripheralReason)).toEqual([reason]);
  });

  // the node says not ready for each of these, but nothing stops a call: computer.call starts an idle daemon
  it.each([
    ["is ready", { computer: computer({ ready: true }) }],
    ["has control turned off", { computer: computer({ enabled: false, desktop: "locked" }) }],
    ["only has its driver idle", { computer: computer({ daemon: false, accessibility: "unknown", screen_recording: "unknown" }) }],
    ["could not read the permissions", { computer: computer({ accessibility: "unknown", screen_recording: "unknown" }) }],
    ["was never asked", { computer: computer({ installed: false, daemon: false, checked: "0001-01-01T00:00:00Z" }), browser: browser({ installed: false, set_up: false, checked: "0001-01-01T00:00:00Z" }) }],
    ["is not a Mac with either", {}],
  ])("says nothing for a Mac that %s", (_, over) => {
    expect(machineAlerts({ machine: machine(over) })).toEqual([]);
  });

  it("takes a checked time for a Mac that was asked", () => {
    expect(machineAlerts({ machine: machine({ computer: computer({ desktop: "locked", checked: "2026-12-25T08:00:00Z" }) }) })).toHaveLength(1);
  });

  it("says nothing for an offline Mac, and follows the launchers and leads the version", () => {
    expect(kinds(machineAlerts({ machine: machine({ online: false, error: "timed out", computer: locked }) }))).toEqual(["offline:critical"]);
    expect(kinds(machineAlerts({ machine: machine({ computer: locked, node_mismatch: true }), launchers: 1 }))).toEqual(["launcher:warning", "peripheral:warning", "mismatch:info"]);
  });

  it("labels each reason, and the alert without one once it has cleared", () => {
    const label = (peripheralReason: MachineAlert["peripheralReason"]) => alertLabel({ kind: "peripheral", severity: "warning", peripheralReason });
    expect([label("screen_locked"), label("permissions"), label("browser_setup"), label("not_ready"), label(undefined)]).toEqual(["桌面已锁屏", "桌面控制待授权", "浏览器待设置", "外设未就绪", "操控电脑和浏览器"]);
  });

  it("classifies enabled unready Android phones into peripheral alerts without breaking ready, off or offline computers", () => {
    expect(machineAlerts({ machine: machine(), android: { enabled: true, ready: false, state: "locked" } }))
      .toEqual([{ kind: "peripheral", severity: "warning", peripheralReason: "android_locked" }]);
    expect(machineAlerts({ machine: machine(), android: { enabled: true, ready: false, state: "unauthorized" } })[0]?.peripheralReason)
      .toBe("android_unauthorized");
    expect(machineAlerts({ machine: machine(), android: { enabled: true, ready: false, state: "unplugged" } })[0]?.peripheralReason)
      .toBe("android_unplugged");
    expect(machineAlerts({ machine: machine(), android: { enabled: true, ready: false, state: "missing_adb" } })[0]?.peripheralReason)
      .toBe("android_not_ready");
    expect(machineAlerts({ machine: machine(), android: { enabled: true, ready: false, state: "missing_runtime" } })[0]?.peripheralReason)
      .toBe("android_not_ready");

    // Ready, disabled, or absent Android status emits zero alerts; offline computer keeps only offline alert
    expect(machineAlerts({ machine: machine(), android: { enabled: true, ready: true, state: "ready" } })).toEqual([]);
    expect(machineAlerts({ machine: machine(), android: { enabled: false, ready: false, state: "unplugged" } })).toEqual([]);
    expect(kinds(machineAlerts({ machine: machine({ online: false, error: "timed out" }), android: { enabled: true, ready: false, state: "locked" } }))).toEqual(["offline:critical"]);

    // Combines with Mac desktop/browser blocks in peripheralBlocks
    expect(peripheralBlocks(machine({ computer: locked }), { enabled: true, ready: false, state: "locked" })).toEqual([
      { part: "computer", reason: "screen_locked" },
      { part: "computer", reason: "permissions" },
      { part: "android", reason: "android_locked" },
    ]);

    const label = (peripheralReason: MachineAlert["peripheralReason"]) => alertLabel({ kind: "peripheral", severity: "warning", peripheralReason });
    expect([label("android_locked"), label("android_unauthorized"), label("android_unplugged"), label("android_not_ready")])
      .toEqual(["手机已锁屏", "手机待允许调试", "未连接手机", "安卓未就绪"]);
  });
});

describe("the cards' order", () => {
  const list = [
    machine({ id: "ok", name: "ok" }),
    machine({ id: "mismatch", node_mismatch: true }),
    machine({ id: "needs" }),
    machine({ id: "warn" }),
    machine({ id: "crit" }),
    machine({ id: "off", online: false, error: "timed out" }),
    machine({ id: "pending", trust: "pending" }),
    machine({ id: "ok2" }),
  ];
  const alertsOf: Record<string, MachineAlert[]> = {
    warn: [{ kind: "disk", severity: "warning" }],
    crit: [{ kind: "memory", severity: "critical" }],
    mismatch: [{ kind: "mismatch", severity: "info" }],
  };
  const concern = (m: Machine) => concernOf(m, alertsOf[m.id] ?? [], m.id === "needs" ? 1 : 0);

  it("follows MachineConcern: pending, offline, critical, warning, needs you, mismatch, then the rest in the hub's order", () => {
    expect(orderMachines(list, concern).map((m) => m.id)).toEqual(["pending", "off", "crit", "warn", "needs", "mismatch", "ok", "ok2"]);
  });

  it("keeps the same array when nothing moves", () => {
    const calm = [machine({ id: "a" }), machine({ id: "b" })];
    expect(orderMachines(calm, () => null)).toBe(calm);
  });
});

describe("builds", () => {
  it("reads a build's time off its name", () => {
    expect(buildTime("v0.9.0-14-g1a2b3c4-202611141020")).toBe(Date.UTC(2026, 10, 14, 10, 20));
    expect(buildTime("abc1234-dirty-202611010900")).toBe(Date.UTC(2026, 10, 1, 9, 0));
    expect(buildTime("mock")).toBeUndefined();
    expect(buildTime(undefined)).toBeUndefined();
  });

  it("says how far apart two builds are", () => {
    const gap = buildGap("v1-202611141020", "v1-202611110815");
    expect(gap).toBe(Date.UTC(2026, 10, 14, 10, 20) - Date.UTC(2026, 10, 11, 8, 15));
    expect(gapText(gap!)).toBe("3 天");
    expect(gapText(-5 * 3600_000)).toBe("5 小时");
    expect(gapText(10_000)).toBe("1 分钟");
    expect(buildGap("dev", "v1-202611110815")).toBeUndefined();
  });
});
