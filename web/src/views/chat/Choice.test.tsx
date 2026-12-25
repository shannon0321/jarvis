import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Choice } from "./Choice";

const marks = (props: Partial<React.ComponentProps<typeof Choice>>) => {
  const html = renderToStaticMarkup(<Choice on={false} label="Ship to everyone" onClick={() => {}} {...props} />);
  return { digit: /data-key-hint[^>]*>(\d)</.exec(html)?.[1], shape: (html.match(/size-3\.5 shrink-0/g) ?? []).length, filled: /bg-(ink|danger-fill)/.test(html) };
};

it("marks an option once: its digit, filled once chosen, or else a circle", () => {
  expect(marks({ hint: 2 })).toEqual({ digit: "2", shape: 0, filled: false });
  expect(marks({ hint: 2, on: true })).toEqual({ digit: "2", shape: 0, filled: true });
  expect(marks({ on: true })).toEqual({ digit: undefined, shape: 1, filled: true });
  // several can be chosen: the box says so, the digit is only its key
  expect(marks({ hint: 2, multi: true, on: true })).toEqual({ digit: "2", shape: 1, filled: true });
});
