// The values of the row under a message box (views/chat/ComposerBar.tsx), as its reader has them.

/** The model, which opens its panel. */
export const modelIn = (host: HTMLElement) => host.querySelector<HTMLButtonElement>("[data-model-pill]")!;
/** Its thinking effort, which opens the levels. */
export const levelIn = (host: HTMLElement) => host.querySelector<HTMLButtonElement>("[data-level-pill]")!;
/** What the Agent may do without asking, which opens the modes. */
export const permissionIn = (host: HTMLElement) => host.querySelector<HTMLButtonElement>('[data-testid="permission-picker"]')!;

/** "gateway · Opus 5.5 · 高": the launcher, the model and the effort as they stand there; undefined while nothing does. */
export function setupIn(host: HTMLElement): string | undefined {
  const model = modelIn(host);
  if (!model) return undefined;
  const parts = [model.querySelector<HTMLElement>("[data-pill-target]")?.title, model.querySelector("[data-pill-name]")?.textContent, host.querySelector("[data-pill-effort]")?.textContent];
  return parts.filter(Boolean).join(" · ");
}

/** Which of the two wait for the next message, by their clocks. */
export const waitingIn = (host: HTMLElement) => ["model", "level"].filter((part) => host.querySelector(`[data-${part}-pill="pending"]`));

/** Whether it gives way alone. A browser counts in sixty-fourths of a pixel: what the ratio leaves to a neighbour, one as wide as the whole
 *  row (760 px), has to round to nothing, for two of them are enough to end that neighbour in "…" too. */
export const yieldsAlone = (el: Element) => 760 / Number(/(?:^|\s)shrink-\[(\d+)\]/.exec(el.className)?.[1] ?? 1) < 1 / 128;

/** The mode by the name in its tip, for there is only a symbol in the row; undefined while nothing stands there. */
export const modeIn = (host: HTMLElement): string | undefined => permissionIn(host)?.title.split(/\n|[:：]/)[0];
/** That symbol. */
export const modeIconIn = (host: HTMLElement): string | undefined => permissionIn(host)?.querySelector("svg")?.dataset.icon;
