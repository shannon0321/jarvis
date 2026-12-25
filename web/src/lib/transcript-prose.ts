const SILENT = /^(?:SILENT|\[(?:SILENT|NO_NEW_DMS|NO_UPDATES|NO_ACTION|NOTHING_TO_REPORT)\]|NO_NEW_DMS|NO_UPDATES|NO_ACTION|NOTHING_TO_REPORT)$/i;
const decoration = "`*_\"'“”‘’";
// i18n-ignore: punctuation accepted around a control marker in the source transcript.
const punctuation = ".。!！;；";
const systemLead = /^The following is a <SYSTEM_MESSAGE> not actually sent by the user\. It is provided by the system as important information to pay attention to\.[ \t]*\r?\n*/gm;
// Complete context and image blocks in user messages are decoded by parseUserText.
const modelOnly = /<(SYSTEM_MESSAGE|persona-envelope|persona-supervision|persona-view-errors)\b[^>]*>[\s\S]*?<\/\1>|<persona-(?:supervision|side-conversation)\b[^>]*\/>/g;
const assistantOnly = /<(persona-context|attached_images)\b[^>]*>[\s\S]*?<\/\1>/g;
const clippedModelBlock = /(?:^|\n)[ \t]*<(?:SYSTEM_MESSAGE|persona-envelope|persona-supervision|persona-view-errors)\b[^>]*>[\s\S]*$/;
const clippedAssistantBlock = /(?:^|\n)[ \t]*<(?:persona-context|attached_images)\b[^>]*>[\s\S]*$/;
const reportClaim = /\s*\[it says (?:not )?(?:merged(?:, (?:not )?deployed)?|deployed)(?:; the hub found [^\]\r\n]+)?\]\s*$/;

export function withoutModelOnlyBlocks(text: string): string {
  return text.includes("<") ? text.replace(systemLead, "").replace(modelOnly, "").replace(clippedModelBlock, "") : text;
}

// Only the edges are significant for a silence marker. A growing ordinary reply can be
// very long, and rescanning its body for trailing punctuation on each delta repeats work.
function trimMarks(text: string, marks: string, bothEnds = false): string {
  let start = 0, end = text.length;
  if (bothEnds) {
    while (start < end && marks.includes(text[start])) start++;
  }
  while (end > start && marks.includes(text[end - 1])) end--;
  return text.slice(start, end);
}

export function transcriptProse(text: string): string {
  const body = withoutModelOnlyBlocks(text);
  const shown = body.includes("<") ? body.replace(assistantOnly, "").replace(clippedAssistantBlock, "") : body;
  const prose = shown.trimEnd().endsWith("]") ? shown.replace(reportClaim, "") : shown;
  const unwrapped = trimMarks(prose.trim(), decoration, true);
  const token = trimMarks(trimMarks(unwrapped, punctuation).trim(), decoration, true).trim();
  return !token || SILENT.test(token) ? "" : prose;
}

export function transcriptPreview(text: string | undefined): string {
  return text ? transcriptProse(text).trim() : "";
}
