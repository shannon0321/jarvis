package prompts

// InboxItem is an inbox item as a model reads it (inbox/item): what kind of thing it is, then the conversation.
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
