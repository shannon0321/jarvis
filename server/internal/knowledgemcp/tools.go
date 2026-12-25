// Package knowledgemcp implements the common tool contract for Persona, HTTP and stdio.
package knowledgemcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/mcptrace"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type Server struct {
	engine *knowledge.Engine
	source string
	logf   func(string, ...any)
	owner  Owner // nil: this caller writes no rules
}

// Owner proves what the owner said, for the rules that only their word sets (knowledge/rules.go).
type Owner interface {
	// Proof is the line of evidence for quote: an answered card (odc_…) or the owner's own words.
	Proof(ctx context.Context, quote string) (string, error)
	// AboutMe is searched, with the pages, for what a replaced rule said.
	AboutMe(ctx context.Context) string
	// Changed tells the owner what a write did to their rules.
	Changed(ctx context.Context, change knowledge.RuleChange)
	// Remembered tells the owner what a non-rule write recorded in the knowledge store.
	Remembered(ctx context.Context, change knowledge.MemoryChange)
}

// Owned lets the caller write the owner's rules, each proved by o: the main conversation's session.
func (s *Server) Owned(o Owner) *Server {
	s.owner = o
	return s
}

func New(engine *knowledge.Engine, transport, caller string) *Server {
	// Only a fingerprint of the host-supplied identity enters Git.
	sum := sha256.Sum256([]byte(caller))
	return &Server{engine: engine, source: fmt.Sprintf("%s/%x", transport, sum[:8]), logf: log.Printf}
}

var (
	errInvalidToolArguments = errors.New("invalid tool arguments")
	errSearchLimit          = errors.New("limit must be between 1 and 20")
	errRuleNotOwner         = errors.New("rules are the owner's: only the main conversation records one, with their words, and Settings ends one; report what you found to your supervisor instead")
	errRuleQuote            = errors.New("a rule needs quote: the owner's own words, verbatim, or the odc_ id of a card they answered")
)

// ruleArgs are the arguments that write a standing rule; any of them makes the call one that writes rules.
type ruleArgs struct {
	Rule      string `json:"rule"`
	AppliesTo string `json:"applies_to"`
	Until     string `json:"until"`
	Quote     string `json:"quote"`
	Replaces  string `json:"replaces"`
}

// ruleWrite is the rule a proves to be the owner's; nil when a writes none.
func (s *Server) ruleWrite(ctx context.Context, a ruleArgs) (*knowledge.RuleWrite, error) {
	if a == (ruleArgs{}) {
		return nil, nil
	}
	if s.owner == nil {
		return nil, errRuleNotOwner
	}
	if strings.TrimSpace(a.Quote) == "" {
		return nil, errRuleQuote
	}
	proof, err := s.owner.Proof(ctx, a.Quote)
	if err != nil {
		return nil, err
	}
	return &knowledge.RuleWrite{Rule: a.Rule, AppliesTo: a.AppliesTo, Until: a.Until, Replaces: a.Replaces, Proof: proof,
		AboutMe: s.owner.AboutMe(ctx)}, nil
}

// told passes a written rule or memory change on to the owner.
func (s *Server) told(ctx context.Context, result knowledge.ChangeResult) {
	if s.owner == nil || result.Commit == "" {
		return
	}
	if result.Rule != nil {
		s.owner.Changed(context.WithoutCancel(ctx), *result.Rule)
		return
	}
	if result.Memory != nil {
		s.owner.Remembered(context.WithoutCancel(ctx), *result.Memory)
	}
}

func decode[T any](data json.RawMessage) (T, error) {
	var v T
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&v); err != nil {
		return v, fmt.Errorf("%w: %w", errInvalidToolArguments, err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return v, fmt.Errorf("%w: more than one value", errInvalidToolArguments)
	}
	return v, nil
}

type edit struct {
	Old, New, Section, Append, Text *string
}

func (e edit) change() (knowledge.BodyEdit, error) {
	switch {
	case e.Old != nil && *e.Old != "" && e.New != nil && e.Section == nil && e.Append == nil && e.Text == nil:
		return knowledge.BodyEdit{Replace: *e.Old, With: *e.New}, nil
	case e.Old == nil && e.New == nil && e.Section != nil && *e.Section != "" && e.Append != nil && e.Text == nil && strings.TrimSpace(*e.Append) != "":
		return knowledge.BodyEdit{AddSection: *e.Section, Body: *e.Append}, nil
	case e.Old == nil && e.New == nil && e.Text != nil:
		if e.Section != nil && *e.Section != "" && e.Append == nil {
			if strings.TrimSpace(*e.Text) == "" {
				return knowledge.BodyEdit{DeleteSection: *e.Section}, nil
			}
			return knowledge.BodyEdit{SetSection: *e.Section, Body: *e.Text}, nil
		}
		if e.Append != nil && *e.Append != "" && e.Section == nil && strings.TrimSpace(*e.Text) != "" {
			return knowledge.BodyEdit{AddSection: *e.Append, Body: *e.Text}, nil
		}
	}
	return knowledge.BodyEdit{}, errors.New("use exactly one edit pair: old/new, section/text, section/append or append/text")
}

// Call runs one knowledge tool and records its lock timings and outcome.
func (s *Server) Call(ctx context.Context, name string, args json.RawMessage) (any, error) {
	id := ""
	if !mcptrace.Traced(ctx) {
		id = rand.Text()
	}
	ctx, done := mcptrace.Start(ctx, s.logf, "knowledge", name, id)
	mcptrace.LockWait(ctx, 0) // locks are measured below this call, also when a read takes none
	result, err := s.dispatch(ctx, name, args)
	outcome := mcptrace.Outcome(ctx, err)
	if errors.Is(err, knowledge.ErrBusy) {
		outcome = "busy"
	}
	done(outcome)
	return result, err
}

func (s *Server) dispatch(ctx context.Context, name string, args json.RawMessage) (any, error) {
	switch name {
	case "knowledge_search":
		a, err := decode[struct {
			Query string
			Limit *int
		}](args)
		if err != nil {
			return nil, err
		}
		limit := 5
		if a.Limit != nil {
			limit = *a.Limit
		}
		if limit < 1 || limit > 20 {
			return nil, errSearchLimit
		}
		res, err := s.engine.Search(ctx, a.Query, knowledge.SearchOptions{Top: limit})
		return res.Results, err
	case "knowledge_read":
		a, err := decode[struct{ Ref, Section, Cursor string }](args)
		if err != nil {
			return nil, err
		}
		// Ref accepts a repo-relative path, an entity ID shorthand (e.g. runbook:foo), or a versioned ref.
		doc, err := s.engine.Document(ctx, a.Ref, a.Section)
		if err != nil {
			return nil, err
		}
		text := []rune(doc.Text)
		key := doc.Ref + "\x00" + a.Section
		start := 0
		if a.Cursor != "" {
			at, err := resume(key, a.Cursor)
			if start, _ = strconv.Atoi(at); err != nil || start < 1 || start > len(text) {
				return nil, errCursor
			}
		}
		end := min(start+4000, len(text))
		doc.Text = string(text[start:end])
		if end < len(text) {
			doc.Cursor = cursor(key, strconv.Itoa(end))
		}
		if start > 0 {
			doc.Check, doc.Outline, doc.Summary = "", "", ""
		}
		return doc, nil
	case "knowledge_scan":
		a, err := decode[struct{ Match, Kind, Cursor string }](args)
		if err != nil {
			return nil, err
		}
		key := a.Match + "\x00" + a.Kind
		var after knowledge.Match
		if a.Cursor != "" {
			at, err := resume(key, a.Cursor)
			line, name, _ := strings.Cut(at, ":")
			if after.Line, _ = strconv.Atoi(line); err != nil {
				return nil, err
			}
			after.Path = name
		}
		rows, err := s.engine.Scan(ctx, a.Match, a.Kind, after, 51)
		if err != nil {
			return nil, err
		}
		page := map[string]any{"matches": rows[:min(len(rows), 50)]}
		if len(rows) > 50 {
			page["cursor"] = cursor(key, fmt.Sprintf("%d:%s", rows[49].Line, rows[49].Path))
		}
		return page, nil
	// A write is checked in full before it commits, so a preview of it tells nothing more. The tools
	// no longer offer one; a session that was given the older declaration may still ask for it.
	case "knowledge_patch":
		a, err := decode[struct {
			Ref, Summary, Dispute string
			Edits                 []edit
			Verify, Topics        []string
			Preview               bool
			ruleArgs
		}](args)
		if err != nil {
			return nil, err
		}
		patch := knowledge.PagePatch{Summary: a.Summary, Topics: a.Topics, Verify: a.Verify, Dispute: a.Dispute, Preview: a.Preview}
		for _, entry := range a.Edits {
			change, err := entry.change()
			if err != nil {
				return nil, err
			}
			patch.Edits = append(patch.Edits, change)
		}
		if patch.Rule, err = s.ruleWrite(ctx, a.ruleArgs); err != nil {
			return nil, err
		}
		result, err := s.engine.Patch(ctx, a.Ref, patch, s.source)
		s.told(ctx, result)
		return result, err
	case "knowledge_create":
		a, err := decode[struct {
			knowledge.Article
			ruleArgs
		}](args)
		if err != nil {
			return nil, err
		}
		if a.Article.Rule, err = s.ruleWrite(ctx, a.ruleArgs); err != nil {
			return nil, err
		}
		result, err := s.engine.Create(ctx, a.Article, s.source)
		s.told(ctx, result)
		return result, err
	default:
		return nil, errors.New("unknown knowledge tool")
	}
}

var errCursor = errors.New("the cursor belongs to another call or an older revision: repeat the call without it")

// A cursor is where a result goes on, bound to the call it came from.
func cursor(key, at string) string {
	digest := sha256.Sum256([]byte(key + "\x00" + at))
	return fmt.Sprintf("%x.%s", digest[:8], at)
}

func resume(key, token string) (string, error) {
	_, at, _ := strings.Cut(token, ".")
	if token != cursor(key, at) {
		return "", errCursor
	}
	return at, nil
}

// modelView is a result as a model gets it: what selects its next call and what says how far to
// trust a page. What it asked, and what only the command line can use, stays out.
func modelView(result any) any {
	switch v := result.(type) {
	case knowledge.Results:
		v.Query, v.Focus, v.NextQueries = "", knowledge.Focus{}, nil
		if len(v.RelatedEntities) == 0 {
			v.RelatedEntities = nil
		}
		seen := map[string]bool{}
		trim := func(h knowledge.Hit) knowledge.Hit {
			h.Rank, h.LineStart, h.LineEnd, h.MatchType, h.Role, h.Source = 0, 0, 0, "", "", nil
			if seen[h.Path] {
				h.Summary = "" // the page's other section has it
			}
			seen[h.Path] = true
			return h
		}
		if v.TopHit != nil {
			top := trim(*v.TopHit)
			v.TopHit = &top
		}
		v.RelatedHits = slices.Clone(v.RelatedHits)
		for i, h := range v.RelatedHits {
			v.RelatedHits[i] = trim(h)
		}
		return v
	case knowledge.ChangeResult:
		// The ref names the page once there is one; the rest is generated. Questions that found it need no reply.
		v.Paths = slices.DeleteFunc(slices.Clone(v.Paths), func(name string) bool {
			return v.Ref != "" || !strings.HasPrefix(name, "knowledge/")
		})
		if len(v.Paths) == 0 {
			v.Paths = nil
		}
		var missed []knowledge.RecallResult
		for _, question := range v.Recall {
			if !question.Matched {
				missed = append(missed, question)
			}
		}
		v.Recall = missed
		return v
	}
	return result
}

// Text includes the retained commit when publication fails.
func (s *Server) Text(ctx context.Context, name string, args json.RawMessage) (string, bool) {
	v, err := s.Call(ctx, name, args)
	return FormatResult(v, err)
}

// FormatResult formats a Call return value for a model caller, keeping a retained commit on publish error.
func FormatResult(v any, err error) (string, bool) {
	return resultText(v, err)
}

func resultText(v any, err error) (string, bool) {
	if err != nil {
		change, ok := v.(knowledge.ChangeResult)
		if !ok || change.Commit == "" && len(change.Recall) == 0 {
			return err.Error(), true
		}
		v = map[string]any{"error": err.Error(), "change": modelView(change)}
	}
	var b strings.Builder
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false) // Markdown has to come back as it was read, to be matched by an edit
	if encoder.Encode(modelView(v)) != nil {
		return "could not encode knowledge result", true
	}
	return strings.TrimSuffix(b.String(), "\n"), err != nil
}

func tools() []map[string]any {
	var tools []map[string]any
	for _, name := range prompts.KnowledgeTools {
		t := prompts.Tool(name)
		tools = append(tools, map[string]any{"name": name, "description": t.Description, "inputSchema": t.InputSchema})
	}
	return tools
}
