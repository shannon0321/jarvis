package agyruntime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type pendingInteraction struct {
	card    proto.Interaction
	cancel  context.CancelFunc
	settled atomic.Bool
}

func interactionID(conversation, call string) string {
	return conversation + "-" + call
}

type decision uint8

const (
	askOwner decision = iota
	allowAction
	refuseAction
)

// permissionPolicy decides what Persona answers without the owner: bypass
// allows every action; plan allows only reading inside the workspace and
// refuses every action that changes files, runs commands or opens pages.
func permissionPolicy(s row, readOnly bool, call acp.ToolCallRef) decision {
	if readOnly {
		switch {
		case call.Name == "run_command" || call.Name == "write_file" || call.Name == "edit_file":
			return refuseAction
		case call.Kind == "edit" || call.Kind == "delete" || call.Kind == "move" || call.Kind == "execute":
			return refuseAction
		case (call.Kind == "read" || call.Kind == "search" || call.Kind == "think") && insideWorkspace(s.Cwd, call):
			return allowAction
		}
		return askOwner
	}
	if s.PermissionMode == proto.ModeBypass {
		return allowAction
	}
	// Persona's own tools run unasked, as on every start of every CLI: the assistant's all (the manager asks where one
	// acts for the owner), an Agent's own (assistantwire.AgentOwnTools).
	if tool, ok := compat.PersonaTool(call.Name); ok && (s.Assistant || slices.Contains(assistantwire.AgentOwnTools, tool)) {
		return allowAction
	}
	return askOwner
}

func insideWorkspace(cwd string, call acp.ToolCallRef) bool {
	var paths []string
	var locations []struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(call.Locations, &locations)
	for _, location := range locations {
		paths = append(paths, location.Path)
	}
	var input struct {
		Path          string `json:"Path"`
		AbsolutePath  string `json:"AbsolutePath"`
		DirectoryPath string `json:"DirectoryPath"`
		SearchPath    string `json:"SearchPath"`
	}
	_ = json.Unmarshal(call.RawInput, &input)
	paths = slices.DeleteFunc(append(paths, input.Path, input.AbsolutePath, input.DirectoryPath, input.SearchPath), func(p string) bool { return p == "" })
	if cwd == "" || len(paths) == 0 {
		return false
	}
	// The CLI names files by their real paths, so both sides resolve links:
	// a workspace under a linked home matches, a link out of it does not.
	root := realPath(cwd)
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		rel, err := filepath.Rel(root, realPath(path))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
	}
	return true
}

// realPath resolves the links in path's longest existing prefix, so a file
// about to be created resolves through its directory.
func realPath(path string) string {
	path = filepath.Clean(path)
	var rest []string
	for p := path; ; {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			slices.Reverse(rest)
			return filepath.Join(append([]string{real}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		rest = append(rest, filepath.Base(p))
		p = parent
	}
}

func optionOf(options []acp.PermissionOption, kinds ...string) string {
	for _, kind := range kinds {
		for _, option := range options {
			if option.Kind == kind {
				return option.OptionID
			}
		}
	}
	return ""
}

func choose(option string) acp.RequestPermissionResponse {
	if option == "" {
		return acp.Cancelled()
	}
	return acp.Selected(option)
}

// permission answers an approval the CLI asks for: by policy, or with the
// owner's resolution of a Persona card.
func (r *Runtime) permission(ctx context.Context, n *native, raw json.RawMessage) (any, error) {
	var req acp.RequestPermissionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		r.reportUnhandled(n.id, []UnhandledEvent{{Event: acp.MethodRequestPermission, Reason: "malformed_request"}})
		return acp.Cancelled(), nil
	}
	allow, refuse := optionOf(req.Options, acp.AllowOnce, acp.AllowAlways), optionOf(req.Options, acp.RejectOnce, acp.RejectAlways)
	r.mu.Lock()
	s := r.sessions[n.id]
	r.mu.Unlock()
	// A plan session refuses changes on any server, also one it kept for
	// background work after entering plan mode.
	switch permissionPolicy(s, n.profile.ReadOnly || s.PermissionMode == proto.ModePlan, req.ToolCall) {
	case allowAction:
		return choose(allow), nil
	case refuseAction:
		return choose(refuse), nil
	}
	card := proto.Interaction{
		ID: interactionID(n.conversation, req.ToolCall.ToolCallID), SessionID: s.SessionID, SessionTitle: s.Title,
		Cwd: s.Cwd, Agent: "agy", ToolUseID: interactionID(n.conversation, req.ToolCall.ToolCallID), CreatedAt: time.Now().UTC(),
		Kind: proto.IxPermission, ToolName: "permission", ToolInput: req.ToolCall.RawInput, Reason: req.ToolCall.Title,
	}
	if req.ToolCall.Name == "run_command" {
		var input struct {
			Command string `json:"CommandLine"`
		}
		_ = json.Unmarshal(req.ToolCall.RawInput, &input)
		card.ToolName, card.Reason = "run_command", ""
		card.ToolInput, _ = json.Marshal(map[string]string{"command": input.Command})
	}
	answer, ok := r.ask(ctx, n.id, card)
	if ok && answer.Allow != nil && *answer.Allow {
		return choose(allow), nil
	}
	return choose(refuse), nil
}

// elicit answers a form the CLI asks the owner to fill in, such as the
// agent's multiple-choice questions.
func (r *Runtime) elicit(ctx context.Context, n *native, raw json.RawMessage) (any, error) {
	var req acp.ElicitationRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		r.reportUnhandled(n.id, []UnhandledEvent{{Event: acp.MethodElicitationCreate, Reason: "malformed_request"}})
		return acp.ElicitationResponse{Action: acp.ElicitDecline}, nil
	}
	fields := formFields(req.RequestedSchema)
	if req.Mode != "" && req.Mode != "form" || len(fields) == 0 {
		return acp.ElicitationResponse{Action: acp.ElicitDecline}, nil
	}
	r.mu.Lock()
	s := r.sessions[n.id]
	r.elicitations++
	call := cmp.Or(req.ToolCallID, fmt.Sprintf("form-%d", r.elicitations))
	r.mu.Unlock()
	card := proto.Interaction{
		ID: interactionID(n.conversation, call), SessionID: s.SessionID, SessionTitle: s.Title, Cwd: s.Cwd, Agent: "agy",
		ToolUseID: interactionID(n.conversation, call), CreatedAt: time.Now().UTC(),
		Kind: proto.IxQuestion, ToolName: "ask_question", CanCancel: true,
	}
	for _, field := range fields {
		card.Questions = append(card.Questions, field.question)
	}
	answer, ok := r.ask(ctx, n.id, card)
	if !ok {
		return acp.ElicitationResponse{Action: acp.ElicitCancel}, nil
	}
	if answer.Cancel || answer.Dismiss {
		if answer.Message == "" || answer.Reason == proto.DismissedInChat {
			return acp.ElicitationResponse{Action: acp.ElicitCancel}, nil
		}
		// The model reads only responses, so a closing explanation
		// (such as "ask me later") is its answer to the first question.
		first := fields[0]
		key := cmp.Or(first.other, first.key)
		return acp.ElicitationResponse{Action: acp.ElicitAccept, Content: map[string]any{key: answer.Message}}, nil
	}
	content := map[string]any{}
	for _, field := range fields {
		field.answer(answer.Answers[field.question.Question], content)
	}
	return acp.ElicitationResponse{Action: acp.ElicitAccept, Content: content}, nil
}

// formField is one question of a form: its field, its choices and the
// optional free-form field the CLI pairs with it.
type formField struct {
	key      string
	other    string
	kind     string
	multi    bool
	choices  []acp.FormChoice
	question proto.Question
}

func formFields(schema acp.FormSchema) []formField {
	keys := schema.Order
	if len(keys) == 0 {
		for key := range schema.Properties {
			keys = append(keys, key)
		}
		sort.Strings(keys)
	}
	var fields []formField
	for _, key := range keys {
		prop, ok := schema.Properties[key]
		if !ok {
			continue
		}
		if base, isOther := strings.CutSuffix(key, "_other"); isOther {
			if _, paired := schema.Properties[base]; paired {
				continue
			}
		}
		field := formField{key: key, kind: prop.Type, multi: prop.Type == "array", choices: prop.Choices()}
		if _, paired := schema.Properties[key+"_other"]; paired {
			field.other = key + "_other"
		}
		field.question = proto.Question{Question: cmp.Or(prop.Title, prop.Description, key), MultiSelect: field.multi}
		if prop.Type == "boolean" {
			field.choices = []acp.FormChoice{{Const: "true", Title: "Yes"}, {Const: "false", Title: "No"}}
		}
		for _, choice := range field.choices {
			label, recommended := optionLabel(cmp.Or(choice.Title, choice.Const))
			field.question.Options = append(field.question.Options, proto.QuestionOption{Label: label})
			if recommended {
				field.question.Recommend = label
			}
		}
		fields = append(fields, field)
	}
	return fields
}

// answer writes the owner's selection as the field's values. A selection
// that matches no choice goes to the free-form field when there is one.
func (f formField) answer(selection string, content map[string]any) {
	selection = strings.TrimSpace(selection)
	if selection == "" {
		return
	}
	byLabel := make(map[string]string, len(f.choices))
	for _, choice := range f.choices {
		label, _ := optionLabel(cmp.Or(choice.Title, choice.Const))
		byLabel[label] = choice.Const
	}
	if len(f.choices) == 0 {
		content[f.key] = selection
		return
	}
	if value, ok := byLabel[selection]; ok {
		f.set(content, []string{value})
		return
	}
	if values := splitChoices(selection, byLabel); f.multi && values != nil {
		f.set(content, values)
		return
	}
	if f.other != "" {
		content[f.other] = selection
	}
}

// splitChoices reads a comma-joined selection as choice labels, taking the
// longest label at each position so a label may contain commas. It returns
// nil when any part is not a choice.
func splitChoices(selection string, byLabel map[string]string) []string {
	parts := strings.Split(selection, ",")
	var values []string
	for i := 0; i < len(parts); {
		matched := false
		for j := len(parts); j > i; j-- {
			if value, ok := byLabel[strings.TrimSpace(strings.Join(parts[i:j], ","))]; ok {
				values, i, matched = append(values, value), j, true
				break
			}
		}
		if !matched {
			return nil
		}
	}
	return values
}

func (f formField) set(content map[string]any, values []string) {
	switch {
	case f.multi:
		content[f.key] = values
	case f.kind == "boolean":
		content[f.key] = values[0] == "true"
	default:
		content[f.key] = values[0]
	}
}

// ask puts a card in front of the owner and waits for its resolution, until
// the CLI withdraws it, the turn ends or the hook timeout passes.
func (r *Runtime) ask(ctx context.Context, session string, card proto.Interaction) (proto.Resolution, bool) {
	wait, cancel := context.WithTimeout(ctx, nodeclient.HookTimeout)
	defer cancel()
	pending := &pendingInteraction{card: card, cancel: cancel}
	r.mu.Lock()
	r.cards[card.ID] = pending
	r.blockLocked(session)
	r.mu.Unlock()
	r.publish()
	defer func() {
		r.mu.Lock()
		if r.cards[card.ID] == pending {
			delete(r.cards, card.ID)
		}
		r.blockLocked(session)
		r.mu.Unlock()
		r.publish()
	}()
	var answer proto.Resolution
	if err := r.requestInteraction(wait, card, &answer); err != nil {
		if wait.Err() == nil {
			r.cfg.Logf("agy: could not obtain interaction resolution: %v", err)
		}
		return proto.Resolution{Cancel: true}, false
	}
	pending.settled.Store(true)
	return answer, true
}

// blockLocked shows a running session as blocked while a card waits.
func (r *Runtime) blockLocked(session string) {
	current := r.sessions[session]
	if !running(current) {
		return
	}
	status := proto.StatusWorking
	if r.hasPendingInteractionLocked(session) {
		status = proto.StatusBlocked
	}
	if current.Status != status {
		current.Status = status
		r.sessions[session] = current
	}
}

func (r *Runtime) requestInteraction(ctx context.Context, card proto.Interaction, answer *proto.Resolution) error {
	for {
		err := r.peer.Call(ctx, "interaction.create", map[string]any{"interaction": card}, answer)
		var failure *rpc.Error
		if !errors.As(err, &failure) || failure.Code != "node_gone" {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (r *Runtime) hasPendingInteractionLocked(session string) bool {
	for _, pending := range r.cards {
		if pending.card.SessionID == session && !pending.settled.Load() {
			return true
		}
	}
	return false
}

// closeInteractions withdraws every card of a session; the CLI receives a
// cancellation for each.
func (r *Runtime) closeInteractions(session string) {
	r.withdraw(session, func(proto.Interaction) bool { return true })
}

// closeTurnInteractions withdraws the cards a finished turn left open.
func (r *Runtime) closeTurnInteractions(session string) { r.closeInteractions(session) }

// cancelQuestions releases open questions before the next input reaches the conversation.
func (r *Runtime) cancelQuestions(session string) {
	r.withdraw(session, func(card proto.Interaction) bool { return card.Kind == proto.IxQuestion })
}

func (r *Runtime) withdraw(session string, match func(proto.Interaction) bool) {
	r.mu.Lock()
	cancels := r.cardCancelsLocked(session, match)
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// cardCancelsLocked are the cancels of session's open cards that match. r.mu is held.
func (r *Runtime) cardCancelsLocked(session string, match func(proto.Interaction) bool) []context.CancelFunc {
	var cancels []context.CancelFunc
	for _, pending := range r.cards {
		if pending.card.SessionID == session && match(pending.card) {
			cancels = append(cancels, pending.cancel)
		}
	}
	return cancels
}

func optionLabel(raw string) (string, bool) {
	label, prefix := strings.CutPrefix(strings.TrimSpace(raw), "(Recommended)")
	label, suffix := strings.CutSuffix(strings.TrimSpace(label), "(Recommended)")
	return strings.TrimSpace(label), prefix || suffix
}
