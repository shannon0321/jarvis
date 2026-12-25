// Drawings in whole pixels: rows of characters, a character for each pixel, "." for none. Which colour a character has, the figure's
// stylesheet says (ui/butler/butler.css).
export type Drawing = readonly string[];

/** A part of a drawing and where it is laid: pixels from the left, from the top. */
export type Part = readonly [x: number, y: number, rows: Drawing];

/** The parts over each other on an empty square, the first one lowest. In a part "." lets through what is under it and "_" clears
 *  it; what stands over the edge is cut off. */
export function compose(side: number, ...parts: readonly Part[]): Drawing {
  const grid = Array.from({ length: side }, () => Array.from({ length: side }, () => "."));
  for (const [left, top, rows] of parts) {
    rows.forEach((row, j) => [...row].forEach((pixel, i) => {
      const line = grid[top + j];
      if (pixel !== "." && line && left + i >= 0 && left + i < side) line[left + i] = pixel === "_" ? "." : pixel;
    }));
  }
  return grid.map((line) => line.join(""));
}

/** The pictures of a film side by side, one empty column between two. */
export const strip = (pictures: readonly Drawing[]): Drawing => pictures[0].map((_, y) => pictures.map((picture) => picture[y]).join("."));

/** For each colour the one path that fills all its pixels, a run of a row at a time. */
export function paths(drawing: Drawing): [colour: string, d: string][] {
  const byColour = new Map<string, string>();
  drawing.forEach((row, y) => {
    for (let x = 0; x < row.length;) {
      const colour = row[x];
      let end = x + 1;
      while (row[end] === colour) end++;
      if (colour !== ".") byColour.set(colour, `${byColour.get(colour) ?? ""}M${x} ${y}h${end - x}v1H${x}z`);
      x = end;
    }
  });
  return [...byColour];
}

/** The largest whole number of screen pixels one pixel of the drawing may cover, so that `side` of them fit into `room` CSS pixels
 *  on a screen with `ratio` pixels to one of those. At least one: a drawing is never made smaller than itself. */
export const wholePixels = (room: number, side: number, ratio: number) => Math.max(1, Math.floor((room * ratio) / side + 1e-6));
