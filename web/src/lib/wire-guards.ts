// Structural validation for JSON records at the web adapters.
type Guard<T> = (value: unknown) => value is T;
type RequiredFields<T> = { [K in keyof T as undefined extends T[K] ? never : K]: Guard<T[K]> };
type OptionalFields<T> = { [K in keyof T as undefined extends T[K] ? K : never]-?: Guard<Exclude<T[K], undefined>> };

export const record = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);
export const string = (value: unknown): value is string => typeof value === "string";
export const id = (value: unknown): value is string => string(value) && value.length > 0;
export const boolean = (value: unknown): value is boolean => typeof value === "boolean";
export const number = (value: unknown): value is number => typeof value === "number" && Number.isFinite(value);
export const sequence = (value: unknown): value is number => number(value) && Number.isSafeInteger(value) && value >= 0;
export const positive = (value: unknown): value is number => sequence(value) && value > 0;

export function list<T>(guard: Guard<T>): Guard<T[]> {
  return (value): value is T[] => Array.isArray(value) && value.every(guard);
}

export function nullable<T>(guard: Guard<T>): Guard<T | null> {
  return (value): value is T | null => value === null || guard(value);
}

export function oneOf<const T extends string>(...values: T[]): Guard<T> {
  const allowed = new Set<string>(values);
  return (value): value is T => string(value) && allowed.has(value);
}

/** Unknown fields pass through. A valid record keeps its identity and needs no copy. */
export function shape<T extends object>(
  required: RequiredFields<T> & Record<string, Guard<unknown>>,
  ...[optional]: keyof OptionalFields<T> extends never ? [] : [OptionalFields<T> & Record<string, Guard<unknown>>]
): Guard<T & Record<string, unknown>> {
  const requiredFields = Object.entries(required);
  return (value): value is T & Record<string, unknown> => {
    if (!record(value)) return false;
    for (const [key, guard] of requiredFields) if (!guard(value[key])) return false;
    return !optional || optionalFields(value, optional);
  };
}

export function optionalFields(value: Record<string, unknown>, checks: Record<string, (value: unknown) => boolean>): boolean {
  for (const key of Object.keys(value)) {
    if (Object.hasOwn(checks, key) && value[key] !== undefined && !checks[key](value[key])) return false;
  }
  return true;
}
