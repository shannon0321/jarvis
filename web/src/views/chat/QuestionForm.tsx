import type { ReactNode } from "react";
import type { Question } from "../../lib/types";
import { Choice } from "./Choice";

interface QuestionFormProps {
  question: Question;
  selected: readonly string[];
  disabled?: boolean;
  keyboardHints?: boolean;
  /** What is chosen has a tick: nothing sends it yet. */
  tick?: boolean;
  onChoose: (label: string) => void;
  children?: ReactNode;
}

/** Renders choices and the caller's write-in control, independently of how an answer is submitted. */
export function QuestionForm({ question, selected, disabled, keyboardHints, tick, onChoose, children }: QuestionFormProps) {
  return <>
    {(question.options ?? []).map((option, i) => (
      <Choice key={option.label} on={selected.includes(option.label)} multi={question.multi_select} tick={tick}
        label={option.label} desc={option.description}
        pick={question.recommend === option.label}
        hint={keyboardHints && i < 9 ? i + 1 : undefined} disabled={disabled}
        onClick={() => onChoose(option.label)} marker />
    ))}
    {children}
  </>;
}
