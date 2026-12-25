package prompts

// InboxItem is an inbox item as the draft model reads it (inbox/item): what kind of thing it is, then the conversation.
type InboxItem struct {
	Language   string // Native language name; empty preserves the legacy Chinese output.
	Kind       string // dm | mention | group | bot | doc | moment | mail; a connector's own (inbox/kinds/<source>)
	MailDirect bool   // mail: sent to me, not cc / a list
	// Source is a connector's id ("github") for its items, "" for Feishu's and mail's.
	Source string
	// Described is what the item's kind is, as a plugin's connector says (its kind_descriptions); "" otherwise.
	Described string
	Context   string
	// Latest is the newest Lark DM's preview, separate from the older conversation; "" for other sources.
	Latest string
}

func RenderInboxItem(it InboxItem) string { return render("inbox/item", it) }

// LarkCLIInboxContext separates the incoming batch from older conversation context.
type LarkCLIInboxContext struct {
	Current, History string
}

func RenderLarkCLIInboxContext(c LarkCLIInboxContext) string {
	return render("inbox/larkcli_context", c)
}

// InboxDraft is the system prompt for drafting a reply in the user's voice (inbox/draft).
type InboxDraft struct {
	Owner string // "" is the Chinese "you"
	Notes string // what the assistant knows about the user, trimmed
	// Language is the user's language by its own name ("English"), for a WeChat reply when the other side's
	// is unclear; "" keeps WeChat replies in Chinese, as before i18n.
	Language string
	// Context is what extensions wrote for the Inbox (inbox/extension_context); Rewrite asks again after a draft
	// repeated a sentence an extension marked never to quote.
	Context []ExtensionContext
	Rewrite bool
}

func RenderInboxDraft(d InboxDraft) string { return render("inbox/draft", d) }

// InboxDraftInput is the item and how the user wants to answer (inbox/draft_input).
type InboxDraftInput struct {
	Language    string // Native language name; empty preserves the legacy Chinese output.
	Item        InboxItem
	Instruction string
}

func RenderInboxDraftInput(in InboxDraftInput) string { return render("inbox/draft_input", in) }
