export function viewChanged<T extends object>(view: T, patch: Partial<T>): boolean {
  for (const key in patch) {
    if (view[key] !== patch[key]) return true;
  }
  return false;
}
