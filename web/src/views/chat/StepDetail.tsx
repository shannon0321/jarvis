import { itemFacets } from "../../lib/turn-upcast";
import { baseToolName, nativeQuestionAnswers, optionDisplay, pickedOption, questionCardPosted, questionResultAnswers, toolQuestions, typedAnswer, type ToolQuestion } from "../../lib/tool-detail";
import { isQuestionTool } from "../../lib/tool-registry";
import type { Item } from "../../lib/types";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Markdown } from "../../ui/Markdown";
import { t } from "../../i18n";
import { RecommendedTag } from "../../ui/RecommendedTag";

/** The step draws its own detail (StepDetail) instead of its input as text: a plan, or questions, to show. */
export function hasStepDetail(use: Item): boolean {
  const facet = itemFacets(use).interaction;
  if (facet?.kind === "plan" && facet.plan?.trim()) return true;
  if (facet?.kind === "question" && facet.questions?.length) return true;
  const name = baseToolName(use.tool_name ?? "");
  if (name !== "ExitPlanMode" && !isQuestionTool(name)) return false;
  const input = (use.tool_input ?? {}) as Record<string, unknown>;
  return name === "ExitPlanMode" ? typeof input.plan === "string" && input.plan.trim() !== "" : toolQuestions(input).length > 0;
}

function questionDetail(use: Item, result?: Item) {
  const input = use.tool_input;
  const native = toolQuestions(input);
  const facet = itemFacets(use).interaction;
  const questions = facet?.questions?.length ? facet.questions.map((q) => ({
    question: q.question, id: native.find((item) => item.question === q.question)?.id,
    header: q.header, options: q.options, multiSelect: q.multi_select,
  })) : native;
  const answers = (result && !result.is_error ? itemFacets(result).interaction?.answers ?? result.outcome?.answers ??
    questionResultAnswers(result.text ?? "", questions) : undefined) ?? nativeQuestionAnswers(input, questions);
  return { questions, answers };
}

/** Keep failures and other runtime output that the question detail cannot represent. */
export function showsResult(use: Item, result: Item): boolean {
  if (!hasStepDetail(use)) return true;
  const name = baseToolName(use.tool_name ?? "");
  if (isQuestionTool(name) && questionCardPosted(result.text)) return false;
  if (result.is_error) return true;
  if (name === "request_user_input_async" && /^\s*\{\s*"accepted"\s*:\s*true\s*\}\s*$/.test(result.text ?? "")) return false;
  return name !== "ask_user" && questionDetail(use, result).answers === undefined;
}

export function StepDetail({ use, result }: { use: Item; result?: Item }) {
  const name = baseToolName(use.tool_name ?? "");
  const input = (use.tool_input ?? {}) as Record<string, unknown>;
  const facet = itemFacets(use).interaction;
  if (facet?.kind === "plan" || name === "ExitPlanMode") {
    const plan = facet?.plan ?? (typeof input.plan === "string" ? input.plan : "");
    return plan ? (
      <div className="min-w-0" data-step-detail="plan">
        <Markdown text={plan} small />
      </div>
    ) : null;
  }
  const { questions, answers } = questionDetail(use, result);
  const ask = name === "ask_user" || answers !== undefined;
  if (!questions.length) return null;
  return (
    <div className="flex min-w-0 flex-col gap-3" data-step-detail={ask ? "ask-user" : "questions"}>
      {questions.map((q, i) => (
        <Question key={i} q={q} n={questions.length > 1 ? i + 1 : undefined} answer={ask ? (answers?.[q.question] ?? null) : undefined} />
      ))}
      {ask && result && !result.is_error && !Object.keys(answers ?? {}).length && <span className="text-[12px] text-ink-3">{t("chat-stepdetail.no_answer")}</span>}
    </div>
  );
}

/** One question with its options. `answer`: undefined for AskUserQuestion (the result says what was picked), else
 *  what the user answered (null: nothing), so each option is ticked or not. */
function Question({ q, n, answer }: { q: ToolQuestion; n?: number; answer?: string | null }) {
  const ticks = answer !== undefined;
  const typed = ticks ? typedAnswer(q, answer ?? undefined) : undefined;
  return (
    <div className="flex min-w-0 flex-col gap-1">
      {(q.header || q.multiSelect) && (
        <span className="flex flex-wrap gap-1">
          {q.header && <Tag>{q.header}</Tag>}
          {q.multiSelect && <Tag>{t("chat-stepdetail.multi_select")}</Tag>}
        </span>
      )}
      <span className="text-[13px] font-medium text-ink [overflow-wrap:anywhere]">
        {n ? `${n}. ` : ""}
        {q.question.trim()}
      </span>
      {q.options.map((o) => (
        <Choice key={o.label} label={o.label} option description={o.description} picked={ticks ? pickedOption(o.label, answer ?? undefined, q.multiSelect) : undefined} />
      ))}
      {typed && <Choice label={typed} picked />}
    </div>
  );
}

function Tag({ children }: { children: string }) {
  return <span className="rounded-[4px] bg-field px-1 text-[11px] font-medium whitespace-nowrap text-ink-2">{children}</span>;
}

/** An option: a dot, or (ask_user) a ring ticked when picked. */
function Choice({ label, option, description, picked }: { label: string; option?: boolean; description?: string; picked?: boolean }) {
  // only an option carries Claude's suffix; a typed answer is shown as written
  const shown = option ? optionDisplay(label.trim()) : { text: label.trim(), recommended: false };
  return (
    <span className="flex min-w-0 items-baseline gap-2 text-[12.5px] leading-[1.5]" data-picked={picked || undefined}>
      {picked === undefined ? (
        <span aria-hidden className="shrink-0 text-ink-3">·</span>
      ) : (
        <span aria-hidden className={cx("inline-flex size-[13px] shrink-0 translate-y-[2px] items-center justify-center self-start rounded-full border", picked ? "border-accent bg-accent text-white" : "border-line-strong")}>
          {picked && <Icon name="check" size={9} />}
        </span>
      )}
      <span className={cx("min-w-0 [overflow-wrap:anywhere]", picked === false ? "text-ink-3" : "text-ink-2", picked && "text-ink")}>
        {picked && <span className="sr-only">{t("chat-stepdetail.picked")}</span>}
        {shown.text}
        {shown.recommended && <RecommendedTag />}
        {description && <span className="text-ink-3">{t("chat-stepdetail.description", { text: description })}</span>}
      </span>
    </span>
  );
}
