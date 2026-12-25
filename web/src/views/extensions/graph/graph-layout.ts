import { layOutGraph } from "../../../lib/graph-layout";
import type { UIItem } from "../../../lib/extension-ui";

export const NODE_W = 224;
export const NODE_H = 64;
const PITCH_X = 272;
const PITCH_Y = 92;
const MARGIN = 32;
const FRAME_PAD = 12;
const CAPTION = 28;

type GraphInput = Pick<UIItem, "nodes" | "edges" | "layout" | "direction">;

/** Converts the shared layout's slots to pixels for the web canvas. */
export function layoutGraph({ nodes, edges, layout, direction }: GraphInput, folds: ReadonlySet<string>, still: boolean) {
  const slots = layOutGraph({ nodes: nodes ?? [], edges, layout, direction }, [...folds], still ? undefined : { maxLeafRows: 6 });
  const down = direction === "down";
  const width = (slots.size[0] - 1) * PITCH_X + NODE_W + 2 * MARGIN;
  const height = (slots.size[1] - 1) * PITCH_Y + NODE_H + 2 * MARGIN;
  const at = (id: string): [number, number] => {
    const [x, y] = slots.at[id];
    return [x * PITCH_X + MARGIN, y * PITCH_Y + MARGIN];
  };
  const curves = slots.edges.map(([from, to]) => {
    const [fx, fy] = at(from);
    const [tx, ty] = at(to);
    const [sx, sy, ex, ey] = down
      ? [fx + NODE_W / 2, fy + NODE_H, tx + NODE_W / 2, ty]
      : [fx + NODE_W, fy + NODE_H / 2, tx, ty + NODE_H / 2];
    const k = Math.max(24, down ? (ey - sy) / 2 : (ex - sx) / 2);
    return {
      from, to,
      path: down ? `M${sx} ${sy} C${sx} ${sy + k}, ${ex} ${ey - k}, ${ex} ${ey}` : `M${sx} ${sy} C${sx + k} ${sy}, ${ex - k} ${ey}, ${ex} ${ey}`,
    };
  });
  const frames = slots.frames.map(({ group, members }) => {
    const points = members.map(at);
    const xs = points.map(([x]) => x);
    const ys = points.map(([, y]) => y);
    const minX = Math.min(...xs);
    const minY = Math.min(...ys);
    return {
      group,
      left: minX - FRAME_PAD,
      top: minY - CAPTION,
      width: Math.max(...xs) - minX + NODE_W + 2 * FRAME_PAD,
      height: Math.max(...ys) - minY + NODE_H + FRAME_PAD + CAPTION,
    };
  });
  const first = slots.order[0];
  const origin: [number, number] = first === undefined ? [MARGIN, MARGIN] : at(first);
  return {
    slots, at, width, height, down, curves, frames, origin,
    foldGap: down ? PITCH_Y - NODE_H : PITCH_X - NODE_W,
  };
}

export type CanvasLayout = ReturnType<typeof layoutGraph>;
