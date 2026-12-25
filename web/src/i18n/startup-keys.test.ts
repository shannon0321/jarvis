import { describe, expect, it } from "vitest";
import { startupMatcher } from "./startup-keys";
import startup from "./startup-namespaces.json";
import modelIdMessages from "./locales/en/lib-model-id.json";

describe("startupMatcher", () => {
  const inStartup = startupMatcher(["common", "settings.avatar", "todos.stage_"]);

  it("takes a whole namespace", () => {
    expect(inStartup("common.ok")).toBe(true);
    expect(inStartup("commons.ok")).toBe(false);
  });

  it("takes every key that begins with a listed one: its plural forms and suffixes too", () => {
    for (const key of ["settings.avatar", "settings.avatar_one", "settings.avatar_hint", "todos.stage_plan", "todos.stage_pr"]) expect(inStartup(key), key).toBe(true);
    for (const key of ["settings.theme", "settings.avata", "todos.stage", "todos.kicker_plan", "other.avatar"]) expect(inStartup(key), key).toBe(false);
  });

  it("takes nothing from an empty list", () => {
    expect(startupMatcher([])("common.ok")).toBe(false);
  });

  it("loads the image viewer's words with the viewer and the attached photos' words at once", () => {
    expect(startup).not.toContain("chat-imageviewer");
    expect(startup).toContain("chat-attachedphotos");
  });

  it("loads model ID hints and validation messages with the model editors", () => {
    const configured = startupMatcher(startup);
    for (const key of Object.keys(modelIdMessages)) expect(configured(`lib-model-id.${key}`), key).toBe(false);
  });

  it("keeps what a reply shows eager and menu-only words in the intent-loaded catalog", () => {
    const configured = startupMatcher(startup);
    for (const key of [
      "chat-messageactions.copy", "rewind.editing", "rewind.unsupported",
    ]) expect(configured(key), key).toBe(true);
    for (const key of [
      "chat-messageactions.done", "chat-messageactions.save_as_prompt",
      "chat-messageactions.fork", "chat-messageactions.fork_chat",
      "chat-messageactions.select_text", "chat-messageactions.pick",
      "rewind.menu", "rewind.conversation", "rewind.code_and_conversation", "rewind.confirm_code",
    ]) expect(configured(key), key).toBe(false);
  });

  it("keeps main-chat header feedback eager without loading the new-main dialog's words", () => {
    const configured = startupMatcher(startup);
    for (const key of [
      "after_this_turn", "clear_detail", "clear_failed", "cleared", "close", "compact_detail", "compacting", "compacted",
      "compact_failed", "compact_start_failed", "new_main_detail", "new_main_ellipsis", "new_main_elsewhere",
    ]) expect(configured(`assistant-assistantchat.${key}`), key).toBe(true);
    for (const key of [
      "new_main_done_carried", "new_main_done", "new_main_failed", "new_main_title", "new_main", "new_main_body",
      "carry_summary", "carry_summary_hint",
    ]) expect(configured(`assistant-assistantchat.${key}`), key).toBe(false);
  });
});
