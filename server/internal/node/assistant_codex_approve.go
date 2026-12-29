package node

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// serve answers a request from the app-server. Approvals may wait for the phone, so each runs on its own.
func (c *codexConn) serve(m codexMessage) {
	ctx, cancel := context.WithCancel(context.Background())
	key := string(m.ID)
	c.mu.Lock()
	c.asks[key] = cancel
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.asks, key)
		c.mu.Unlock()
		cancel()
	}()
	result, err := c.decide(ctx, m.Method, m.Params)
	if err != nil {
		c.replyError(m.ID, -32601, err.Error())
		return
	}
	c.reply(m.ID, result)
}

// decide works out the answer to one app-server request.
func (c *codexConn) decide(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	n, p := c.p.ownerOr(c.n), c.p
	ctx = context.WithValue(ctx, codexApprovalOwner{}, c)
	var r codex.CardRequest
	_ = json.Unmarshal(raw, &r)
	mode, _ := n.modesOf(p.id)
	cwd := firstNonEmpty(r.Cwd, p.cwd) // where the request runs: what the gate and the memory checks go by
	// The card is the conversation's: placed in its directory, where it started, not a subfolder the request runs in
	// (identity.CardCwd, #2368).
	ix := proto.Interaction{
		ID: appserver.ApprovalID(p.id, method, r.ItemID, r.ApprovalID, r.ServerName), SessionID: p.id, Cwd: identity.CardCwd(p.cwd, cwd),
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(nodeclient.HookTimeout).UTC(), ToolUseID: r.ItemID,
		SessionTitle: n.assistantTitle(p.id, firstNonEmpty(p.cwd, r.Cwd)),
	}
	switch method {
	case "item/commandExecution/requestApproval":
		command := r.Command
		r.PopulateCard(method, &ix, nil)
		hooked, why := c.toolHooks(ctx, ix, cwd, "Bash", "exec_command", map[string]any{"command": command})
		if hooked == hookDenied {
			c.tellModel(why)
			return map[string]any{"decision": "decline"}, nil
		}
		gateCard := ix
		gateCard.Kind = ""
		decision, reason, err := n.larkCheck(ctx, p.id, cwd, command, gateCard)
		if err != nil {
			return map[string]any{"decision": "cancel"}, nil
		}
		switch decision {
		case "allow":
			return map[string]any{"decision": "accept"}, nil
		case "deny":
			c.tellModel(reason)
			return map[string]any{"decision": "decline"}, nil
		}
		command = unwrapShell(command) // display and ordinary permission keys only, after the shared gate
		if hooked == hookAllowed || mode == proto.ModeBypass || readsOnlyMemory(command, cwd, c.memDir) {
			return map[string]any{"decision": "accept"}, nil // Claude reads its auto-memory unasked too
		}
		ix.Summary = withReason(command, r.Reason)
		ix.AlwaysKeys = []string{"codex-command:" + command} // keep the legacy command scope
		// The hub remembers Always; accepting once keeps the next request revocable.
		return c.askPhone(ctx, ix, "accept", "accept", "decline"), nil

	case "item/fileChange/requestApproval":
		c.mu.Lock()
		paths := c.files[r.ItemID]
		c.mu.Unlock()
		file := r.GrantRoot
		if len(paths) > 0 {
			file = paths[0]
		}
		hooked, why := c.toolHooks(ctx, ix, cwd, "Edit", "apply_patch", map[string]any{"file_path": file, "paths": paths})
		if hooked == hookDenied {
			c.tellModel(why)
			return map[string]any{"decision": "decline"}, nil
		}
		// Writing its memory is unasked, like Claude's auto-memory (not in plan mode, which writes nothing).
		if hooked == hookAllowed || mode == proto.ModeBypass || mode == "acceptEdits" || (mode != "plan" && r.GrantRoot == "" && allUnder(paths, cwd, c.memDir)) {
			return map[string]any{"decision": "accept"}, nil
		}
		r.PopulateCard(method, &ix, paths)
		ix.Summary = withReason(strings.Join(paths, "\n"), r.Reason)
		if ix.Summary == "" {
			ix.Summary = "修改文件"
		}
		for _, p := range paths {
			ix.AlwaysKeys = append(ix.AlwaysKeys, "codex-edit:"+p)
		}
		if r.GrantRoot != "" {
			ix.AlwaysKeys = append(ix.AlwaysKeys, "codex-root:"+r.GrantRoot)
		}
		return c.askPhone(ctx, ix, "accept", "accept", "decline"), nil

	case "mcpServer/elicitation/request":
		if r.Meta.Kind != "mcp_tool_call" {
			if !r.ElicitationCard(&ix) {
				return map[string]any{"action": "decline", "content": nil, "_meta": nil}, nil
			}
			res, _, err := c.askCard(ctx, ix)
			return codex.ElicitationReply(ix.Elicitation, res, err), nil
		}
		accept := map[string]any{"action": "accept", "content": map[string]any{}, "_meta": nil}
		decline := map[string]any{"action": "decline", "content": nil, "_meta": nil}
		// The server alone names a call Codex has not told of: of Persona's, the manager judges it (ManagerJudges).
		tool, hooked, why := c.mcpCallTool(r), "", ""
		name := "mcp__" + r.ServerName
		if tool != "" {
			name += "__" + tool
		}
		if tool != "" || !compat.IsMCPServer(r.ServerName) || !n.managerMCPHooks.Load() {
			hooked, why = c.toolHooks(ctx, ix, cwd, name, name, r.Meta.ToolParams)
		}
		if hooked == hookDenied {
			c.tellModel(why)
			return decline, nil
		}
		// Persona's own tools run unasked; the hub asks before the ones that act for the user (phone writes).
		if hooked == hookAllowed || compat.IsMCPServer(r.ServerName) || mode == proto.ModeBypass {
			return accept, nil
		}
		r.PopulateCard(method, &ix, nil)
		res, ok, err := c.askCard(ctx, ix)
		if err != nil || !ok || res.Allow == nil || !*res.Allow {
			if ok && res.Message != "" {
				c.tellModel(res.Message)
			}
			return decline, nil
		}
		return accept, nil

	case "item/permissions/requestApproval":
		deny := map[string]any{"permissions": map[string]any{}, "scope": "turn"}
		granted := r.PermissionGrant()
		if mode != proto.ModeBypass {
			r.PopulateCard(method, &ix, nil)
			b, _ := json.Marshal(granted)
			ix.Summary = withReason("Codex 要更多权限："+string(b), r.Reason)
			ix.AlwaysKeys = []string{"codex-permissions:" + string(b)}
			res, ok, err := c.askCard(ctx, ix)
			if err != nil || !ok || res.Allow == nil || !*res.Allow {
				return deny, nil
			}
			// The hub remembers Always; a runtime session grant would bypass a later revocation.
		}
		return map[string]any{"permissions": granted, "scope": "turn"}, nil

	case "item/tool/requestUserInput":
		if mode == proto.ModeBypass {
			if reply, ok := r.MCPApproval(method); ok {
				return reply, nil
			}
		}
		c.mu.Lock()
		call := c.mcpCalls[r.ItemID]
		c.mu.Unlock()
		if reply, ok := codex.ManagerToolApproval(call.server, call.tool, method, r); ok {
			return reply, nil
		}
		if !r.ValidQuestions() {
			return r.QuestionReply(proto.Resolution{}), nil
		}
		ix.Agent = "codex"
		r.PopulateCard(method, &ix, nil)
		answer, ok, err := c.askCard(ctx, ix)
		if err != nil || !ok {
			return r.QuestionReply(proto.Resolution{}), nil
		}
		c.tellModel(answer.Message)
		return r.QuestionReply(answer), nil
	}
	return nil, fmt.Errorf("persona does not handle %s", method)
}

// askPhone asks about a command / file change and maps the answer to Codex's decision names.
func (c *codexConn) askPhone(ctx context.Context, ix proto.Interaction, accept, always, decline string) map[string]any {
	res, ok, err := c.askCard(ctx, ix)
	if err != nil || !ok || res.Allow == nil {
		return map[string]any{"decision": "cancel"}
	}
	if !*res.Allow {
		if res.Message != "" {
			c.tellModel(res.Message)
		}
		return map[string]any{"decision": decline}
	}
	if res.Always {
		return map[string]any{"decision": always}
	}
	return map[string]any{"decision": accept}
}

// What the PreToolCall hooks decided of an app-server approval; "" leaves it to the ordinary approval.
const (
	hookDenied  = "deny"
	hookAllowed = "allow" // the owner allowed it on the hook's card
)

// toolHooks puts an app-server approval of a tool call to the user's PreToolCall rules and the config gate, whatever
// the permission mode, as Claude Code's PreToolUse hook puts its calls. A command's own gate (larkCheck) stays apart.
func (c *codexConn) toolHooks(ctx context.Context, ix proto.Interaction, cwd, name, raw string, input any) (decided, why string) {
	n := c.p.ownerOr(c.n)
	if n.lifecycleHooks == nil {
		return "", ""
	}
	written, _ := json.Marshal(input)
	tool := hookengine.Tool(name, ix.ToolUseID, written, nil)
	tool.RawToolName = raw
	in := hookwire.Invocation{InvocationID: ix.ID + "-tool", Event: hookwire.PreToolCall, Session: n.hookSession(ix.SessionID, "codex", cwd)}
	in.Payload, _ = json.Marshal(tool)
	result, err := n.lifecycleHooks.Approval(ctx, in, func(raw json.RawMessage) bool { return hookwire.ValidToolTransform(tool, raw) })
	if err != nil {
		return hookDenied, err.Error()
	}
	if result.Action != hookwire.Deny && result.Action != hookwire.AskOwner {
		if config, _ := n.toolGate().Config(ctx, in); config.Action == hookwire.AskOwner {
			result.Action, result.Reason, result.RuleID = config.Action, config.Reason, "persona-config"
		}
	}
	switch updated := hookengine.UpdatedToolInput(result); {
	case result.Action == hookwire.Deny:
		return hookDenied, cmp.Or(result.Reason, result.RuleID)
	case updated != nil && !bytes.Equal(updated, tool.ToolInput):
		// Codex runs what it asked about or nothing: what a rewrite redacts would reach the call unrewritten.
		return hookDenied, i18n.T(i18n.From(ctx), "node-hooks.unrewritable", i18n.Args{"rule": result.RuleID})
	case result.Action == hookwire.AskOwner || result.Action == hookwire.AskSupervisor:
		card := ix
		card.ID, card.ToolName, card.ToolInput = in.InvocationID+"-hook", tool.ToolName, tool.ToolInput
		if err := n.approveHook(ctx, card, result); err != nil {
			return hookDenied, err.Error()
		}
		// A supervisor's yes is not the owner's: Codex's own card is still asked, past the owner's rules for cards.
		if result.Action == hookwire.AskOwner {
			return hookAllowed, ""
		}
	}
	return "", ""
}

// askCard raises an app-server request's card past the InteractionRequested rules; a rule's refusal answers it as a
// denial that says why.
func (c *codexConn) askCard(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	if ix.Kind == proto.IxPermission {
		ix.AlwaysScope = proto.AlwaysSaved
	}
	why, refused, err := c.p.ownerOr(c.n).interactionHooks(ctx, &ix, "codex")
	switch {
	case err != nil:
		return proto.Resolution{}, false, err
	case refused:
		return proto.Resolution{Allow: new(false), Dismiss: true, Message: why}, true, nil
	}
	return c.askResumable(ctx, ix)
}

// mcpCallTool is the tool an MCP approval asks about, "" when Codex has not told which one call of the server's runs.
func (c *codexConn) mcpCallTool(r codex.CardRequest) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if call, ok := c.mcpCalls[r.ItemID]; ok {
		return call.tool
	}
	tool, running := "", 0
	for _, call := range c.mcpCalls {
		if call.server == r.ServerName {
			tool, running = call.tool, running+1
		}
	}
	if running != 1 {
		return ""
	}
	return tool
}

// tellModel passes why something was refused (the user's words on the phone, the gate's reason) into the running
// turn: Codex's "decline" carries no message, unlike a Claude hook's deny.
func (c *codexConn) tellModel(reason string) {
	if strings.TrimSpace(reason) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		c.mu.Lock()
		thread, turn := c.threadID, c.turnID
		c.mu.Unlock()
		if turn == "" {
			return
		}
		input := []map[string]any{{"type": "text", "text": prompts.RenderRefused(reason), "text_elements": []any{}}}
		if err := c.call(ctx, "turn/steer", map[string]any{"threadId": thread, "input": input, "expectedTurnId": turn}, nil); err != nil {
			c.p.ownerOr(c.n).logger.Printf("assistant codex %s: pass the refusal on: %v", short(thread), err)
		}
	}()
}

func withReason(s, reason string) string {
	if reason = strings.TrimSpace(reason); reason != "" && s != "" {
		return s + "\n\n" + reason
	}
	return firstNonEmpty(s, reason)
}

// unwrapShell shortens command text for display. Approval classification uses the original command.
func unwrapShell(cmd string) string {
	segs, ok := shellcmd.Split(cmd)
	if !ok || len(segs) != 1 {
		return cmd
	}
	w := segs[0].Words
	if len(w) == 3 && (w[1] == "-c" || w[1] == "-lc") {
		switch filepath.Base(w[0]) {
		case "sh", "bash", "zsh":
			return w[2]
		}
	}
	return cmd
}

func (n *Node) assistantTitle(id, cwd string) string {
	if p := n.transcriptPath(id); p != "" {
		if st, err := os.Stat(p); err == nil {
			if t := n.meta(p, st).title; t != "" {
				return t
			}
		}
	}
	return filepath.Base(cwd)
}
