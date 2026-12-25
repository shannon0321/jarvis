import { expect, it } from "vitest";
import { unplain } from "./plain-words";

it("finds what a person cannot read, and leaves names and numbers alone", () => {
  for (const [text, why] of [["claude-relay-gpt-6.1-sol", "id"], ["127.0.0.1:8790", "address"], ["https://lab.example.com/api", "address"], ["来自 ~/.zshrc", "path"], ["/home/u/.local/bin/codex", "path"], ["EXAMPLE_TOKEN_STRING", "variable"],
    ["PATH 上的脚本", "word"], ["函数原文", "word"], ["内置 claude", "word"], ["hub 地址", "word"], ["todo_1f3b", "id"]]) expect(unplain(text).join(), text).toContain(why);
  for (const text of ["GPT-6.2 Sol、Opus 5.6 · 最高", "Mac mini 上没登录", "5 小时 58% 16:20 恢复", "公司开发（开发机）", "Set up by you, no limit", "7 天 · 周一 09:00", "A/B", "用 Key 接入"]) expect(unplain(text), text).toEqual([]);
  expect(unplain("在 n00-000-001 上")).not.toEqual([]);
  expect(unplain("在 n00-000-001 上", ["n00-000-001"])).toEqual([]);
});
