package inbox

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

const (
	inboxWindow   = 7 * 24 * time.Hour // older unread chats / mail are history, not inbox
	inboxKeepDone = 3 * 24 * time.Hour // done items are the list's (for undo) this long, the newest inboxListDone of them
	inboxForget   = 8 * 24 * time.Hour // and are held in memory (so old unread messages don't come back) this long
	// inboxListDone: of those, a list carries the newest this many (list_done.go); Done pages the rest from the
	// history.
	inboxListDone = 200
	// inboxKeepHistory: done items stay in the database this long, paged by GET /api/v1/inbox/done (history.go);
	// inboxPurgeEvery is how often the rounds delete those past it.
	inboxKeepHistory = 90 * 24 * time.Hour
	inboxPurgeEvery  = time.Hour
	// The delivery ledger's rows: delivered and skipped ones stay this long, failed and uncertain ones longer.
	inboxKeepDeliveries = 30 * 24 * time.Hour
	inboxKeepAttention  = 90 * 24 * time.Hour
)

// Item kinds.
const (
	KindDM      = "dm"      // a person wrote to me
	KindMention = "mention" // @me / @all in a group
	KindGroup   = "group"   // new messages in a group I follow (not muted)
	KindBot     = "bot"     // a bot or app chat
	KindMail    = "mail"
)

// Triage tiers (triage.go).
const (
	TierAction = "action" // "Needs you"
	TierFYI    = "fyi"    // "FYI"
	TierNoise  = "noise"  // "Noise"
)

// InboxTranslation is one item's persisted translation into one language (read for backward compatibility).
type InboxTranslation struct {
	Subject          string `json:"subject"`
	Preview          string `json:"preview"`
	Text             string `json:"text,omitempty"` // the whole body; not in the list
	Clipped          bool   `json:"clipped,omitempty"`
	ModelFingerprint string `json:"model_fingerprint,omitempty"`
	Of               string `json:"of,omitempty"` // the item's Last it translates
}

type InboxItem struct {
	// Cooldowns pins matching alerts to the first arrival in each rule's window.
	Cooldowns map[string]cooldown `json:"cooldowns,omitempty"`

	ID          string     `json:"id"`
	Source      string     `json:"source"` // lark | mail
	Kind        string     `json:"kind"`
	Account     string     `json:"account"`      // "feishu" or a mail account id
	AccountName string     `json:"account_name"` // Lark (Feishu) / the mail address
	Title       string     `json:"title"`        // chat name / mail subject
	Sender      string     `json:"sender,omitempty"`
	Avatar      string     `json:"avatar,omitempty"`
	AvatarURL   string     `json:"avatar_url,omitempty"` // listed only, for Feishu; the stored avatar stays readable by older clients
	Preview     string     `json:"preview"`
	Count       int        `json:"count"`
	StartedAt   time.Time  `json:"started_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Tier        string     `json:"tier,omitempty"` // empty until triaged
	Summary     string     `json:"summary,omitempty"`
	Body        string     `json:"body,omitempty"` // an assistant row's text as Markdown (post.go, #9041)
	Reason      string     `json:"reason,omitempty"`
	Read        bool       `json:"read,omitempty"` // read somewhere else (Feishu, another mail client)
	DoneAt      *time.Time `json:"done_at,omitempty"`
	DoneBy      string     `json:"done_by,omitempty"` // user | dismissed | read | replied | superseded
	Lark        *InboxLark `json:"lark,omitempty"`
	// Conversation is where the item opens in a messaging source (#2138): listed
	// only, from Lark; an app with the source opens it there, an older one uses Lark.
	Conversation *wire.MessagingConversationRef `json:"conversation,omitempty"`
	Mail         *InboxMail                     `json:"mail,omitempty"`
	Doc          *InboxDoc                      `json:"doc,omitempty"` // a Feishu document's @me / comment (blocks.go)
	// Translations by target language, kept from when new foreign mail was translated before it was opened.
	Translations map[string]*InboxTranslation `json:"translations,omitempty"`
	Moment       *InboxMoment                 `json:"moment,omitempty"` // a Moments (company feed) post's comments / @me (blocks.go)
	// Connector: a thread of a connector's (GitHub…), Source being its id (connectors.go).
	Connector *InboxConnector `json:"connector,omitempty"`
	// TodoID links the item to the task handling it. SentOf records the source position Persona answered.
	TodoID string `json:"todo_id,omitempty"`
	SentOf string `json:"sent_of,omitempty"`
	// heldAtLoad is Last of an item linked to a to-do when it was read: no news to that to-do's worker (bound.go).
	heldAtLoad string
	// pendingReceive is what came in that no write has stored the consumers' plan of yet (consume.go).
	pendingReceive *inboxArrival
	// TodoForward is what became of the version bound_todo last sent to a bound open to-do (#12492, bound.go).
	TodoForward *InboxTodoForward `json:"todo_forward,omitempty"`
	// Mutes are what it can be muted by (listed only; mutes.go).
	Mutes []MuteOption `json:"mutes,omitempty"`
	// Version names what the item holds now (listed only): a bulk "Done" sends it back, so an item that took new
	// messages since the list was drawn is not filed with them (bulk.go).
	Version string `json:"version,omitempty"`
	// TriagedBy says who sorted an event (group.go): "model" (its title, summary and tier are the model's) or
	// "rules" (the connector grouped it and its rule tier stands, "By rule").
	TriagedBy string `json:"triaged_by,omitempty"`
	// Where names the source conversation or repository. TitleBy controls when grouping may update the title.
	Where   string `json:"where,omitempty"`
	TitleBy string `json:"title_by,omitempty"`
	Now     string `json:"now,omitempty"`
	// MergedFrom lists the rows merged into this one by hand (listed); MergedInto, on such a row, names this one and hides
	// it (kept, not listed). PreMergeTier is the tier this row had before (merge.go, #6480).
	MergedFrom   []InboxMergeRef `json:"merged_from,omitempty"`
	MergedInto   string          `json:"merged_into,omitempty"`
	PreMergeTier string          `json:"pre_merge_tier,omitempty"`
	// PreMergeTitle and PreMergeTitleBy are the title this row had before the model wrote one for the merged row
	// (MergeTitle), so Undo puts it back (merge_title.go, #7229). Kept, not listed.
	PreMergeTitle   string `json:"pre_merge_title,omitempty"`
	PreMergeTitleBy string `json:"pre_merge_title_by,omitempty"`
	MergeTitle      string `json:"merge_title,omitempty"`
	// Parent is what the item grew out of: another item, a todo or an agent session (parent.go, #2128).
	Parent *InboxParent `json:"parent,omitempty"`
	// Folder is the "/"-separated folder path the item is filed under ("" none); FolderBy says who filed it, "model"
	// or "user" (filing.go, #2463).
	Folder   string `json:"folder,omitempty"`
	FolderBy string `json:"folder_by,omitempty"`

	Status string            `json:"status,omitempty"`
	Urgent bool              `json:"urgent,omitempty"`
	Chain  []InboxChainEntry `json:"chain,omitempty"`
	// ChainCount is set only in a list asked with chain=last (items.go, #4742): a done item's chain is then
	// its newest entry alone, and this is how many it has. GET /api/v1/inbox/{id} has them all.
	ChainCount int            `json:"chain_count,omitempty"`
	Related    []InboxRelated `json:"related,omitempty"`

	// Bookkeeping: persisted, not listed (GET /api/v1/inbox/{id} returns Context).
	Last      string `json:"last,omitempty"`       // newest message position / mail uid in the item
	Context   string `json:"context,omitempty"`    // the conversation as text, for triage and "Hand to AI"
	TriagedAt string `json:"triaged_at,omitempty"` // Last when it was triaged
	BodyOf    string `json:"body_of,omitempty"`    // mail: Last when the full text was read into Preview / Context
	FolderOf  string `json:"folder_of,omitempty"`  // Last when the model was asked for its folder
	// Rules are the item's own triage rules, from its connector (InboxThing.Rules): they replace rules for it.
	Rules string `json:"rules,omitempty"`
	// TriageRev is the tier criteria's revision (inboxTriageRev) the model last sorted the item under: an open "Needs
	// you" item sorted under older criteria is sorted again once (triage.go).
	TriageRev int `json:"triage_rev,omitempty"`
	// RuleOf identifies items already triaged by rules in older stores.
	RuleOf string `json:"rule_of,omitempty"`
	// SettledOf is the evidence the manager filed the item on as handled elsewhere (settle.go): the newest source
	// position it read for a conversation, "mail:<uid>" for an answered mail, "todo:<id>" for a finished to-do. Reopened
	// by hand, the same evidence never files it again.
	SettledOf string `json:"settled_of,omitempty"`
	// RepliedOf is Last when a connector's state report recorded the owner's reply in the source (group_state.go).
	// The report repeats until new messages come, and the self_replied entry that says so can fall out of the newest
	// chainMax kept: this is what keeps the same report from counting as another reply (#8424).
	RepliedOf string `json:"replied_of,omitempty"`
	// ArrivedAt is the clock here when the item first held Last (ArrivedOf), as listed or saved: a bulk "Done" over a
	// filter leaves what arrived after the list it acted on (bulk.go). Rows stored before have UpdatedAt.
	ArrivedOf string    `json:"arrived_of,omitempty"`
	ArrivedAt time.Time `json:"arrived_at,omitzero"`
	// Meta is an event's meta as its connector wrote it (which messages are in it…): kept and handed back as it is,
	// never read here. Group is the event's conversation (group.go).
	Meta     json.RawMessage `json:"meta,omitempty"`
	Group    *InboxGroup     `json:"group,omitempty"`
	ChainSeq int             `json:"chain_seq,omitempty"`
}

type InboxLark struct {
	AccountID int `json:"account_id,omitempty"` // zero in legacy rows means primary account 1
	// OLAccount is what the apps pass as ol_account to the /api/v1/lark routes about this item: AccountID when that
	// is not lark.account, else zero (larkRequestAccount).
	OLAccount       int    `json:"ol_account,omitempty"`
	FeedID          string `json:"feed_id"`
	IsGroup         bool   `json:"is_group"`
	IsTopic         bool   `json:"is_topic,omitempty"`
	StartPosition   string `json:"start_position,omitempty"`   // the first new message (open the chat there)
	ReadPosition    string `json:"read_position,omitempty"`    // the chat's read position in Feishu, as of the last collection
	MentionPosition string `json:"mention_position,omitempty"` // the unread @me
	AtAll           bool   `json:"at_all,omitempty"`
	AtMe            bool   `json:"at_me,omitempty"` // an unread @me (not only @all): kept while the item is open
	// ReplyTo is the newest message from someone else; ThreadKind says where it sits: "" in the chat, "topic" in a
	// topic group's topic, "thread" in a thread of a normal group. A reply from the inbox goes there (the plugin's).
	ReplyTo    string `json:"reply_to,omitempty"`
	ThreadKind string `json:"thread_kind,omitempty"`
	// SenderID is who sent the newest message from someone else (a group's sender, to mute them).
	SenderID string `json:"sender_id,omitempty"`
}

// Values of InboxLark.ThreadKind.
const (
	LarkThreadTopic  = "topic"
	LarkThreadThread = "thread"
)

type InboxMail struct {
	AccountID  string                    `json:"account_id"`
	Mailbox    string                    `json:"mailbox"`
	Generation uint32                    `json:"generation,omitempty"` // follows known UIDVALIDITY changes in this mailbox
	UIDs       []uint32                  `json:"uids"`                 // oldest first
	MessageID  string                    `json:"message_id"`
	From       assistantwire.MailAddress `json:"from"`
	Direct     bool                      `json:"direct,omitempty"` // to me, not cc / a list
	Thread     string                    `json:"thread"`           // normalized subject: replies join the same item
}

// open: not filed, and not a member of a merged row (merge.go): a member is hidden and its survivor stands for it.
func (it *InboxItem) open() bool { return it.DoneAt == nil && it.MergedInto == "" }

// tiered: the item has a tier for what it holds now, the model's (TriagedAt) or, while the model fails on it, the
// rules' (RuleOf).
func (it *InboxItem) tiered() bool { return it.TriagedAt == it.Last || it.RuleOf == it.Last }

// conversationOf is where a chat item opens in its messaging source: the source is the connector's id ("lark", the
// Lark extension's source of the same id), the account the one the apps would pass as ol_account.
func conversationOf(it *InboxItem) *wire.MessagingConversationRef {
	if it.Lark == nil || it.Lark.FeedID == "" || it.Source == "" {
		return nil
	}
	ref := &wire.MessagingConversationRef{Source: it.Source, ID: it.Lark.FeedID, StartPosition: it.Lark.StartPosition,
		ReadPosition: it.Lark.ReadPosition, MentionPosition: it.Lark.MentionPosition}
	if it.Lark.OLAccount > 0 {
		ref.Account = strconv.Itoa(it.Lark.OLAccount)
	}
	return ref
}

// listed is the item as the list shows it (no context).
func (it *InboxItem) listed() InboxItem {
	c := *it
	c.Context, c.Last, c.TriagedAt, c.BodyOf, c.SentOf, c.Rules, c.ArrivedOf, c.FolderOf = "", "", "", "", "", "", "", ""
	c.TriageRev, c.SettledOf, c.RuleOf, c.RepliedOf = 0, "", "", ""
	c.ArrivedAt = time.Time{}
	c.Meta, c.Group, c.Cooldowns = nil, nil, nil
	c.ChainSeq = 0
	c.Status = it.status()
	c.Now, c.TitleBy = it.nowKey(), ""
	c.PreMergeTitle, c.PreMergeTitleBy, c.MergeTitle = "", "", ""
	c.Chain = listedChain(it)
	c.Related = slices.Clone(it.Related)
	c.Mutes = mutesOf(it)
	c.Version = inboxVersion(it)
	c.Conversation = conversationOf(it)
	if it.Source == "lark" && it.Lark != nil {
		c.AvatarURL = extwire.LarkAvatarURL(it.Avatar, it.Lark.AccountID)
	}
	if it.TodoForward != nil {
		tf := *it.TodoForward
		tf.Last = ""
		c.TodoForward = &tf
	}
	if it.Mail != nil {
		m := *it.Mail
		m.UIDs = slices.Clone(m.UIDs)
		c.Mail = &m
	}
	if it.Doc != nil {
		d := *it.Doc
		c.Doc = &d
	}
	if len(it.Translations) > 0 { // the list shows subject and preview; the body is fetched when the mail opens
		c.Translations = map[string]*InboxTranslation{}
		for k, t := range it.Translations {
			if t != nil && t.Of == it.Last {
				c.Translations[k] = &InboxTranslation{Subject: t.Subject, Preview: t.Preview, Clipped: t.Clipped}
			}
		}
	}
	if it.Moment != nil {
		m := *it.Moment
		m.Notices = append([]string(nil), it.Moment.Notices...)
		c.Moment = &m
	}
	if it.Connector != nil {
		k := *it.Connector
		// The apps get the picture's hub path, never the source's value (AGENTS/protocol/protocol.md "Avatars").
		k.AvatarURL, k.Avatar = extwire.AvatarURL(it.Source, k.Avatar), ""
		c.Connector = &k
	}
	return c
}

// viewed is the item as the Inbox view reads it: as listed, with the text, last version and metadata the list leaves
// out, from which the view tells that an item holds more than its preview and which channel it came in.
func (it *InboxItem) viewed() InboxItem {
	c := it.listed()
	c.Context, c.Last, c.Meta = it.Context, it.Last, slices.Clone(it.Meta)
	return c
}

// Listed is the item as GET /api/v1/inbox lists it (the hub's wire fixtures are made from it).
func (it InboxItem) Listed() InboxItem { return it.listed() }

// arrived stamps when the item came to hold what it holds (ArrivedAt), the first time it is listed or saved so. Under
// b.mu.
func (it *InboxItem) arrived(now time.Time) {
	if it.ArrivedOf != it.Last || it.ArrivedAt.IsZero() {
		it.ArrivedOf, it.ArrivedAt = it.Last, now
	}
}

// inboxVersion names what an item holds now (its newest message / mail / notice): it changes when something new
// comes into the item, not when it is triaged, read elsewhere or filed.
func inboxVersion(it *InboxItem) string { return assistantwire.InboxItemVersion(it.ID, it.Last) }

func (it *InboxItem) done(at time.Time, by string) {
	t := at
	it.DoneAt, it.DoneBy = &t, by
}
