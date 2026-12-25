// @vitest-environment jsdom
// The provider wizard's fields tell a screen reader what is wrong: a TextField with an error is aria-invalid and
// described by the error line, one with only a hint is described by the hint, and a SecretField's hint is linked too.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { SecretField, TextField } from "./ProviderFields";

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

const render = (node: React.ReactNode) => act(() => root.render(node));
/** The text of the element the field's aria-describedby points at, or null when it points nowhere. */
const description = (field: Element) => {
  const id = field.getAttribute("aria-describedby");
  return id ? document.getElementById(id)?.textContent ?? null : null;
};
const noop = () => {};

it("updates the text field description as an error clears and the hint goes away", () => {
  render(<TextField label="名字" value="a b" onChange={noop} hint="只用字母和数字" error="名字里不能有空格" />);
  const input = host.querySelector("input")!;
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect(description(input)).toBe("名字里不能有空格");

  render(<TextField label="名字" value="ok" onChange={noop} hint="只用字母和数字" />);
  expect(input.hasAttribute("aria-invalid")).toBe(false);
  expect(description(input)).toBe("只用字母和数字");

  render(<TextField label="名字" value="ok" onChange={noop} />);
  expect(input.hasAttribute("aria-describedby")).toBe(false);
  expect(input.hasAttribute("aria-invalid")).toBe(false);
});

it("keeps the masked key and multiline headers linked to their own hints", () => {
  const fields = (hint?: string) => <>
    <SecretField label="API key" value="" onChange={noop} hint={hint} />
    <SecretField label="请求头" value="" onChange={noop} hint="一行一个" multiline />
  </>;
  render(fields("只存在这台 hub 上"));
  const key = host.querySelector("input")!;
  expect(key.type).toBe("password");
  expect(description(key)).toBe("只存在这台 hub 上");
  expect(description(host.querySelector("textarea")!)).toBe("一行一个");

  render(fields());
  expect(key.hasAttribute("aria-describedby")).toBe(false);
  expect(description(host.querySelector("textarea")!)).toBe("一行一个");
});
