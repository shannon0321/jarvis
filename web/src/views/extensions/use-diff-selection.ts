import { useEffect, useMemo, useRef } from "react";
import { pickRange, type Spot } from "../../lib/code-review";
import { useMedia } from "../../lib/viewport";
import { useNativeState, type NativeLocal } from "./native-state";

export type LinePick = Spot & { start_line?: number };

export interface Picker {
  can: boolean;
  down: (spot: Spot, shift: boolean) => void;
  over: (spot: Spot) => void;
  up: () => void;
}

export function useDiffSelection(canComment: boolean, local?: NativeLocal) {
  const coarse = useMedia("(pointer: coarse)");
  const [pick, setPick] = useNativeState<LinePick | null>(local, "pick", null);
  const [box, setBox] = useNativeState<LinePick | null>(local, "box", null);
  const [draft, setDraft] = useNativeState(local, "draft", "");
  const anchor = useRef<Spot | null>(null);
  const dragging = useRef(false);
  const pickRef = useRef(pick);
  const boxRef = useRef(box);
  pickRef.current = pick;
  boxRef.current = box;

  const picker = useMemo<Picker>(() => ({
    can: canComment,
    down: (spot, shift) => {
      const active = boxRef.current;
      const from = shift ? anchor.current
        : coarse && active?.side === spot.side ? { side: active.side, line: active.start_line ?? active.line }
        : null;
      if (from) {
        const range = pickRange(from, spot);
        setPick(range);
        setBox(range);
      } else {
        anchor.current = spot;
        dragging.current = true;
        pickRef.current = spot;
        setPick(spot);
      }
    },
    over: (spot) => {
      if (!dragging.current || !anchor.current) return;
      pickRef.current = pickRange(anchor.current, spot);
      setPick(pickRef.current);
    },
    up: () => {
      if (!dragging.current) return;
      dragging.current = false;
      setBox(pickRef.current);
    },
  }), [canComment, coarse, local]);

  useEffect(() => {
    document.addEventListener("mouseup", picker.up);
    return () => document.removeEventListener("mouseup", picker.up);
  }, [picker]);

  return {
    picker, pick, box, draft, setDraft,
    openBox: (line: LinePick | null) => {
      setPick(line);
      setBox(line);
    },
  };
}
