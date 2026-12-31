// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Button } from "./atoms";
import { ErrorNotice, Notice } from "./ErrorNotice";
import { ListError } from "./ListError";
import { CardFrame, StreamSettledBar } from "./StreamCard";
import { EarlierFailure } from "../views/chat/ChatTimelinePills";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("CardFrame and StreamSettledBar (P1-1)", () => {
  it("renders unified neutral rounded-card bg-surface shadow-card with full wrapping title and reason", () => {
    const longTitle = "请确认是否执行本次灰度放量与配置切换（变更单 REL-2026-0912，覆盖核心路由与回调链路）";
    const multiLineReason = [
      "1. 已完成预发环境回归验证，核心吞吐与错误率指标均在基线内。",
      "2. 本次变更涉及两条路由规则与缓存键版本升级，不涉及数据库表结构变更。",
      "3. 若选择立即放量，将先切 10% 流量观察 15 分钟，异常自动回滚。",
      "4. 请结合当前发布窗口确认是否放行，或先暂缓等待下一批次。",
    ].join("\n");
    const html = renderToStaticMarkup(
      <CardFrame
        kind="ask"
        as="article"
        identity={<span className="text-attention">等你确认</span>}
        title={longTitle}
        reason={multiLineReason}
        evidence={<div>检查项 3/3 通过</div>}
        evidenceLabel="展开依据（3）"
        actions={<><Button size="sm" tone="quiet">取消</Button><Button size="sm" tone="primary">确认</Button></>}
      />,
    );
    expect(html).toContain('data-card-frame="ask"');
    expect(html).toContain("rounded-card bg-surface shadow-card");
    expect(html).not.toContain("bg-danger-wash");
    expect(html).not.toContain("bg-orange-tint");
    expect(html).not.toContain("line-clamp-");
    // nothing is cut: no element wears truncate (a Button's selector for a cut label only names it), nor under a variant
    // such as sm:truncate, which the class selector does not see
    const drawn = document.createElement("div");
    drawn.innerHTML = html;
    expect(drawn.querySelector(".truncate")).toBeNull();
    expect(drawn.querySelector('[class*=":truncate"]')).toBeNull();
    expect(drawn.querySelector("[data-card-frame-title=true]")?.getAttribute("lang")).toBe("zh-Hans");
    expect(drawn.querySelector("[data-card-frame-reason=true]")?.getAttribute("lang")).toBe("zh-Hans");
    expect(html).toContain("whitespace-pre-wrap");
    expect(html).toContain("break-words");
    expect(html).toContain(longTitle);
    expect(html).toContain(multiLineReason);
    expect(html).toContain('data-card-evidence="true"');
    expect(html).toContain("展开依据（3）");
  });

  it("renders StreamSettledBar as a single-line gray strip with formatted HH:MM timestamp", () => {
    const ts = new Date();
    ts.setHours(14, 5, 0, 0);
    const html = renderToStaticMarkup(
      <StreamSettledBar label="你选了「先灰度」" summary="选择发布策略" time={ts.getTime()} />,
    );
    expect(html).toContain('data-settled-bar="settled"');
    expect(html).toContain("rounded-card bg-inset shadow-hairline");
    expect(html).toContain("你选了「先灰度」");
    expect(html).toContain("14:05");
  });
});

describe("Unified three-tone Notice (P1-6)", () => {
  it("renders info, attention, and danger tones on neutral bg-surface without orange or red fills", () => {
    const tones = [
      ["info", "text-ink-3"],
      ["attention", "text-attention"],
      ["danger", "text-red"],
    ] as const;
    for (const [tone, iconClass] of tones) {
      const html = renderToStaticMarkup(
        <Notice
          tone={tone}
          message={`Notice ${tone}`}
          description="Next step explanation"
          actions={<Button size="sm">下一步</Button>}
        />,
      );
      expect(html).toContain(`data-notice-tone="${tone}"`);
      expect(html).toContain("rounded-card border border-line bg-surface");
      expect(html).toContain(iconClass);
      expect(html).not.toContain("bg-orange-tint");
      expect(html).not.toContain("bg-danger-wash");
    }
  });

  it("steps a Notice in a card or dialog down to the inset ground, and leaves a bare one bare", () => {
    act(() => root.render(<Notice message="nested" />));
    const el = host.querySelector<HTMLElement>("[data-notice]")!;
    expect(el.classList.contains("bg-surface")).toBe(true);
    expect(el.classList.contains("border-line")).toBe(true);
    // the variant needs a bg-surface ancestor, and never repaints a notice that drew itself transparent
    expect(el.classList.contains("[.bg-surface_&:not(.bg-transparent)]:bg-inset")).toBe(true);
  });

  it("keeps ErrorNotice as danger default with toggleable details and dismiss", () => {
    const onDismiss = vi.fn();
    act(() => root.render(
      <ErrorNotice message="请求失败" details={<pre>raw trace</pre>} onDismiss={onDismiss} />,
    ));
    const el = host.querySelector<HTMLElement>("[data-error-notice]")!;
    expect(el.getAttribute("data-notice-tone")).toBe("danger");
    expect(host.querySelector("[data-error-details]")).toBeNull();
    const toggle = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes("错误详情"))!;
    act(() => toggle.click());
    expect(host.querySelector("[data-error-details]")?.textContent).toContain("raw trace");
    act(() => host.querySelector<HTMLButtonElement>("[data-error-dismiss]")!.click());
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it("aligns ListError and ChatTimelinePills with three-tone Notice semantics and next-step actions", () => {
    const onRetry = vi.fn();
    const listHtml = renderToStaticMarkup(<ListError text="无法读取列表" onRetry={onRetry} />);
    expect(listHtml).toContain('data-notice-tone="danger"');
    expect(listHtml).toContain("无法读取列表");

    const earlierHtml = renderToStaticMarkup(<EarlierFailure error="network" onRetry={onRetry} />);
    expect(earlierHtml).toContain('data-notice-tone="danger"');
    expect(earlierHtml).toContain("text-red");
  });
});
