import type { ReactNode } from "react";
import { useChosenManager, useKnownDefault } from "../../lib/manager-choice";
import { Loading } from "../../ui/atoms";

/**
 * Which manager a configuration editor reads and writes, independently of late requests (its children are drawn again
 * for another one): the current assistant's, drawn once the roster says which manager that is (a kept pick counts
 * before).
 */
export function ConfigurationManager({ children }: { children: (manager: string) => ReactNode }) {
  const picked = useChosenManager();
  const knownDefault = useKnownDefault();
  const manager = picked ?? knownDefault;
  if (!manager) return <Loading />;
  return <div key={manager}>{children(manager)}</div>;
}
