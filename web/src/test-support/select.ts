import { act } from "react";

function open(trigger: HTMLButtonElement) {
  act(() => trigger.click());
  const list = document.getElementById(trigger.getAttribute("aria-controls")!);
  if (!list) throw new Error(`Select did not open: ${trigger.outerHTML}`);
  return [...list.querySelectorAll<HTMLElement>('[role="option"]')];
}

export function selectOptions(trigger: HTMLButtonElement) {
  const options = open(trigger).map((row) => ({ value: row.dataset.value!, textContent: row.textContent }));
  act(() => trigger.click());
  return options;
}

export function chooseOption(trigger: HTMLButtonElement, value: string) {
  const row = open(trigger).find((option) => option.dataset.value === value);
  if (!row) throw new Error(`No option for ${value}`);
  act(() => row.click());
}
