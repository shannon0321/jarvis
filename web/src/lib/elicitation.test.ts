import { afterEach, describe, expect, it, vi } from "vitest";
import { api, CLIENT_FEATURES } from "./api";
import { answerLines } from "./answered";
import { defaults, dropElicitationDraft, elicitationDraft, elicitationResolution, elicitationSource, fields, numberInputMode, saveElicitationDraft, supported, urlHost, urlTarget, validate } from "./elicitation";
import { interactionAsk, interactionTitle } from "./interaction-ask";
import { reset } from "./store";
import type { Interaction } from "./types";

const schema = {
  type: "object",
  required: ["name", "count"],
  properties: {
    name: { type: "string", title: "名字", minLength: 2, default: "张三" },
    count: { type: "integer", minimum: 1, maximum: 5 },
    ratio: { type: "number", multipleOf: 0.1 },
    ok: { type: "boolean", default: true },
    color: { type: "string", enum: ["r", "g"], enumNames: ["红", "绿"] },
    tags: { type: "array", items: { type: "string", enum: ["a", "b", "c"] }, maxItems: 2 },
    token: { type: "string", format: "password", default: "never" },
    mail: { type: "string", format: "email" },
    day: { type: "string", format: "date" },
  },
};

const form = (s: Record<string, unknown> = schema): Interaction => ({
  id: "ix_1", machine_id: "m", session_id: "s", kind: "elicitation", mcp_server_name: "example-mcp",
  elicitation: { mode: "form", message: "请填写", requested_schema: s },
});

describe("elicitation form", () => {
  it("字段、必填和默认值（密码不预填）", () => {
    const list = fields(schema);
    expect(list.map((f) => f.key)).toEqual(["name", "count", "ratio", "ok", "color", "tags", "token", "mail", "day"]);
    expect(list.find((f) => f.key === "name")).toMatchObject({ title: "名字", required: true });
    expect(list.find((f) => f.key === "token")?.secret).toBe(true);
    expect(list.find((f) => f.key === "tags")?.choices).toEqual(["a", "b", "c"]);
    expect(defaults(schema)).toEqual({ name: "张三", ok: true });
    expect(supported(schema)).toBe(true);
  });

  it("逐项校验，数字从文本转成数", () => {
    const v = validate(schema, { name: "李四", count: "3", ratio: "0.3", tags: ["a", "b"], mail: "me@example.com", day: "2026-02-28" });
    expect(v.valid).toBe(true);
    expect(v.content).toEqual({ name: "李四", count: 3, ratio: 0.3, tags: ["a", "b"], mail: "me@example.com", day: "2026-02-28" });
    const bad = validate(schema, { name: "李", count: "1.5", ratio: "0.35", tags: ["a", "b", "c"], mail: "nope", day: "2026-02-30" });
    expect(bad.valid).toBe(false);
    expect(Object.keys(bad.errors).sort()).toEqual(["count", "day", "mail", "name", "ratio", "tags"]);
    expect(bad.errors.name).toBe("请检查填写内容和格式");
    expect(validate(schema, {}).errors).toEqual({ name: "请填写这一项", count: "请填写这一项" });
    expect(validate(schema, { name: "李四", count: "9" }).errors.count).toBeDefined();
    expect(validate(schema, { name: "李四", count: "3", color: "b" }).errors.color).toBeDefined();
  });

  it("超出子集的 schema 不能在网页上提交", () => {
    expect(supported({ ...schema, oneOf: [] })).toBe(false);
    expect(supported({ type: "object", properties: { x: { type: "object" } } })).toBe(false);
    expect(supported({ type: "object", properties: { x: { type: "string", pattern: "^a" } } })).toBe(false);
    expect(supported({ type: "object", properties: { x: { type: "string", format: "ipv4" } } })).toBe(false);
    expect(supported({ type: "object", properties: {}, required: ["missing"] })).toBe(false);
    expect(supported({ type: "object", properties: { x: { type: "array", items: { type: "string" } } } })).toBe(false);
    expect(supported(undefined)).toBe(false);
    const ix = form({ type: "object", properties: { x: { type: "string", pattern: "^a" } } });
    expect(elicitationResolution(ix, "accept", { x: "a" })).toBeUndefined();
    expect(elicitationResolution(ix, "decline", {})).toEqual({ action: "decline" });
  });

  it("提交 / 拒绝 / 取消对应 accept / decline / cancel", () => {
    const ix = form();
    expect(elicitationResolution(ix, "accept", { name: "李" , count: "2" })).toBeUndefined();
    expect(elicitationResolution(ix, "accept", { name: "李四", count: "2", ok: false })).toEqual({ action: "accept", content: { name: "李四", count: 2, ok: false } });
    expect(elicitationResolution(ix, "decline", {})).toEqual({ action: "decline" });
    expect(elicitationResolution(ix, "cancel", {})).toEqual({ action: "cancel" });
    expect(elicitationResolution({ ...ix, kind: "question" }, "decline", {})).toBeUndefined();
  });
});

describe("MCP scalar answers preserve the entered value", () => {
  const dateTime = { type: "string", format: "date-time" };
  const integer = { type: "integer" };

  function requiredForm(properties: Record<string, Record<string, string>>) {
    const requested = { type: "object", required: Object.keys(properties), properties };
    const ix = form(requested);
    return {
      accept: (values: Record<string, string>) => elicitationResolution(ix, "accept", values),
      reject: (values: Record<string, string>, invalid: string[]) => {
        const result = validate(requested, values);
        expect(result.valid).toBe(false);
        expect(Object.keys(result.errors).sort()).toEqual([...invalid].sort());
        expect(elicitationResolution(ix, "accept", values)).toBeUndefined();
        return result.content;
      },
    };
  }

  it("rejects calendar rollovers by field and keeps the original leap-day and offset text on correction", () => {
    const dates = requiredForm({ ordinary: dateTime, leap: dateTime, century: dateTime, april: dateTime, yearEnd: dateTime });
    const valid = {
      ordinary: "2026-02-28T12:00:00Z", leap: "2028-02-29T00:00:00+05:30", century: "2000-02-29T23:59:59.123Z",
      april: "2026-04-30T12:00:00+05:30", yearEnd: "2026-12-31T23:59:59-05:00",
    };
    dates.reject({
      ordinary: "2026-02-30T12:00:00Z", leap: "2026-02-29T12:00:00Z", century: "1900-02-29T12:00:00Z",
      april: "2026-04-31T12:00:00+05:30", yearEnd: "2026-13-01T12:00:00Z",
    }, ["ordinary", "leap", "century", "april", "yearEnd"]);
    dates.reject({ ...valid, century: "1900-02-29T12:00:00Z" }, ["century"]);
    expect(dates.accept(valid)).toEqual({ action: "accept", content: valid });
  });

  it("rejects invalid clock and offset components without normalizing valid lowercase timestamps", () => {
    const times = requiredForm({ start: dateTime, hour: dateTime, minute: dateTime, second: dateTime, offset: dateTime });
    const start = "2026-01-01t00:00:00z";
    expect(times.reject({
      start, hour: "2026-01-01T24:00:00Z", minute: "2026-01-01T12:60:00Z",
      second: "2026-01-01T12:00:60Z", offset: "2026-01-01T12:00:00+24:00",
    }, ["hour", "minute", "second", "offset"])).toEqual({ start });
    const valid = { start, hour: "2026-01-01T23:00:00Z", minute: "2026-01-01T12:59:00Z",
      second: "2026-01-01T12:00:59Z", offset: "2026-01-01T12:00:00+23:59" };
    expect(times.accept(valid)).toEqual({ action: "accept", content: valid });
  });

  it("preserves years 0000 through 0099 without a 1900 offset", () => {
    const dates = requiredForm({ leap: dateTime, first: dateTime, last: dateTime });
    const values = { leap: "0000-02-29T00:00:00Z", first: "0001-01-01T00:00:00Z", last: "0099-02-28T12:00:00Z" };
    expect(dates.accept(values)).toEqual({ action: "accept", content: values });
  });

  it("accepts both safe integer bounds and rejects rounded or out-of-range endpoints", () => {
    const range = requiredForm({ min: integer, max: integer });
    const valid = { min: "-9007199254740991", max: "9007199254740991" };
    range.reject({ min: "-9007199254740993", max: "9007199254740993" }, ["min", "max"]);
    expect(range.reject({ ...valid, max: "9007199254740992" }, ["max"])).toEqual({ min: Number.MIN_SAFE_INTEGER });
    expect(range.accept(valid)).toEqual({ action: "accept", content: { min: Number.MIN_SAFE_INTEGER, max: Number.MAX_SAFE_INTEGER } });
  });

  it("rejects nonintegral text even when the fractional digits disappear on conversion", () => {
    const counts = requiredForm({ whole: integer, large: integer, limit: integer });
    counts.reject({ whole: "1.0000000000000001", large: "9007199254740990.5", limit: "9007199254740991.0000000000000001" },
      ["whole", "large", "limit"]);
    expect(counts.accept({ whole: "2.0", large: "+002.00", limit: "1200e-2" })).toEqual({
      action: "accept", content: { whole: 2, large: 2, limit: 12 },
    });
  });

  it("distinguishes underflow from signed zero even with an extreme exponent", () => {
    const counts = requiredForm({ positive: integer, negative: integer, tiny: integer, scaled: integer });
    counts.reject({ scaled: "2e3", positive: "1e-400", negative: "-1e-400", tiny: "0.0001e-9999999999999999999999" },
      ["positive", "negative", "tiny"]);
    expect(counts.accept({ scaled: "2e3", positive: "0e9999999999999999999999", negative: "-0.00e-400", tiny: "0e-1000" })).toEqual({
      action: "accept", content: { positive: 0, negative: -0, tiny: 0, scaled: 2000 },
    });
  });

  it("retains numeric defaults, bounds, optional fields, number fractions and alternate actions", () => {
    const s = { type: "object", properties: {
      count: { type: "integer", default: 2, minimum: 1, maximum: 5 }, ratio: { type: "number" },
    } };
    expect(validate(s, defaults(s)).content).toEqual({ count: 2 });
    expect(validate(s, {}).valid).toBe(true);
    expect(validate(s, { count: "2e1" }).valid).toBe(false);
    expect(elicitationResolution(form(s), "accept", { count: ".001e3", ratio: "1.5" })).toEqual({
      action: "accept", content: { count: 1, ratio: 1.5 },
    });
    expect(validate(s, { count: 9007199254740992 }).valid).toBe(false);
    expect(elicitationResolution(form(s), "decline", { count: "1e-400" })).toEqual({ action: "decline" });
    expect(elicitationResolution(form(s), "cancel", { count: "1e-400" })).toEqual({ action: "cancel" });
  });
});

describe("elicitation url", () => {
  const url = "https://example.com/authorize";
  const ix: Interaction = { id: "ix_2", machine_id: "m", session_id: "s", kind: "elicitation", elicitation: { mode: "url", url, message: "请打开链接完成确认" } };

  it("只有打开过这个链接才能继续", () => {
    expect(elicitationResolution(ix, "accept", {})).toBeUndefined();
    expect(elicitationResolution(ix, "accept", {}, url)).toEqual({ action: "accept" });
    expect(elicitationResolution({ ...ix, elicitation: { mode: "url", url: `${url}?new=1` } }, "accept", {}, url)).toBeUndefined();
    expect(elicitationResolution(ix, "cancel", {})).toEqual({ action: "cancel" });
  });

  it("只认带主机、不带账号的 http(s) 链接", () => {
    expect(urlTarget(url)).toBe(url);
    expect(urlHost(url)).toBe("example.com");
    for (const bad of ["javascript:alert(1)", "https:///missing-host", "https:example.com", "https://user:pw@example.com/", "ftp://example.com/", "", undefined]) {
      expect(urlTarget(bad)).toBeUndefined();
      expect(elicitationResolution({ ...ix, elicitation: { mode: "url", url: bad } }, "accept", {}, bad)).toBeUndefined();
    }
  });
});

describe("elicitation 的文案", () => {
  it("来源、标题、摘要", () => {
    expect(elicitationSource({ ...form(), agent_type: "worker", mcp_config_source: "project" })).toEqual(["来自子 Agent · worker", "来自 MCP 服务器 example-mcp（配置来源：project）"]);
    expect(elicitationSource(form())).toEqual(["来自 MCP 服务器 example-mcp"]);
    // Persona's own server and a plugin's read as on Android (mcpServerLabel)
    expect(elicitationSource({ ...form(), mcp_server_name: "plugin_persona" })).toEqual(["来自 MCP 服务器 Persona"]);
    expect(elicitationSource({ ...form(), mcp_server_name: "plugin_docs" })).toEqual(["来自 MCP 服务器 docs"]);
    expect(interactionTitle(form())).toBe("MCP 表单等你填写");
    expect(interactionTitle({ ...form(), elicitation: { mode: "url", url: "https://example.com" } })).toBe("MCP 链接等你确认");
    expect(interactionAsk(form())).toBe("请填写");
  });

  it("答过的卡片：填了什么，密码只说填过", () => {
    expect(answerLines(form(), { action: "accept", content: { name: "李四", ok: false, color: "g", tags: ["a", "b"], token: "x" } })).toEqual([
      { label: "名字", answer: "李四" },
      { label: "ok", answer: "否" },
      { label: "color", answer: "绿" },
      { label: "tags", answer: "a，b" },
      { label: "token", answer: "（已填写）" },
    ]);
    expect(answerLines(form(), { action: "decline" })[0].answer).toBe("已拒绝");
    expect(answerLines(form(), { action: "cancel" })[0].answer).toBe("已取消");
    expect(answerLines({ ...form(), elicitation: { mode: "url", url: "https://example.com" } }, { action: "accept" })[0].answer).toBe("已打开链接，继续");
  });
});

describe("声明能力", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("每个请求带 X-Persona-Client，和 client_hello 的 platform / version 一致", async () => {
    const fetcher = vi.fn().mockResolvedValue(new Response("{\"interactions\":[]}", { status: 200 }));
    vi.stubGlobal("fetch", fetcher);
    await api("/interactions", { token: "t" });
    const headers = fetcher.mock.calls[0][1].headers as Headers;
    expect(headers.get("X-Persona-Client")).toBe("web/1");
    expect(CLIENT_FEATURES).toContain("elicitation");
  });
});

describe("elicitation 的输入和草稿", () => {
  it("数字键盘只给不能是负数的字段（手机的数字键盘没有负号）", () => {
    const f = (props: Record<string, unknown>) => fields({ type: "object", properties: { n: props } })[0];
    expect(numberInputMode(f({ type: "integer", minimum: 1 }))).toBe("numeric");
    expect(numberInputMode(f({ type: "number", exclusiveMinimum: 0 }))).toBe("decimal");
    expect(numberInputMode(f({ type: "integer" }))).toBeUndefined();
    expect(numberInputMode(f({ type: "number", minimum: -5 }))).toBeUndefined();
    expect(numberInputMode(f({ type: "string" }))).toBeUndefined();
  });

  it("草稿留着填过的和打开过的链接，不留密码", () => {
    saveElicitationDraft("ix_d", schema, { values: { name: "李四", token: "secret" }, opened: "https://example.com/a" });
    expect(elicitationDraft("ix_d")).toEqual({ values: { name: "李四" }, opened: "https://example.com/a" });
    dropElicitationDraft("ix_d");
    expect(elicitationDraft("ix_d")).toBeUndefined();
    saveElicitationDraft("ix_e", schema, { values: { name: "Example" } });
    reset(); // signing out leaves nothing of it behind
    expect(elicitationDraft("ix_e")).toBeUndefined();
  });
});
