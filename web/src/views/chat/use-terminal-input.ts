import { useLayoutEffect, useRef } from "react";

export function useTerminalInput() {
  const input = useRef<HTMLInputElement>(null);
  useLayoutEffect(() => {
    const node = input.current;
    return () => { if (node) node.value = ""; };
  }, []);
  return input;
}
