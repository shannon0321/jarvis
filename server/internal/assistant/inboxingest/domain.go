// Package inboxingest implements standardized HTTP ingestion of external
// messages into the unified Inbox, with idempotent deduplication on
// (source, external_id), zero background model calls, and explicit opt-in
// delivery into the main conversation under untrusted-content isolation.
package inboxingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	// CategoryInbox is the single message category for HTTP-ingested external messages.
	CategoryInbox = "inbox"

	MainStatusSkipped   = "skipped"
	MainStatusPending   = "pending"
	MainStatusDelivered = "delivered"
	MainStatusFailed    = "failed"

	CodeNoMainConversation = "no_main_conversation"
	CodeWorkAssistant      = "work_assistant"
	CodeMainUnavailable    = "main_unavailable"
	CodeMainDeliveryFailed = "main_delivery_failed"
	CodeGateArchived       = "gate_archived" // a rule filed the push, so it did not go to the main conversation

	// mainLease is how long a running main delivery may take before its receipt stands as uncertain.
	mainLease = 3 * time.Minute

	maxSourceLen     = 64
	maxExternalIDLen = 256
	maxSenderField   = 160
	maxTitleLen      = 240
	maxContentLen    = 64000
	maxMetadataBytes = 32 << 10
	maxURLLen        = 2048
	maxPreviewRunes  = 200
	maxContextRunes  = 16000
	maxBodyRunes     = 6000
	maxErrMsgRunes   = 300
	fallbackTitleMax = 80
)

var sourcePattern = lazyre.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Store persists HTTP-ingested messages atomically with their idempotency key and ledger rows.
type Store interface {
	ClaimInboxHTTPIngest(ctx context.Context, ingest managerstore.InboxHTTPIngest, item managerstore.InboxRow) (managerstore.InboxHTTPIngest, bool, error)
	UpdateInboxHTTPIngestMain(ctx context.Context, source, externalID, status, machineID, sessionID, errCode, errMsg string, updatedAt time.Time) error
	SettleInboxDelivery(ctx context.Context, row managerstore.InboxDelivery) error
}

var _ Store = (*managerstore.Store)(nil)

// Book bridges ingested items into the live Inbox book and change feed.
type Book interface {
	Ready(ctx context.Context) error
	// EncodeExternal builds the item's row and what the Inbox's consumers planned for it: when a rule filed it and
	// the ledger rows written with it.
	EncodeExternal(spec assistantwire.InboxHTTPItem) (raw []byte, doneAt *time.Time, deliveries []managerstore.InboxDelivery, archivedByGate bool, err error)
	PublishExternal(ctx context.Context, raw []byte) error
	RecordMainForward(ctx context.Context, itemID, machineID, sessionID string)
}

// MainTarget identifies the main conversation that received an external message.
type MainTarget struct {
	MachineID string
	SessionID string
}

// MainMessage is the rendered Inbox message delivered to the main conversation.
type MainMessage struct {
	ItemID     string
	OnceID     string
	Source     string
	ExternalID string
	Sender     string
	Title      string
	Text       string
	Observe    bool // a rule-triggered send is one dispatch into the Inbox lineage
}

// MainDeliverer sends a rendered external Inbox message to the main conversation.
type MainDeliverer interface {
	DeliverMain(ctx context.Context, msg MainMessage) (target MainTarget, code string, err error)
}

// UnknownDelivery is a DeliverMain error after which the message may or may not have reached the conversation.
type UnknownDelivery struct{ Err error }

func (u UnknownDelivery) Error() string { return u.Err.Error() }
func (u UnknownDelivery) Unwrap() error { return u.Err }

// Dependencies injects all collaborators needed by the HTTP inbox ingestion domain.
type Dependencies struct {
	Store     func() Store
	Book      Book
	Deliverer MainDeliverer
	Language  func(context.Context) string
	Now       func() time.Time
	Logf      func(string, ...any)
}

// Sender accepts either a plain JSON string or a structured sender object.
type Sender struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Handle string `json:"handle,omitempty"`
	rawErr error
}

// UnmarshalJSON parses sender as either a string or {"id","name","handle"}.
func (s *Sender) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = Sender{rawErr: errors.New("sender is required")}
		return nil
	}
	if trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			*s = Sender{rawErr: errors.New("sender must be a string or an object with id, name, or handle")}
			return nil
		}
		*s = Sender{Name: name}
		return nil
	}
	if trimmed[0] != '{' {
		*s = Sender{rawErr: errors.New("sender must be a string or an object with id, name, or handle")}
		return nil
	}
	var obj struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Handle string `json:"handle"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&obj); err != nil {
		*s = Sender{rawErr: errors.New("sender object accepts only string fields id, name, and handle")}
		return nil
	}
	*s = Sender{ID: obj.ID, Name: obj.Name, Handle: obj.Handle}
	return nil
}

// Request is the standardized HTTP ingestion JSON request payload.
type Request struct {
	Source        string          `json:"source"`
	ExternalID    string          `json:"external_id"`
	Sender        Sender          `json:"sender"`
	Title         string          `json:"title,omitempty"`
	Subject       string          `json:"subject,omitempty"`
	Content       string          `json:"content,omitempty"`
	Text          string          `json:"text,omitempty"`
	Timestamp     string          `json:"timestamp,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
	DeliverToMain bool            `json:"deliver_to_main,omitempty"`

	// The channel fields, all optional: a channel adapter (an IM app, mail, a webhook) names itself and the
	// conversation the message came from.
	AdapterID    string                             `json:"adapter_id,omitempty"`
	AccountID    string                             `json:"account_id,omitempty"`
	ChannelKind  string                             `json:"channel_kind,omitempty"`
	Conversation *assistantwire.ChannelConversation `json:"conversation,omitempty"`
	Mentions     json.RawMessage                    `json:"mentions,omitempty"`
	Quote        json.RawMessage                    `json:"quote,omitempty"`
	Attachments  json.RawMessage                    `json:"attachments,omitempty"`
	CanReply     *bool                              `json:"can_reply,omitempty"`
	ReplyTarget  json.RawMessage                    `json:"reply_target,omitempty"`
	TrustLevel   string                             `json:"trust_level,omitempty"`
	// AddressedTo is whom the message mainly addresses, as the gateway read its mentions: owner, assistant (the
	// owner's agent identity in the channel), both, or cc (neither: a copy). An unknown value is dropped.
	AddressedTo string `json:"addressed_to,omitempty"`
}

// MainDelivery describes the outcome of optional delivery to the main conversation.
type MainDelivery struct {
	Requested bool   `json:"requested"`
	Status    string `json:"status"`
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Code      string `json:"code,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Result is returned for both newly ingested (201) and deduplicated (200) pushes.
type Result struct {
	ItemID        string       `json:"item_id"`
	Source        string       `json:"source"`
	ExternalID    string       `json:"external_id"`
	Category      string       `json:"category"`
	Duplicate     bool         `json:"duplicate"`
	DeliverToMain bool         `json:"deliver_to_main"`
	MainDelivery  MainDelivery `json:"main_delivery"`
}

// HTTPError carries a status code and stable machine-readable API error code.
type HTTPError struct {
	Status int
	Code   string
	Err    error
}

func (e *HTTPError) Error() string { return e.Err.Error() }
func (e *HTTPError) Unwrap() error { return e.Err }

type keyLock struct {
	mu   sync.Mutex
	refs int
}

// Domain coordinates validation, deduplication, Inbox persistence, and optional
// untrusted main-conversation forwarding for HTTP-ingested messages.
type Domain struct {
	deps  Dependencies
	now   func() time.Time
	logf  func(string, ...any)
	mu    sync.Mutex
	locks map[string]*keyLock
	mem   map[string]managerstore.InboxHTTPIngest
}

// New constructs a Domain with its injected collaborators.
func New(deps Dependencies) *Domain {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logf := deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Domain{
		deps:  deps,
		now:   now,
		logf:  logf,
		locks: map[string]*keyLock{},
		mem:   map[string]managerstore.InboxHTTPIngest{},
	}
}

// ItemID returns the deterministic Inbox item id for a normalized (source, external_id) pair.
func ItemID(source, externalID string) string {
	sum := digestOf(source, externalID)
	return "http:" + hex.EncodeToString(sum[:16])
}

func digestOf(source, externalID string) [32]byte {
	return sha256.Sum256([]byte(source + "\x00" + externalID))
}

func (d *Domain) acquireKey(key string) func() {
	d.mu.Lock()
	kl := d.locks[key]
	if kl == nil {
		kl = &keyLock{}
		d.locks[key] = kl
	}
	kl.refs++
	d.mu.Unlock()
	kl.mu.Lock()
	return func() {
		kl.mu.Unlock()
		d.mu.Lock()
		kl.refs--
		if kl.refs == 0 && d.locks[key] == kl {
			delete(d.locks, key)
		}
		d.mu.Unlock()
	}
}

func (d *Domain) store() Store {
	if d.deps.Store == nil {
		return nil
	}
	return d.deps.Store()
}

type normalized struct {
	spec          assistantwire.InboxHTTPItem
	content       string
	onceID        string
	deliverToMain bool
	explicitTitle string
	channel       *channelMeta
}

// Ingest validates, deduplicates, persists, and optionally forwards an external message.
func (d *Domain) Ingest(ctx context.Context, req Request) (Result, error) {
	if d.deps.Book == nil {
		return Result{}, &HTTPError{Status: http.StatusServiceUnavailable, Code: assistantwire.CodeInboxUnavailable, Err: errors.New("inbox is unavailable")}
	}
	if err := d.deps.Book.Ready(ctx); err != nil {
		return Result{}, &HTTPError{Status: http.StatusServiceUnavailable, Code: assistantwire.CodeInboxUnavailable, Err: err}
	}
	now := d.now().UTC()
	n, err := normalizeRequest(req, now)
	if err != nil {
		return Result{}, err
	}

	key := n.spec.Source + "\x00" + n.spec.ExternalID
	unlock := d.acquireKey(key)
	defer unlock()

	if err := addChannel(&n); err != nil {
		return Result{}, err
	}

	stored, created, receipt, err := d.persist(ctx, key, n, now)
	if err != nil {
		return Result{}, err
	}
	if !created {
		return Result{ItemID: stored.ItemID, Source: stored.Source, ExternalID: stored.ExternalID, Category: CategoryInbox,
			Duplicate: true, DeliverToMain: stored.DeliverToMain, MainDelivery: deliveryFromRow(stored)}, nil
	}
	delivery := deliveryFromRow(stored)
	if receipt != nil && stored.MainStatus == MainStatusPending {
		var unknown bool
		delivery, unknown = d.deliverMain(ctx, n)
		d.recordMainOutcome(ctx, key, n, delivery, settled(*receipt, delivery, unknown, d.now().UTC()))
		if delivery.Status == MainStatusDelivered {
			d.deps.Book.RecordMainForward(ctx, n.spec.ID, delivery.MachineID, delivery.SessionID)
		}
	}

	return Result{
		ItemID:        n.spec.ID,
		Source:        n.spec.Source,
		ExternalID:    n.spec.ExternalID,
		Category:      CategoryInbox,
		Duplicate:     false,
		DeliverToMain: n.deliverToMain,
		MainDelivery:  delivery,
	}, nil
}

// Distinct message ids can describe the same alert. Serialize matching alerts through
// publication so the next gate sees the committed anchor. Delivery runs outside this lock.
func (d *Domain) persist(ctx context.Context, key string, n normalized, now time.Time) (managerstore.InboxHTTPIngest, bool, *managerstore.InboxDelivery, error) {
	unlock := d.acquireKey("alert\x00" + n.spec.Source + "\x00" + n.spec.SenderDisplay + "\x00" + n.spec.Title)
	defer unlock()
	itemData, doneAt, deliveries, archived, err := d.deps.Book.EncodeExternal(n.spec)
	if err != nil {
		return managerstore.InboxHTTPIngest{}, false, nil, &HTTPError{Status: http.StatusInternalServerError, Code: "ingest_encode_failed", Err: err}
	}

	initialStatus := MainStatusSkipped
	if n.deliverToMain {
		initialStatus = MainStatusPending
	}
	row := managerstore.InboxHTTPIngest{
		Source:        n.spec.Source,
		ExternalID:    n.spec.ExternalID,
		ItemID:        n.spec.ID,
		DeliverToMain: n.deliverToMain,
		MainStatus:    initialStatus,
		OnceID:        n.onceID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	var receipt *managerstore.InboxDelivery
	switch {
	case n.deliverToMain && archived: // the rule wins over the push's deliver_to_main
		row.MainStatus, row.MainErrorCode = MainStatusSkipped, CodeGateArchived
	case n.deliverToMain:
		r := mainReceipt(n, now)
		receipt, deliveries = &r, append(deliveries, r)
	}

	stored, created, err := d.claim(ctx, key, row, managerstore.InboxRow{
		ID:         n.spec.ID,
		Data:       itemData,
		UpdatedAt:  n.spec.Timestamp,
		DoneAt:     doneAt,
		Deliveries: deliveries,
	})
	if err != nil {
		return managerstore.InboxHTTPIngest{}, false, nil, &HTTPError{Status: http.StatusInternalServerError, Code: "ingest_persist_failed", Err: err}
	}
	if created {
		if err := d.deps.Book.PublishExternal(ctx, itemData); err != nil {
			d.logf("inbox ingest: publish %s: %v", n.spec.ID, err)
		}
	}
	return stored, created, receipt, nil
}

func (d *Domain) claim(ctx context.Context, key string, row managerstore.InboxHTTPIngest, item managerstore.InboxRow) (managerstore.InboxHTTPIngest, bool, error) {
	if st := d.store(); st != nil {
		return st.ClaimInboxHTTPIngest(ctx, row, item)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, ok := d.mem[key]; ok {
		return existing, false, nil
	}
	if row.MainStatus == MainStatusPending {
		var source, total int
		for _, prior := range d.mem {
			if prior.CreatedAt.After(row.CreatedAt.Add(-time.Hour)) && prior.MainStatus != MainStatusSkipped &&
				prior.MainErrorCode != assistantwire.CodeInboxRateLimited {
				total++
				if prior.Source == row.Source {
					source++
				}
			}
		}
		if source >= managerstore.InboxMainHourlyLimit || total >= managerstore.InboxAgentHourlyLimit {
			row.MainStatus, row.MainErrorCode = MainStatusFailed, assistantwire.CodeInboxRateLimited
		}
	}
	d.mem[key] = row
	return row, true, nil
}

// mainReceipt is the ledger row of the main delivery a push asked for, written with the item: running until the
// send answers.
func mainReceipt(n normalized, now time.Time) managerstore.InboxDelivery {
	lease := now.Add(mainLease)
	return managerstore.InboxDelivery{
		RuleID: assistantwire.InboxRuleDeliverToMain, ItemID: n.spec.ID, Version: assistantwire.InboxItemVersion(n.spec.ID, n.spec.Last),
		Source: assistantwire.InboxPushSource + n.spec.Source, AdapterID: n.spec.AdapterID, BatchKey: n.spec.ID,
		State: assistantwire.InboxDeliveryRunning, RunID: n.onceID, Attempts: 1,
		NotBefore: now, LeaseUntil: &lease, StartedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
}

// settled is the receipt once the send answered at.
func settled(r managerstore.InboxDelivery, delivery MainDelivery, unknown bool, at time.Time) managerstore.InboxDelivery {
	r.State, r.Error, r.FinishedAt = assistantwire.InboxDeliveryFailed, delivery.Error, &at
	switch {
	case delivery.Status == MainStatusDelivered:
		r.State, r.OutcomeRef = assistantwire.InboxDeliveryDelivered, "session:"+delivery.MachineID+"/"+delivery.SessionID
	case unknown:
		r.State = assistantwire.InboxDeliveryUncertain
	}
	return r
}

func (d *Domain) recordMainOutcome(ctx context.Context, key string, n normalized, delivery MainDelivery, receipt managerstore.InboxDelivery) {
	updatedAt := d.now().UTC()
	if st := d.store(); st != nil {
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		source, externalID := n.spec.Source, n.spec.ExternalID
		if err := st.UpdateInboxHTTPIngestMain(persistCtx, source, externalID, delivery.Status, delivery.MachineID, delivery.SessionID, delivery.Code, delivery.Error, updatedAt); err != nil {
			d.logf("inbox ingest: update main status %s/%s: %v", source, externalID, err)
		}
		if err := st.SettleInboxDelivery(persistCtx, receipt); err != nil {
			d.logf("inbox ingest: settle the receipt of %s: %v", receipt.ItemID, err)
		}
		return
	}
	d.mu.Lock()
	if row, ok := d.mem[key]; ok {
		row.MainStatus = delivery.Status
		row.MainMachineID = delivery.MachineID
		row.MainSessionID = delivery.SessionID
		row.MainErrorCode = delivery.Code
		row.MainError = delivery.Error
		row.UpdatedAt = updatedAt
		d.mem[key] = row
	}
	d.mu.Unlock()
}

// deliverMain sends the push to the main conversation; unknown says a failed send may still have arrived.
func (d *Domain) deliverMain(ctx context.Context, n normalized) (delivery MainDelivery, unknown bool) {
	if d.deps.Deliverer == nil {
		return MainDelivery{
			Requested: true,
			Status:    MainStatusFailed,
			Code:      CodeNoMainConversation,
			Error:     "no main conversation is configured",
		}, false
	}
	lang := ""
	if d.deps.Language != nil {
		lang = d.deps.Language(ctx)
	}
	text := prompts.RenderExternalInboxMessage(prompts.ExternalInboxMessage{
		Language:   lang,
		ID:         n.onceID,
		ItemID:     n.spec.ID,
		Source:     n.spec.Source,
		ExternalID: n.spec.ExternalID,
		Sender:     n.spec.SenderDetail,
		Title:      n.spec.Title,
		Content:    n.content,
		Timestamp:  n.spec.Timestamp.UTC().Format(time.RFC3339),
		Metadata:   string(n.spec.Metadata),
	})
	target, code, err := d.deps.Deliverer.DeliverMain(ctx, MainMessage{
		ItemID:     n.spec.ID,
		OnceID:     n.onceID,
		Source:     n.spec.Source,
		ExternalID: n.spec.ExternalID,
		Sender:     n.spec.SenderDetail,
		Title:      n.spec.Title,
		Text:       text,
	})
	if err != nil {
		if code == "" {
			code = classifyMainError(err)
		}
		var lost UnknownDelivery
		return MainDelivery{
			Requested: true,
			Status:    MainStatusFailed,
			Code:      code,
			Error:     clipRunes(collapseLine(err.Error()), maxErrMsgRunes),
		}, errors.As(err, &lost)
	}
	return MainDelivery{
		Requested: true,
		Status:    MainStatusDelivered,
		MachineID: target.MachineID,
		SessionID: target.SessionID,
	}, false
}

func classifyMainError(err error) string {
	if errors.Is(err, apierr.ErrOffline) {
		return CodeMainUnavailable
	}
	var re *rpc.Error
	if errors.As(err, &re) && re.Code != "" {
		return re.Code
	}
	return CodeMainDeliveryFailed
}

func deliveryFromRow(row managerstore.InboxHTTPIngest) MainDelivery {
	status := row.MainStatus
	if status == "" {
		if row.DeliverToMain {
			status = MainStatusPending
		} else {
			status = MainStatusSkipped
		}
	}
	return MainDelivery{
		Requested: row.DeliverToMain,
		Status:    status,
		MachineID: row.MainMachineID,
		SessionID: row.MainSessionID,
		Code:      row.MainErrorCode,
		Error:     row.MainError,
	}
}

func normalizeRequest(req Request, now time.Time) (normalized, error) {
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if len(source) == 0 || len(source) > maxSourceLen || !sourcePattern.MatchString(source) {
		return normalized{}, badReq("invalid_source", "source must be 1-64 lowercase ASCII letters, digits, dots, underscores, or hyphens starting with a letter or digit")
	}

	externalID := strings.TrimSpace(req.ExternalID)
	if externalID == "" || utf8.RuneCountInString(externalID) > maxExternalIDLen || hasControlRune(externalID) {
		return normalized{}, badReq("invalid_external_id", "external_id is required, at most 256 characters, without control characters")
	}

	senderDisplay, senderDetail, err := normalizeSender(req.Sender)
	if err != nil {
		return normalized{}, badReq("invalid_sender", err.Error())
	}

	content, err := normalizeContent(req.Content, req.Text)
	if err != nil {
		return normalized{}, err
	}

	explicitTitle, err := normalizeTitle(req.Title, req.Subject)
	if err != nil {
		return normalized{}, err
	}

	ts := now
	if rawTS := strings.TrimSpace(req.Timestamp); rawTS != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, rawTS)
		if parseErr != nil {
			return normalized{}, badReq("invalid_timestamp", "timestamp must be a valid RFC3339 timestamp")
		}
		ts = parsed.UTC()
	}

	meta, safeURL, err := normalizeMetadata(req.Metadata)
	if err != nil {
		return normalized{}, badReq("invalid_metadata", err.Error())
	}
	channel, err := normalizeChannel(req, externalID)
	if err != nil {
		return normalized{}, err
	}
	if safeURL == "" && channel != nil && channel.Conversation != nil {
		safeURL = validHTTPSURL(channel.Conversation.URL)
	}

	title := explicitTitle
	if title == "" {
		title = deriveTitle(content, senderDisplay, source)
	}

	sum := digestOf(source, externalID)
	itemID := "http:" + hex.EncodeToString(sum[:16])
	onceID := "http-inbox-" + hex.EncodeToString(sum[:16])
	last := hex.EncodeToString(sum[:8])

	preview := clipRunes(collapseLine(content), maxPreviewRunes)
	body := clipRunes(content, maxBodyRunes)
	ctxText := buildContext(source, externalID, senderDetail, ts, explicitTitle, content, string(meta))

	n := normalized{
		spec: assistantwire.InboxHTTPItem{
			ID:            itemID,
			Last:          last,
			Source:        source,
			ExternalID:    externalID,
			SenderDisplay: senderDisplay,
			SenderDetail:  senderDetail,
			Title:         title,
			Preview:       preview,
			Body:          body,
			Context:       ctxText,
			URL:           safeURL,
			Metadata:      meta,
			Timestamp:     ts,
			ArrivedAt:     now,
		},
		content:       content,
		onceID:        onceID,
		deliverToMain: req.DeliverToMain,
		explicitTitle: explicitTitle,
		channel:       channel,
	}
	if channel != nil { // the handler let adapter_id through only for a credential that speaks for it
		n.spec.AdapterID, n.spec.ChannelKind, n.spec.Conversation = channel.AdapterID, channel.ChannelKind, channel.Conversation
		n.spec.AddressedTo, n.spec.ClaimedTrust = channel.AddressedTo, req.TrustLevel
	}
	return n, nil
}

func badReq(code, msg string) error {
	return &HTTPError{Status: http.StatusBadRequest, Code: code, Err: errors.New(msg)}
}

func normalizeSender(s Sender) (display, detail string, err error) {
	if s.rawErr != nil {
		return "", "", s.rawErr
	}
	id := collapseLine(s.ID)
	name := collapseLine(s.Name)
	handle := collapseLine(s.Handle)
	for _, field := range []string{id, name, handle} {
		if utf8.RuneCountInString(field) > maxSenderField || hasControlRune(field) {
			return "", "", errors.New("sender fields must be at most 160 characters without control characters")
		}
	}
	switch {
	case name != "":
		display = name
	case handle != "":
		display = handle
	case id != "":
		display = id
	default:
		return "", "", errors.New("sender is required")
	}
	switch {
	case name != "" && handle != "" && handle != name:
		detail = fmt.Sprintf("%s (%s)", name, handle)
	case name != "" && id != "" && id != name:
		detail = fmt.Sprintf("%s (%s)", name, id)
	default:
		detail = display
	}
	return display, detail, nil
}

func normalizeContent(content, text string) (string, error) {
	c := normalizeBody(content)
	t := normalizeBody(text)
	if c != "" && t != "" && c != t {
		return "", badReq("conflicting_fields", "content and text cannot hold different values")
	}
	body := c
	if body == "" {
		body = t
	}
	if body == "" {
		return "", badReq("invalid_content", "content (or text) is required")
	}
	if strings.ContainsRune(body, 0) {
		return "", badReq("invalid_content", "content must not contain NUL bytes")
	}
	if utf8.RuneCountInString(body) > maxContentLen {
		return "", badReq("invalid_content", fmt.Sprintf("content must be at most %d characters", maxContentLen))
	}
	return body, nil
}

func normalizeTitle(title, subject string) (string, error) {
	t := collapseLine(title)
	s := collapseLine(subject)
	if t != "" && s != "" && t != s {
		return "", badReq("conflicting_fields", "title and subject cannot hold different values")
	}
	out := t
	if out == "" {
		out = s
	}
	if utf8.RuneCountInString(out) > maxTitleLen {
		return "", badReq("invalid_title", fmt.Sprintf("title must be at most %d characters", maxTitleLen))
	}
	if hasControlRune(out) {
		return "", badReq("invalid_title", "title must not contain control characters")
	}
	return out, nil
}

func normalizeMetadata(raw json.RawMessage) (json.RawMessage, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, "", nil
	}
	if trimmed[0] != '{' {
		return nil, "", errors.New("metadata must be a JSON object")
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, "", errors.New("metadata must be a valid JSON object")
	}
	// The reply reader matches struct fields case-insensitively. Only a
	// validated adapter can supply the routing object it consumes.
	for key := range obj {
		if strings.EqualFold(key, "channel") {
			return nil, "", errors.New("metadata.channel is reserved for the channel fields")
		}
	}
	if containsNUL(obj) {
		return nil, "", errors.New("metadata must not contain NUL bytes")
	}
	if len(obj) == 0 {
		return nil, "", nil
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, trimmed); err != nil {
		return nil, "", errors.New("metadata must be valid JSON")
	}
	if compacted.Len() > maxMetadataBytes {
		return nil, "", fmt.Errorf("metadata must be at most %d bytes", maxMetadataBytes)
	}
	safeURL := ""
	if rawURL, ok := obj["url"].(string); ok {
		safeURL = validHTTPSURL(rawURL)
	}
	return json.RawMessage(compacted.Bytes()), safeURL, nil
}

func containsNUL(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.ContainsRune(x, 0)
	case []any:
		for _, item := range x {
			if containsNUL(item) {
				return true
			}
		}
	case map[string]any:
		for k, val := range x {
			if strings.ContainsRune(k, 0) || containsNUL(val) {
				return true
			}
		}
	}
	return false
}

func validHTTPSURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > maxURLLen || hasControlRune(s) || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}

func deriveTitle(content, sender, source string) string {
	for _, line := range strings.Split(content, "\n") {
		if cleaned := collapseLine(line); cleaned != "" {
			return clipRunes(cleaned, fallbackTitleMax)
		}
	}
	if sender != "" {
		return clipRunes(sender+" · "+source, fallbackTitleMax)
	}
	return clipRunes(source, fallbackTitleMax)
}

func buildContext(source, externalID, sender string, ts time.Time, explicitTitle, content, meta string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Source: %s\nExternal ID: %s\nSender: %s\nTimestamp: %s\n", source, externalID, sender, ts.UTC().Format(time.RFC3339))
	if explicitTitle != "" {
		fmt.Fprintf(&b, "Title: %s\n", explicitTitle)
	}
	b.WriteByte('\n')
	b.WriteString(content)
	if meta != "" {
		b.WriteString("\n\nMetadata: ")
		b.WriteString(meta)
	}
	return clipRunes(b.String(), maxContextRunes)
}

func normalizeBody(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func collapseLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cc, r) {
			return true
		}
	}
	return false
}

func clipRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}
