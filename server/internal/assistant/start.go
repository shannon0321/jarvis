package assistant

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/rulefiles"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Starting the assistant's conversations ("New main chat"): its directory on the machine is
// prepared first (the shared AGENTS.md and the connectors' and plugins' skills), the model
// configuration applied, then the node's assistant.send. The main conversation is one of them; putting it away for a
// new one keeps what it left for the next one's first message.

// errNoAssistantMachine: the hub has no machine for the assistant. Coded, so the app is told why in plain words with
// what to do (apierr.Call: 409 no_machine); its message stays the words logs and runs record.
// The main conversation's start and the memory (memory) both refuse with it.
var errNoAssistantMachine error = &rpc.Error{Code: proto.CodeNoMachine, Message: "assistant machine is not configured",
	Data: json.RawMessage(`{"delivered":"none"}`)}

// missingAssistantMachine distinguishes a computer awaiting confirmation from having no computer to use.
func (s *Service) missingAssistantMachine(ctx context.Context) error {
	if d, ok := s.pendingAssistantMachine(ctx); ok {
		return apierr.OnMachine(&rpc.Error{Code: proto.CodeMachinePending, Message: errMachinePending.Error(),
			Data: json.RawMessage(`{"delivered":"none"}`)}, d.Name)
	}
	return errNoAssistantMachine
}

// mainTitle is the main conversation's title on the lists the apps get: it has no title of its own
// (conversation_rename refuses it, the apps show the persona there), so neither its first message (the node's title for
// a transcript without one) nor a model's name nor a rename shows up as one (#1313).
const mainTitle = "Persona"

var errRenameMain = i18n.Err("assistant-start.rename_main")

var errWorkAssistant = i18n.Err("assistant-start.work_machine")

func (s *Service) assistantPrompt(ctx context.Context, here string, larkCLI bool, settings Settings) prompts.AssistantRules {
	hello := s.hello(ctx)
	d := prompts.AssistantRules{Name: hello.AssistantName, Owner: s.ownerName(ctx), Notes: s.notesFor(ctx, settings), LarkCLI: larkCLI, Language: s.replyLang(ctx, hello.Locale), Fixed: replylang.Set(settings.ReplyLanguage)}
	d.SupervisorsCanPlan, _ = s.supervisorInstructionTools(ctx, s.isWorkMachine(here))
	if m, ok := s.device(ctx, here); ok {
		if cwd := s.assistantCwd(m); cwd != "" {
			d.StateDir = path.Dir(cwd)
		}
	}
	return d
}

// prepare synchronizes the assistant directory, standing rules, connector commands and skills.
func (s *Service) prepare(ctx context.Context, machine string) (string, error) {
	return s.prepareSpace(ctx, machine, "")
}

// prepareSpace is prepare for one of the assistant's spaces: a track's directory with its own AGENTS.md;
// the connectors and plugin skills go there as to the assistant's own.
func (s *Service) prepareSpace(ctx context.Context, machine, space string) (string, error) {
	cwd, _, err := s.prepareSpaceIf(ctx, machine, space, false, true)
	return cwd, err
}

// prepareSpaceIf is prepareSpace; onlyChanged skips the node when it would get what this hub last gave it there, the
// same standing rules and plugin skills (refreshInstructions), and it answers whether it was written. An answer that brings
// a skill's files always goes: plugins.assistant hands them out once, so skipping would leave the old files on the
// machine until the rules changed.
func (s *Service) prepareSpaceIf(ctx context.Context, machine, space string, onlyChanged, mainTools bool) (string, bool, error) {
	// Read settings and publish both instruction files in the same per-directory order.
	dir, tmpl := s.assistantRel(), trackTemplateAssistant
	var track trackEntry
	switch space {
	case "":
	default:
		// A track with a directory of its own (spaceTrack, #13472); another must never fall back to the assistant's.
		e, ok := s.spaceTrack(ctx, space)
		if !ok {
			return "", false, fmt.Errorf("space %q has no directory on this version", space)
		}
		dir, tmpl, track = trackRel(e), trackTemplateSpace, e
	}
	key := machine + "\x00" + dir
	s.prepareLocks.acquire(key)
	defer s.prepareLocks.release(key)
	if s.isWorkMachine(machine) {
		return "", false, errWorkAssistant
	}
	if tmpl == trackTemplateSpace && !s.trackSpaceNode(machine) {
		// An older node would write the instructions without the track's SPACE.md and folders.
		return "", false, i18n.Err("assistant-spaces.node_no_track_spaces", i18n.Args{"machine": s.machineName(machine)})
	}
	return s.prepareInstructions(ctx, machine, dir, tmpl, track, onlyChanged, mainTools, "")
}

func (s *Service) prepareInstructions(ctx context.Context, machine, dir, tmpl string, track trackEntry, onlyChanged, mainTools bool, acceptedFile string) (string, bool, error) {
	key := machine + "\x00" + dir
	var sync *assistantwire.InstructionSync
	if s.instructionSyncNode(machine) {
		sync = &assistantwire.InstructionSync{AcceptedFile: acceptedFile}
	}
	var conns struct {
		Connectors []string          `json:"connectors"`
		CLIs       map[string]string `json:"clis"`
		LarkCLI    bool              `json:"lark_cli"`
	}
	if err := s.appCall(ctx, AppConnectors, ConnectorsSignedIn, map[string]any{}, &conns); err != nil {
		return "", false, err
	}
	var plugins struct {
		Instructions string          `json:"instructions"`
		Skills       json.RawMessage `json:"skills"`
	}
	// The digest of the hub's own part lets the extensions' data instructions ride along when it changes (the
	// conversation restarts for it anyway) instead of restarting it on their own (extmgr extension_assistant_data.go).
	pluginParams := map[string]any{"machine_id": machine}
	var own string
	if tmpl == trackTemplateAssistant {
		settings := s.settings(ctx)
		d := s.assistantPrompt(ctx, machine, conns.LarkCLI, settings)
		held, holdLayout := s.ruleFiles.Render(ctx, machine, dir, rulefiles.Values{Notes: d.Notes, NotesRevision: settings.NotesRevision, Language: d.Language, Fixed: d.Fixed})
		d.Notes, d.Language, d.Fixed = held.Notes, held.Language, held.Fixed
		own = prompts.RenderAssistantRules(d)
		if sync != nil {
			sync.Rendered = assistantwire.NotesVersion{Text: held.Notes, Revision: held.NotesRevision}
			sync.HoldLayout = holdLayout
			d.Notes = ""
			sync.SystemMD = prompts.RenderAssistantRules(d)
		}
		sum := sha256.Sum256([]byte(own))
		pluginParams["base_digest"] = hex.EncodeToString(sum[:16])
		if mainTools && settings.Main != "" && s.sameMachine(machine, settings.mainRouteMachine()) {
			pluginParams["available_tools"] = s.mainInstructionTools(ctx, machine, settings.Main)
		}
	}
	if err := s.appCall(ctx, AppPlugins, PluginsAssistant, pluginParams, &plugins); err != nil {
		return "", false, err
	}
	if len(plugins.Skills) == 0 {
		plugins.Skills = json.RawMessage("null")
	}
	md := own + plugins.Instructions
	if tmpl == trackTemplateSpace {
		// A track's own baseline, without the instructions plugins give the main chat; their skills still go there.
		if sync == nil {
			md = s.spaceRules(ctx, machine, track)
		} else {
			d, revision, holdLayout := s.spacePrompt(ctx, machine, track)
			md = prompts.RenderAssistantSpaceRules(d)
			sync.Rendered = assistantwire.NotesVersion{Text: d.Notes, Revision: revision}
			sync.HoldLayout = holdLayout
			d.Notes = ""
			sync.SystemMD = prompts.RenderAssistantSpaceRules(d)
		}
	} else if sync != nil {
		sync.SystemMD += plugins.Instructions
	}
	digests, files := rulefiles.SkillDigests(plugins.Skills)
	deny := s.trackDenyDirs(ctx)
	denyKey, _ := json.Marshal(deny)
	given := rulefiles.Given{MD: md, Skills: digests, Deny: string(denyKey)}
	// A track's instructions end with its SPACE.md, which the node reads (and the user edits there): the node is asked
	// every time, and what it read is compared after (space_md_digest).
	if sync == nil && onlyChanged && !files && tmpl != trackTemplateSpace && s.ruleFiles.Given(key) == given {
		return "", false, nil
	}
	// The rules go as rules_md and, for a node from before it, as the legacy claude_md, the same text.
	params := map[string]any{"dir": dir, "rules_md": md, "claude_md": md,
		"connectors": conns.Connectors, "clis": conns.CLIs, "plugin_skills": plugins.Skills, "deny_dirs": deny}
	if sync != nil {
		params["instruction_sync"] = sync
	}
	if tmpl == trackTemplateSpace {
		params["space"] = map[string]any{"slug": track.Slug, "initial_space_md": s.initialSpaceMD(ctx, track)}
	}
	if kind := s.trackKindOf(ctx, track.Slug); kind != "" {
		params["track_kind"] = kind // the node's PERSONA_TRACK_KIND for the directory's processes (an older node ignores it)
	}
	var prep struct {
		Cwd           string                           `json:"cwd"`
		Need          []string                         `json:"plugin_skills_need"`
		SpaceMDDigest string                           `json:"space_md_digest"`
		Sync          *assistantwire.InstructionResult `json:"instruction_sync"`
	}
	if err := s.call(ctx, machine, DeviceAssistantPrepare, params, &prep); err != nil {
		return "", false, err
	}
	if sync != nil {
		if prep.Sync == nil {
			return "", false, errors.New("missing instruction sync receipt")
		}
		if conflict := prep.Sync.Conflict; conflict != nil {
			return "", false, s.instructionConflict(ctx, machine, dir, *conflict)
		}
		if edit := prep.Sync.Edit; edit != nil {
			if err := s.acceptInstructionEdit(ctx, machine, dir, *edit, acceptedFile); err != nil {
				// The directory is ready even when the notes changed on either side.
				return prep.Cwd, false, err
			}
			return s.prepareInstructions(ctx, machine, dir, tmpl, track, onlyChanged, mainTools, edit.FileSHA256)
		}
	}
	given.SpaceMD = prep.SpaceMDDigest
	s.prefix.Rules(key, md, "", digests, prep.SpaceMDDigest)
	s.ruleFiles.Wrote(ctx, machine, dir)
	if onlyChanged && len(prep.Need) == 0 && s.ruleFiles.Given(key) == given {
		return prep.Cwd, false, nil // the node had these instructions already
	}
	if len(prep.Need) > 0 {
		// The node lacks some skills: their files come with the next plugins.assistant (plugins.skills_need below), and
		// the next refresh prepares this directory again, so its copies are made from them.
		s.ruleFiles.Forget(key)
	} else {
		s.ruleFiles.Remember(key, given)
	}
	if len(prep.Need) > 0 {
		if err := s.appCall(ctx, AppPlugins, PluginsSkillsNeed, map[string]any{"machine_id": machine, "names": prep.Need}, nil); err != nil {
			s.logf("assistant: plugin skills %v: %v", prep.Need, err)
		}
	}
	return prep.Cwd, true, nil
}

// mainInstructionTools requires both a session with Persona MCP mounted and tools authorized for that session.
func (s *Service) mainInstructionTools(ctx context.Context, machine, id string) []string {
	session, found := s.session(ctx, machine, id)
	if !found || session.Capabilities == nil || session.Capabilities.Harness == nil || !session.Capabilities.Harness.PersonaMcp {
		return nil
	}
	tools, _, err := s.sessionMCPToolsChecked(ctx, machine, id, true, false)
	if err != nil {
		s.logf("assistant: plugin prompt tool discovery: %v", err)
		return nil
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

// instructionsEvery is how often refreshInstructions looks at the CLAUDE.md the assistant's machine should have.
const instructionsEvery = time.Minute

// instructionsLoop keeps the CLAUDE.md of the assistant and of its tracks on the assistant's machine the ones
// this hub renders: right after it starts (a new version with new prompts) and whenever what they say changes (notes,
// plugins). They used to be written only when a conversation started, so the main conversation, which goes
// on for days, kept the prompts of the hub that started it (#3235: #3068's ring cards never reached it). The node
// resumes a conversation in a fresh process on its next idle message once its directory's CLAUDE.md changed
// (node assistantProc.instructionsStale): the next message reads the new one.
func (s *Service) instructionsLoop(ctx context.Context) {
	t := time.NewTicker(instructionsEvery)
	defer t.Stop()
	for {
		s.refreshInstructions(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.rulesDue:
		}
	}
}

// rulesChanged has instructionsLoop write the standing rules now rather than at its next tick.
func (s *Service) rulesChanged() {
	select {
	case s.rulesDue <- struct{}{}:
	default: // one is due already
	}
}

// refreshInstructions brings the default and main conversation's instruction files up to date after startup or a save.
func (s *Service) refreshInstructions(ctx context.Context) {
	if s.hello(ctx).Assistant.Standby {
		return
	}
	cfg := s.settings(ctx)
	machine := cfg.MachineID
	for _, m := range slices.Compact([]string{machine, cfg.MainMachineID}) {
		if d, ok := s.device(ctx, m); m != "" && ok && d.Online && d.Home != "" && !s.isWorkMachine(m) {
			s.refreshSpaceInstructions(ctx, m, "")
		}
	}
	if d, ok := s.device(ctx, machine); ok && d.Online && d.Home != "" && !s.isWorkMachine(machine) && s.trackSpaceNode(machine) {
		for _, space := range s.spaceTracks(ctx) {
			s.refreshSpaceInstructions(ctx, machine, space)
		}
	}
}

func (s *Service) refreshSpaceInstructions(ctx context.Context, machine, space string) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, wrote, err := s.prepareSpaceIf(cctx, machine, space, true, true); err != nil {
		s.logf("assistant: refresh instructions (space %q): %v", space, err)
		return err
	} else if wrote {
		s.logf("assistant: refreshed instruction files")
	}
	return nil
}

// preparedNotesConflict requires the Node's prepared directory and a valid notes proposal.
// A managed-file conflict supplies no directory.
func preparedNotesConflict(cwd string, err error) bool {
	conflict := rpc.ErrorFrom(err)
	return cwd != "" && conflict != nil && conflict.Code == assistantwire.CodeInstructionFileConflict
}

// startOn starts a new conversation on machine: the directory prepared, the model configuration of p.Purpose ("" is
// the main chat's) applied, then the node's assistant.send (headless: no herdr tab, streamed tokens, any launcher per message).
func (s *Service) startOn(ctx context.Context, machine string, p StartParams, main bool) (proto.Session, error) {
	if proto.IsExternalLauncher(p.Launcher) {
		scope, ok := ctx.Value(externalPickKey{}).(externalPickScope)
		if !main || p.GuestTools != nil || p.Space != "" || p.Purpose != "" || !ok ||
			p.Launcher != scope.pick.Launcher || p.Model != scope.pick.Model || p.NewSessionID != scope.execution.SessionID ||
			!s.externalMainStartScope(ctx, machine, p.NewSessionID, scope.pick) {
			return proto.Session{}, refusePick(http.StatusBadRequest, i18n.Err("external-adapter.scope_required"))
		}
	}
	if p.RequireLauncher {
		if err := s.modelPickRefusal(ctx, machine, p.Launcher, s.lang(ctx), true); err != nil {
			return proto.Session{}, err
		}
	}
	if !s.trackKnown(ctx, p.Space) {
		return proto.Session{}, badRequest(fmt.Errorf("space %q: not a registered space", p.Space))
	}
	explicitPermission := strings.TrimSpace(p.PermissionMode)
	p.PermissionMode = explicitPermission
	var cwd string
	var err error
	if p.Space != "" {
		// The space owns its directory, instructions and the node's outbound gate classification.
		// Even a task's already-resolved cwd cannot replace the space's preparation.
		cwd, err = s.prepareSpace(ctx, machine, p.Space)
	} else if p.Cwd != "" {
		cwd = p.Cwd
	} else if p.GuestTools != nil {
		cwd, err = s.guestPrepare(ctx, machine) // its own directory: none of the assistant's instructions, memory or skills
	} else {
		cwd, _, err = s.prepareSpaceIf(ctx, machine, "", false, !main)
	}
	// Main starts with both edits intact. The next refresh reports the conflict to its new feed.
	if err != nil && !(main && preparedNotesConflict(cwd, err)) {
		return proto.Session{}, err
	}
	params := map[string]any{"cwd": cwd, "launcher": p.Launcher, "text": p.Text, "images": p.Images, "permission_mode": p.PermissionMode,
		"effort": p.Effort, "is_main": main, "context_policy": p.ContextPolicy}
	// An empty start reserves the session without admitting a phantom first turn.
	empty := strings.TrimSpace(p.Text) == "" && len(p.Images) == 0
	if empty {
		delete(params, "text")
	}
	params["model_source"] = s.startModelSource(ctx, p, main)
	if p.TaskExecution {
		params["task_execution"] = true
		if p.LegacyTaskExecution {
			params[devicewire.LegacyTaskExecution] = true
		}
	}
	if p.Public {
		params["public"] = true
	}
	if p.Origin != "" {
		params["origin"] = p.Origin // the node enforces the origin from the process's first tool call, before start answers
	}
	if p.Model != "" {
		params["model"] = p.Model // picked with the first message, as with a message (sendModel): a typed id too
	}
	if p.ServiceTier != "" {
		params["service_tier"] = p.ServiceTier // acknowledged on a new native thread before its first turn
	}
	if p.ConfigDir != "" {
		params["config_dir"] = p.ConfigDir
	}
	if p.GuestTools != nil {
		// The node starts it with no built-in tools and only these of Persona's (node/assistant_guest.go).
		params["guest"] = map[string]any{"tools": p.GuestTools}
	}
	if p.NewSessionID != "" {
		params["new_session_id"] = p.NewSessionID // node/assistant_guest.go: under this id, once
	}
	// Its first message's (node/node.go assistant.send).
	if p.ClientMsgID != "" {
		params["client_msg_id"] = p.ClientMsgID
	}
	purpose := p.Purpose
	if purpose == "" {
		purpose = chatPurpose(params)
	}
	if p.Launcher != "" && !p.RequireLauncher {
		fit, refusal := s.mainChatFit(ctx, machine, p.Launcher)
		if fit == mainChatRefused {
			return proto.Session{}, refusal
		}
		// A missing launcher stays in params: finishMainChatModel owns its bounded rediscovery and explicitly configured
		// substitutes. Dropping it here would silently turn the start into an ordinary default-launcher start.
	}
	if p.TaskModel != nil && p.TaskExecution {
		params["launch"] = "headless"
		if err := s.finishModel(ctx, purpose, params, *p.TaskModel); err != nil {
			return proto.Session{}, err
		}
	} else if err := s.applyModel(ctx, purpose, params); err != nil {
		return proto.Session{}, err
	}
	if params["launch"] != "headless" {
		return proto.Session{}, badRequest(fmt.Errorf("purpose %q requires headless launch for assistant.send", purpose))
	}
	if !p.TaskExecution && !p.RequireLauncher {
		if _, err := s.finishMainChatModel(ctx, machine, purpose, params, false); err != nil {
			return proto.Session{}, err
		}
	}
	var configured ModelBinding
	if p.GuestTools == nil {
		if p.TaskModel != nil && p.TaskExecution {
			configured = *p.TaskModel
		} else {
			configured, _ = s.resolveModel(ctx, purpose)
		}
	}
	if err := s.resolveNewChatContext(ctx, machine, params, configured, p.Launcher != "", p.Model != ""); err != nil {
		return proto.Session{}, refusePick(http.StatusBadRequest, err)
	}
	if p.GuestTools == nil && p.ServiceTier == "" {
		if err := s.applySpeedDefaults(withLauncherPurpose(ctx, "assistant"), machine, params, configured); err != nil {
			return proto.Session{}, err
		}
	}
	// Guest conversations do not inherit the owner's profile.
	fromSetting := p.GuestTools == nil && s.withNewConversationProfile(ctx, machine, params)
	used, _ := params["launcher"].(string)
	// Resolve permission mode after applying the model configuration.
	switch {
	case p.GuestTools != nil:
		params["permission_mode"] = ""
	default:
		mode, _ := params["permission_mode"].(string)
		if mode == "" {
			mode = cmp.Or(s.settings(ctx).DefaultPermissionMode, proto.ModeBypass)
			params["permission_mode"] = mode
		}
		if explicitPermission == "" && !s.startPermissionModeSupported(ctx, machine, used, mode) {
			delete(params, "permission_mode")
		}
	}
	// A profile is Claude Code's: the node refuses a config_dir for any other agent before starting it (#6467). Judged
	// here, by the launcher the start finally runs on, not the one asked for: the model configuration and a fallback
	// can both change it. One hidden from the pickers still runs what it runs (withUnhidden, as finishMainChatModel
	// reads it); one whose agent is not known here keeps the profile, which the node refuses for another agent before
	// starting anything, and the start goes again without it: startSignedIn's, and the main chat's below (#6884).
	if _, asked := params["config_dir"]; asked && used != "" && used != "claude" {
		if agent := s.launcherCLI(ctx, machine, used); agent != "" && agent != "claude" {
			delete(params, "config_dir")
		}
	}
	if p.TaskExecution {
		err = s.validateTaskSelections(ctx, machine, "", params, p.PromptSelections)
	} else {
		err = s.validateSkillSelections(ctx, machine, "", params)
	}
	if err != nil {
		return proto.Session{}, err
	}
	var res struct {
		SessionID string `json:"session_id"`
	}
	claim, _ := ctx.Value(legacyMainStartKey{}).(string)
	if claim != "" {
		prior, err := s.main.ClaimDelivery(ctx, s.store(), claim, "start")
		if err != nil {
			return proto.Session{}, err
		}
		if prior != "" {
			return proto.Session{}, rollover.LegacyDeliveryUnknown(ctx)
		}
	}
	err = s.call(ctx, machine, DeviceAssistantSend, params, &res)
	if fromSetting && (nodeOutdated(err) && (claim == "" || logicalNotTaken(err)) || profileRefused(err)) {
		// A node too old to be told a profile starts it where it always has; a launcher running another agent than
		// Claude Code, which alone has profiles, starts without one.
		delete(params, "config_dir")
		err = s.call(ctx, machine, DeviceAssistantSend, params, &res)
	}
	if claim != "" && (logicalNotTaken(err) || profileRefused(err)) {
		s.releaseLegacyDelivery(ctx, claim)
	}
	if err == nil && res.SessionID == "" && claim != "" {
		return proto.Session{}, rollover.LegacyDeliveryUnknown(ctx)
	}
	s.startRefused(ctx, machine, used, err) // Claude Code or the launcher missing: the readiness's claude step
	if err != nil {
		if d, ok := s.device(ctx, machine); ok {
			err = apierr.OnMachine(err, d.Name) // claude_missing on a sample user's MacBook
		}
		return proto.Session{}, err
	}
	finalMode, _ := params["permission_mode"].(string)
	sess := proto.Session{SessionID: res.SessionID, Cwd: cwd, Status: proto.StatusWorking, Launcher: used, PermissionMode: finalMode,
		Effort: p.Effort, StartedByPersona: true, UpdatedAt: time.Now().UTC()}
	sess.MachineID, sess.Assistant, sess.State, sess.Space = machine, true, proto.StateWorking, p.Space
	if empty {
		sess.Status, sess.State = proto.StatusIdle, proto.StateIdle
	}
	if p.Human && (p.Origin == "" || p.Origin == OriginUser) && strings.TrimSpace(p.Text) != "" {
		s.humanSent.noteForReply(sess.SessionID, firstReplySendID, p.Text)
	}
	sess.Effort, _ = params["effort"].(string)
	sess.Model, _ = params["model"].(string) // what it was started with ("": the launcher's default)
	return sess, nil
}

// startPermissionModeSupported checks an inherited or saved mode against the launcher the start finally runs on.
// Unknown launchers keep the existing behavior: the node validates the start rather than the manager guessing a type.
func (s *Service) startPermissionModeSupported(ctx context.Context, machine, used, mode string) bool {
	if used == "" || used == "claude" {
		return true
	}
	l, ok := s.launcherRow(ctx, machine, used)
	return !ok || permissionModeSupported(l.AgentType, l.PermissionModes, mode)
}

// start starts a conversation: on p.MachineID ("" the assistant's machine), or the main conversation.
func (s *Service) start(ctx context.Context, p StartParams) (proto.Session, error) {
	if p.Main && p.Space != "" {
		return proto.Session{}, badRequest(errors.New("a space has no main conversation"))
	}
	if p.GuestTools != nil && (p.Main || p.Space != "") {
		return proto.Session{}, badRequest(errors.New("a guest conversation is neither the main one nor in a space"))
	}
	if p.Main {
		return s.startMain(ctx, p)
	}
	return s.startConversationOn(ctx, p, false)
}

func (s *Service) startConversationOn(ctx context.Context, p StartParams, main bool) (sess proto.Session, err error) {
	machine := p.MachineID
	if machine == "" {
		machine = s.settings(ctx).MachineID
		if machine == "" {
			return proto.Session{}, s.missingAssistantMachine(ctx)
		}
	}
	if s.isWorkMachine(machine) {
		return proto.Session{}, errWorkAssistant
	}
	// MCP discovery can arrive before assistant.send returns its session ID. Keep the
	// manager's authorization until the resulting conversation's origin is recorded.
	finishStart := s.beginAssistantStart(machine)
	defer finishStart()
	guestID := ""
	if p.GuestTools != nil {
		if p.NewSessionID != "" {
			guestID = p.NewSessionID
		} else {
			guestID = newGuestSessionID()
			p.NewSessionID = guestID
		}
		// The conversation's MCP server can discover its tools before assistant.send returns. Register the guest's
		// restriction first, as roomCreate does, so that first discovery is the declared list rather than an empty one.
		if err := s.guestSet(ctx, machine, guestID, p.GuestTools); err != nil {
			return proto.Session{}, err
		}
		defer func() {
			if sess.SessionID != guestID {
				if err := s.guestDrop(context.WithoutCancel(ctx), guestID); err != nil {
					s.logf("assistant: forget an unstarted guest conversation %s: %v", short(guestID), err)
				}
			}
		}()
	}
	sess, err = s.startOn(ctx, machine, p, main)
	if errors.Is(err, ErrNoDevice) && p.MachineID == "" {
		return proto.Session{}, s.missingAssistantMachine(ctx)
	}
	if err != nil {
		return sess, err
	}
	if guestID != "" && sess.SessionID != guestID {
		return sess, errors.New("the node did not start the guest under its registered session id")
	}
	sess.Origin, sess.OriginRef, sess.OpenedBy = firstNonEmpty(p.Origin, OriginUser), p.OriginRef, p.OpenedBy
	s.originSet(ctx, sess.MachineID, sess.SessionID, sess.Origin, sess.OriginRef, sess.OpenedBy)
	// Its space, for when no computer lists it (conversation_space.go).
	s.noteConversationSpaces(ctx, []managerstore.ConversationSpace{{MachineID: sess.MachineID, SessionID: sess.SessionID, Space: p.Space}})
	return sess, nil
}

// startConversation starts a new conversation of the assistant's own (a scheduled task's,
// conversation_new's). Nobody is in front of it to sign in, so it starts signed in (startSignedIn):
// in the profile the assistant's conversations had, not a new private one with no login in it (#6015).
func (s *Service) startConversation(ctx context.Context, p startParams) (proto.Session, error) {
	if p.modelSource.Role != "" {
		ctx = context.WithValue(ctx, modelSourceKey{}, p.modelSource.Safe())
	}
	return s.startSignedIn(ctx, StartParams{Text: prompts.MessageSourceText(p.Text, p.Source), PermissionMode: p.PermissionMode, Purpose: p.Purpose, Space: p.Space,
		Origin: p.Origin, OriginRef: p.OriginRef, MachineID: p.MachineID, Cwd: p.Cwd, TaskExecution: p.TaskExecution,
		LegacyTaskExecution: p.LegacyTaskExecution, PromptSelections: p.PromptSelections, TaskModel: p.TaskModel, NewSessionID: p.NewSessionID})
}

// Start is assistant.start: a conversation one of the hub's features starts, or the channels'
// (feishu_message.go, channels_plugin.go). It is named after its first turn like the app's, unless it is untitled.
func (s *Service) Start(ctx context.Context, p StartParams) (proto.Session, error) {
	if p.Origin == "" || p.Origin == OriginUser {
		in := turnctx.OfOwner(p.ClientMsgID, p.Text) // the owner's first message starts the first turn
		if in.ID == "" {
			in.ID = newTurnID()
		}
		ctx = withTurnInput(ctx, in)
		p.Text = prompts.ProtectUserMessage(p.Text)
	}
	// The first message gets no client_msg_id of the manager's own (#5200): the node would tag its line with it, and the
	// iPhone app, which matches its pending bubble by the id a line carries, would show the message twice. An Always
	// rule still needs a vouched client_msg_id. Missing-reply recovery can also use the vouched start in startOn.
	sess, err := s.start(ctx, p)
	if err != nil {
		return proto.Session{}, err
	}
	if !p.Untitled {
		s.titleNew(sess.MachineID, sess.SessionID, time.Now())
	}
	return sess, nil
}

// ---- the main conversation ----

const (
	mainHandoffKey = rollover.MainHandoffKey
	maxFormerMains = 10
)

type mainHandoff = rollover.LegacyHandoff[modelPick]

type mainBook struct {
	rollover.LegacyBook[modelPick]
	execution mainExecutionBook
	inline    inlineMainBook
}

func (s *Service) readHandoff(ctx context.Context) (mainHandoff, error) {
	return s.main.Read(ctx, s.store(), s.conversationAvailable)
}

func (s *Service) saveHandoff(ctx context.Context, h mainHandoff) error {
	return s.main.Save(ctx, s.store(), h)
}

type legacyMainStartKey struct{}
type ownerMainWordsKey struct{}

// startMain starts a new main conversation with the user's first message: what the old one left goes before it
// (prompts/assistant/main_handoff), once. Started without a message, it waits for the first one sent to it.
func (s *Service) startMain(ctx context.Context, p StartParams) (proto.Session, error) {
	s.main.Mu.Lock()
	defer s.main.Mu.Unlock()
	handoff, err := s.readHandoff(ctx)
	if err != nil {
		return proto.Session{}, err // an unreadable carried choice is not permission to fall back
	}
	empty := strings.TrimSpace(p.Text) == "" && len(p.Images) == 0
	claim := ""
	if handoff.From != "" {
		claim = handoff.StartDeliveryKey()
		if pending, err := s.main.PendingDelivery(ctx, s.store(), claim); err != nil {
			return proto.Session{}, err
		} else if pending {
			return proto.Session{}, rollover.LegacyDeliveryUnknown(ctx)
		}
		if !empty {
			ctx = context.WithValue(ctx, legacyMainStartKey{}, claim)
			p.Text = s.renderHandoff(ctx, handoff, p.Text)
		}
	}
	var told func(string)
	if !empty {
		p.Text, told = s.knowledge.First(ctx, p.Text, knowledge.Place{Dispatches: true})
	}
	p.MachineID, p.Purpose, p.Main = "", "", false
	p.Origin, p.OriginRef, p.OpenedBy = OriginUser, "", "" // the main conversation is the user's, whatever channel opened it
	// A cleared main conversation's pick, unless this start names its own launcher or model.
	carried := handoff.Pick
	if carried != nil && (p.Launcher != "" || p.Model != "") {
		carried = nil
	}
	if carried != nil && p.ServiceTier != "" && p.Launcher == "" && p.Model == "" {
		// An unnamed tier can belong only to the client's displayed default, not to this carried setup it did not show.
		p.ServiceTier = ""
	}
	externalCarried := carried != nil && proto.IsExternalLauncher(carried.Launcher)
	if carried != nil {
		if externalCarried {
			ctx, p, handoff, err = s.prepareExternalMain(ctx, p, handoff)
			if err != nil {
				return proto.Session{}, refusePick(http.StatusBadRequest, err)
			}
		} else if err := s.modelPickRefusal(ctx, s.settings(ctx).MachineID, carried.Launcher, s.requestCtxLang(ctx), true); err != nil {
			// Ordinary carried picks keep the existing one-refusal behavior. An external choice is retained for retry.
			s.dropCarriedPick(ctx, handoff)
			if !storedPickRefused(err) {
				err = refusePick(http.StatusBadRequest, err) // it can't run assistant chats
			}
			return proto.Session{}, err
		}
		// The start's own effort (iOS sends its last one with every start) is the first message's; the pick keeps its.
		p.Launcher, p.Model = carried.Launcher, carried.Model
		if p.Effort == "" {
			p.Effort = carried.Effort
		}
	}
	sess, err := s.startConversationOn(ctx, p, true)
	if err != nil {
		var refused *pickError
		if carried != nil && !externalCarried && errors.As(err, &refused) {
			s.dropCarriedPick(ctx, handoff) // its model can't reach that launcher's agent (pickedModelRefusal)
		}
		return proto.Session{}, err
	}
	if told != nil {
		told(s.sessionKey(sess.MachineID, sess.SessionID))
	}
	if externalCarried {
		kept, persisted := s.modelPickOf(ctx, sess.MachineID, sess.SessionID)
		if sess.SessionID != p.NewSessionID || !persisted || kept != *carried ||
			!s.externalMainStartScope(ctx, sess.MachineID, sess.SessionID, *carried) {
			return proto.Session{}, refusePick(http.StatusBadRequest, i18n.Err("external-adapter.scope_required"))
		}
		sess.ModelPick = carried.wire() // persisted before the node was called
	} else if carried != nil {
		s.keepStartPick(ctx, &sess, carried.Launcher, carried.Model, carried.Effort, true)
	}
	if words, _ := ctx.Value(ownerMainWordsKey{}).(string); words != "" {
		s.knowledge.OwnerTyped(context.WithoutCancel(ctx), words) // record Turn-1 owner words before Main becomes active
	}
	if _, err := s.updateSettings(ctx, func(v *Settings) error {
		*v = s.effective(ctx, *v)
		if externalCarried && v.Main != "" && v.Main != sess.SessionID {
			return i18n.Err("external-adapter.scope_required")
		}
		v.Main, v.MainMachineID = sess.SessionID, sess.MachineID
		return nil
	}); err != nil {
		if externalCarried || claim != "" {
			return proto.Session{}, err // Keep the recovery record until the route is saved.
		}
		s.logf("assistant: save main: %v", err)
	}
	if handoff.From != "" || handoff.Pick != nil {
		next := mainHandoff{} // used
		if empty && handoff.From != "" {
			next, next.For, next.Pick = handoff, sess.SessionID, nil
		}
		if err := s.saveHandoff(ctx, next); err != nil {
			s.logf("assistant: what the old main conversation left: %v", err)
		} else if claim != "" {
			s.releaseLegacyDelivery(ctx, claim)
		}
	}
	s.settingsChanged(ctx)
	if handoff.From != "" {
		s.handOverMainTasks(context.WithoutCancel(ctx), handoff.From, sess.SessionID) // its open tasks follow (main_handover.go)
	}
	return sess, nil
}

func (s *Service) dropCarriedPick(ctx context.Context, h mainHandoff) {
	s.main.DropCarriedPick(ctx, s.store(), h, s.logf)
}

func (s *Service) mainReplaceOps() rollover.MainReplaceOps[modelPick] {
	return rollover.MainReplaceOps[modelPick]{
		CurrentMain: func(ctx context.Context) (string, string) {
			cfg := s.settings(ctx)
			return cfg.Main, cfg.mainRouteMachine()
		},
		FindSession:  s.findSession,
		HistoryKnown: s.historyKnown,
		FetchHandoff: func(ctx context.Context, machine, old string, h *mainHandoff) error {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return s.call(cctx, machine, DeviceAssistantHandoff, map[string]any{"session_id": old}, h)
		},
		ModelPick:  s.modelPickOf,
		IsExternal: func(p modelPick) bool { return proto.IsExternalLauncher(p.Launcher) },
		PutAway:    s.putAwayMain,
		CloseMain:  s.closeMain,
		ErrChanged: func(ctx context.Context) error {
			return &rpc.Error{Code: "main_changed", Message: i18n.T(s.lang(ctx), "assistant-start.main_changed")}
		},
		ErrBusy: func(ctx context.Context) error {
			return &rpc.Error{Code: "busy", Message: i18n.T(s.lang(ctx), "assistant-start.main_busy")}
		},
		Store:     storeOf[rollover.SeedStore](s),
		Available: s.conversationAvailable,
		Logf:      s.logf,
	}
}

func (s *Service) newMain(ctx context.Context, carry bool, expect string) (string, bool, error) {
	return rollover.NewMain(ctx, &s.main.LegacyBook, s.mainReplaceOps(), carry, expect, time.Now())
}

func (s *Service) clearMain(ctx context.Context, expect string) (string, error) {
	return rollover.ClearMain(ctx, &s.main.LegacyBook, s.mainReplaceOps(), expect, time.Now())
}

func (s *Service) closeMain(ctx context.Context, machine string, c proto.Session) {
	if s.ruleFiles != nil && c.SessionID != "" {
		s.ruleFiles.ReleaseSession(ctx, c.SessionID)
	}
	s.withdrawAskUser(SessionRef{MachineID: machine, SessionID: c.SessionID})
	if c.PaneID != "" {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.call(cctx, machine, "session.close", map[string]any{"session_id": c.SessionID}, nil); err != nil {
		s.logf("assistant: close the main conversation %s: %v", short(c.SessionID), err)
	}
}

func (s *Service) putAwayMain(ctx context.Context, machine, old string, now time.Time) error {
	if _, err := s.updateSettings(ctx, func(v *Settings) error {
		*v = s.effective(ctx, *v)
		v.Main, v.MainMachineID = "", ""
		v.rememberMain(machine, old, now)
		return nil
	}); err != nil {
		return err
	}
	if s.ruleFiles != nil && old != "" {
		s.ruleFiles.ReleaseSession(ctx, old)
	}
	local := now.In(s.location(ctx))
	s.titleSet(machine, old, fmt.Sprintf("旧主对话 · 至 %d月%d日", local.Month(), local.Day()), titleByUser)
	if _, err := s.setArchived(ctx, machine, old, true, titleByUser); err != nil {
		s.logf("assistant: archive the old main conversation %s: %v", short(old), err)
	}
	s.settingsChanged(ctx)
	return nil
}

// findSession is the session id on the machine preferred, else on any machine (false when none lists it).
func (s *Service) findSession(ctx context.Context, id, preferred string) (string, proto.Session, bool) {
	machines := []string{preferred}
	for _, d := range s.devices(ctx) {
		if d.ID != preferred {
			machines = append(machines, d.ID)
		}
	}
	for _, m := range machines {
		if c, ok := s.session(ctx, m, id); ok {
			return m, c, true
		}
	}
	return "", proto.Session{}, false
}

func (s *Service) renderHandoff(ctx context.Context, handoff mainHandoff, text string) string {
	return rollover.RenderLegacyHandoff(handoff, s.location(ctx), text)
}

// ---- the routes ----

// requestOrigin is where a conversation POST /api/v1/assistant/conversations opens comes from: an extension's
// (a Feishu /agent when it runs on lark.agent's model), else the user's in an app.
func requestOrigin(r *http.Request, purpose string) (origin, ref string) {
	if r.Header.Get(RoleHeader) != roleExtension {
		return OriginUser, ""
	}
	ext := r.Header.Get(ExtensionHeader)
	if purpose == purposeLarkAgent {
		return OriginLarkAgent, ext
	}
	return OriginExtension, ext
}

// requestOpener is the extension whose token asks POST /api/v1/assistant/conversations to open one (the hub's
// headers: a client's own are dropped on the way), "" for anyone else.
func requestOpener(r *http.Request) string {
	if r.Header.Get(RoleHeader) != roleExtension {
		return ""
	}
	return r.Header.Get(ExtensionHeader)
}

func (s *Service) startRoutes() {
	s.handle("POST /api/v1/assistant/conversations", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Prompt         string        `json:"prompt"`
			Images         []proto.Image `json:"images"`
			Launcher       string        `json:"launcher"`
			Model          string        `json:"model"` // the first message's model (#5033): a model id, typed or listed
			PermissionMode string        `json:"permission_mode"`
			Effort         string        `json:"effort"`
			ServiceTier    string        `json:"service_tier"` // native Codex speed for the first turn, independent of effort
			Main           bool          `json:"main"`         // becomes the main conversation
			// Purpose is the model purpose it runs under ("assistant" when empty; a plugin's /agent asks for its own);
			// MachineID one of the hub's machines instead of the assistant's (AGENTS/protocol/protocol.md "REST (App → hub)").
			Purpose   string `json:"purpose"`
			MachineID string `json:"machine_id"`
			Space     string `json:"space"` // a registered space
			// ReportTasks: the tasks it opens are told back to it, as the main conversation's quiet ones are (#3192,
			// reporters.go); a plugin's /agent hands their results on.
			ReportTasks bool `json:"report_tasks"`
			// Guest: a guest conversation (guest.go): only these connector tools, nothing of the assistant's.
			Guest *GuestSpec `json:"guest"`
			// Via: how the user's app sent its first message when not typed in the app itself: "intent" (Siri,
			// Shortcuts, an App Intent, which may run on a locked phone), "share" (the share sheet) or "card" (a card's
			// button that wrote it), or "handoff" (a generated context transfer). Such a message never counts as the
			// user's own words (secret_handoff.go
			// handoffUserTurn, the decision on #3962).
			Via string `json:"via"`
		}
		if err := decodeLargeBody(w, r, &in, proto.MessageBodyLimit); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		// A conversation not started has no agent yet: the limits every session gets unless its agent has its own.
		if apierr.ImagesOverLimit(w, proto.HubImageLimits.For(""), len(in.Images)) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
		defer cancel()
		if in.Purpose != "" {
			if _, err := s.resolveModel(ctx, in.Purpose); err != nil {
				apierr.Write(w, http.StatusBadRequest, fmt.Errorf("purpose %q: %w", in.Purpose, err))
				return
			}
		}
		if !s.trackKnown(ctx, in.Space) {
			apierr.Write(w, http.StatusBadRequest, fmt.Errorf("space %q: not a registered space", in.Space))
			return
		}
		if in.Space != "" && s.trackPolicy(ctx, in.Space).HideFromExtensions && r.Header.Get(RoleHeader) == roleExtension { // a start is a control: trust and grants widen reads only
			apierr.WriteCode(w, http.StatusForbidden, "permission_denied", i18n.Err("apierr-apierr.space_start_forbidden"))
			return
		}
		if in.Model = strings.TrimSpace(in.Model); checkModelID(in.Model) != nil {
			apierr.Write(w, http.StatusBadRequest, checkModelID(in.Model))
			return
		}
		if in.Space != "" && in.Main {
			apierr.Write(w, http.StatusBadRequest, errors.New("a space has no main conversation"))
			return
		}
		if in.MachineID != "" {
			if _, ok := s.device(ctx, in.MachineID); !ok {
				apierr.Write(w, http.StatusBadRequest, fmt.Errorf("no machine %q", in.MachineID))
				return
			}
		}
		if in.Guest != nil && (in.Main || in.Space != "") {
			apierr.Write(w, http.StatusBadRequest, errors.New("a guest conversation is neither the main one nor in a space"))
			return
		}
		if err := s.checkGuest(ctx, in.Guest); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		var guestTools []string
		if in.Guest != nil {
			guestTools, in.ReportTasks = in.Guest.Tools, false // it hands nothing out
		}
		rawPrompt := in.Prompt
		origin, ref := requestOrigin(r, in.Purpose)
		own := false // only the user's words in it, as filled in (workspace_mention.go fillMentions)
		if in.Guest == nil && in.Via != "handoff" {
			in.Prompt, own = s.fillMentions(ctx, in.Prompt, in.Main) // as SendParams does for the next messages
		}
		// The main conversation is the assistant's, on its machine.
		ctx, note := withLauncherNote(ctx)
		if in.Main && in.Via == "" && assistantwire.HumanStartOf(r.Context()) && strings.TrimSpace(rawPrompt) != "" {
			ctx = context.WithValue(ctx, ownerMainWordsKey{}, rawPrompt)
		}
		sess, err := s.Start(ctx, StartParams{Text: in.Prompt, Images: in.Images, Launcher: in.Launcher, Model: in.Model, PermissionMode: in.PermissionMode,
			Effort: in.Effort, ServiceTier: in.ServiceTier, Purpose: in.Purpose, MachineID: in.MachineID, Main: in.Main, Space: in.Space, Origin: origin, OriginRef: ref,
			OpenedBy: requestOpener(r), GuestTools: guestTools,
			Human: own && in.Via == "" && (assistantwire.HumanStartOf(r.Context()) || assistantwire.ReplyInputOf(r.Context()))})
		var refused *pickError
		switch {
		case errors.As(err, &refused):
			writeModelSettingsError(w, refused.status, refused.err)
			return
		case err != nil:
			apierr.Call(w, err)
			return
		}
		if in.Purpose == "" && in.Guest == nil && in.Main {
			// Only the main conversation keeps its start as a per-conversation pick (#6911).
			s.keepStartPick(ctx, &sess, in.Launcher, in.Model, in.Effort, in.Main)
		}
		if in.ReportTasks && !in.Main {
			s.markReporter(ctx, sess.MachineID, sess.SessionID)
		}
		if *note != "" {
			apierr.WriteJSON(w, map[string]any{"session": sess, "launcher_note": *note})
			return
		}
		apierr.WriteJSON(w, map[string]any{"session": sess})
	})
	// What this hub's assistant can do that an extension asks before relying on it: an older hub answers 404 and
	// would ignore what it does not know (a guest conversation started as an ordinary one).
	s.handle("GET /api/v1/assistant/capabilities", func(w http.ResponseWriter, r *http.Request) {
		apierr.WriteJSON(w, map[string]any{"guest_conversations": true})
	})
	rollover.RegisterMainRoutes(s.handle, rollover.MainRouteOps{
		DefaultMachine: func(ctx context.Context) string { return s.settings(ctx).MachineID },
		HasDevice:      func(ctx context.Context, id string) bool { _, ok := s.device(ctx, id); return ok },
		Compact: func(ctx context.Context, machine, id string) error {
			return s.call(ctx, machine, DeviceAssistantCompact, map[string]any{"session_id": id}, nil)
		},
		NewMain:   s.newMain,
		ClearMain: s.clearMain,
	})
}

// ---- what the hub asks about a message or a rename ----

// badRequest is err as the refusal of a request that is wrong as it is (the hub answers it 400).
// badRequest is err as a bus error, said in l when it is an i18n.Message (no l: the default language).
func badRequest(err error, l ...i18n.Lang) error {
	msg := err.Error()
	if len(l) > 0 {
		msg = i18n.Localize(err, l[0])
	}
	code, data := contextpolicy.ErrorDetails(err)
	return &rpc.Error{Code: cmp.Or(code, CodeBadRequest), Message: msg, Data: data}
}

// appLang is the language an app's request came in (a bus call's lang), else the user's.
func (s *Service) appLang(ctx context.Context, lang string) i18n.Lang {
	return i18n.Lang(lang).Or(s.lang(ctx))
}

// SendParams is assistant.send_params: a message for conversation p.SessionID on p.MachineID, with what it runs on
// filled in (sendModel) and, the first one to a new main conversation started empty, what the old one left before
// its text. A conversation the machine does not list (yet) that is not the main one keeps what it runs on.
func (s *Service) SendParams(ctx context.Context, p SendParams) (map[string]any, error) {
	return s.messageParams(ctx, p, true)
}

// messageParams is SendParams for a message that is the owner's own (owner), or one the manager writes in their
// place (a channel's "answer again"), which preempts nothing.
func (s *Service) messageParams(ctx context.Context, p SendParams, owner bool) (map[string]any, error) {
	if err := s.conversationAvailable(ctx, p.MachineID, p.SessionID); err != nil {
		return nil, err
	}
	if s.executionPaused(p.MachineID, p.SessionID) {
		return nil, &rpc.Error{Code: "execution_paused", Message: i18n.T(s.appLang(ctx, p.Lang), "assistant-tasks.execution_paused")}
	}
	if s.recordedInbox(ctx, p.MachineID, p.SessionID) {
		return nil, &rpc.Error{Code: proto.CodeReadOnly, Message: i18n.T(s.appLang(ctx, p.Lang), "rpc-errors.retired_inbox")}
	}
	if p.Params == nil {
		p.Params = map[string]any{}
	}
	delete(p.Params, "source") // app input cannot claim an automated author
	delete(p.Params, "message_source")
	if id, _ := p.Params["client_msg_id"].(string); id != "" {
		s.availOwnerSent(p.MachineID, p.SessionID, id, time.Now()) // a replay opens no reply wait (availability.go)
	}
	text, said := p.Params["text"].(string)
	if said {
		p.Params["text"] = prompts.ProtectUserMessage(text)
	} else {
		_, said = p.Params["images"] // the node asking what its own message runs on carries neither (NodeAnswer)
	}
	sent, _ := p.Params["text"].(string)
	id, _ := p.Params["client_msg_id"].(string)
	// How the user's app sent it when not typed in the app itself ("intent", "share"): it never counts as their own
	// words (secret_handoff.go handoffUserTurn), and is not passed on.
	via, marked := p.Params["via"]
	if text, ok := via.(string); via == nil || ok && text == "" {
		marked = false // a mark of any other kind still marks it
	}
	delete(p.Params, "via")
	params, own, err := s.sendParamsOwn(ctx, p)
	if err == nil {
		err = s.validateSkillSelections(ctx, p.MachineID, p.SessionID, params)
	}
	switch {
	case (!p.Human && !p.ReplyInput) || !own || marked: // anyone else's id, a person's carrying another's words (a mail handed on, the
		// old main conversation's) or sent by Siri or the share sheet, never counts, nor does a person's id once
		// another sent it (secret_handoff.go)
		s.humanSent.voidSend(p.SessionID, id)
	case err == nil && p.Human: // a paired device can also vouch for handoffUserTurn
		s.humanSent.note(p.SessionID, id, sent)
	case err == nil:
		s.humanSent.noteForReply(p.SessionID, id, sent)
	}
	if err == nil && said && owner {
		s.endHeldChannelRuns(p.MachineID, p.SessionID)
		s.ownerInterjects(p.SessionID, params)
	}
	return params, err
}

// ownerInterjects: params are the owner's own message to conversation id, ready to send. On a round they did not
// start it is read at once, whatever interject_background says (owner_preempt.go).
func (s *Service) ownerInterjects(id string, params map[string]any) {
	if s.ownerPreempts(id) {
		params["interject_background"] = true
	}
	s.ownerSent(id)
}

// sendParams also serves manager-generated notices, which must not be marked as
// user-authored merely because they share the app's model-selection path.
func (s *Service) sendParams(ctx context.Context, p SendParams) (map[string]any, error) {
	params, _, err := s.sendParamsOwn(ctx, p)
	return params, err
}

// sendParamsOwn is sendParams, and whether the message's text holds only the sender's own words as it goes (own,
// workspace_mention.go fillMentions): no context block an app put in it, workspace mentions aside where they were
// filled in, and not what the old main conversation left. A text that is not filled in (a guest's, a
// conversation the manager does not list) is the sender's only with no context block at all.
func (s *Service) sendParamsOwn(ctx context.Context, p SendParams) (map[string]any, bool, error) {
	ctx = context.WithValue(ctx, launcherReadCacheKey{}, true)
	params := p.Params
	if params == nil {
		params = map[string]any{}
	}
	params["model_source"] = s.conversationModelSource(ctx, p.MachineID, p.SessionID)
	delete(params, "external")
	delete(params, "cache_keepalive")          // Older nodes still interpret this retired field.
	delete(params, "supervision_instructions") // Older nodes still interpret this retired field.
	if launcher, _ := params["launcher"].(string); proto.IsExternalLauncher(launcher) {
		return nil, false, badRequest(i18n.Err("external-adapter.scope_required"), s.appLang(ctx, p.Lang))
	}
	// Keep the raw value until external admission checks it; ordinary conversations ignore it, even on an early return.
	defer delete(params, "runtime")
	delete(params, "origin") // only the manager's origin book may attest an existing conversation
	delete(params, "origin_known")
	origin, originKnown := s.managerOriginDecision(ctx, p.MachineID, p.SessionID, "", false)
	if originKnown {
		params["origin_known"] = true // an empty origin is an explicit ordinary decision, including on assistant.model
	}
	if origin != "" {
		// Re-attest the archived conversation's origin so the node can refuse to resume it.
		params["origin"] = origin
	}
	text, _ := params["text"].(string)
	own := !contextTagRe.MatchString(text)
	params["is_main"] = false
	if s.isGuest(ctx, p.MachineID, p.SessionID) {
		// A guest conversation keeps what it started on: no launcher, model or mode picked for a message (the node
		// refuses a change too, node/assistant_guest.go).
		for _, k := range []string{"launcher", "model", "effort", "model_fingerprint", "permission_mode"} {
			delete(params, k)
		}
		return params, own, nil
	}
	cfg := s.settings(ctx)
	main := cfg.Main != "" && cfg.Main == p.SessionID && cfg.mainRouteMachine() == p.MachineID
	if main {
		// Refresh logs preparation failures. Main must stay available to resolve them.
		s.refreshSpaceInstructions(ctx, p.MachineID, "")
	} else {
		c, known := s.session(ctx, p.MachineID, p.SessionID)
		if !known {
			return params, own, nil
		}
		if s.instructionSyncNode(p.MachineID) {
			space := runSpace(c)
			device, _ := s.device(ctx, p.MachineID)
			if _, trackOwnsDir := s.spaceTrack(ctx, space); trackOwnsDir || (space == "" && c.Cwd != "" && c.Cwd == s.assistantCwd(device)) {
				if err := s.refreshSpaceInstructions(ctx, p.MachineID, space); err != nil {
					return nil, false, err
				}
			}
		}
	}
	if err := s.sendModel(ctx, p.MachineID, p.SessionID, params, s.appLang(ctx, p.Lang)); err != nil {
		var other *launcherOtherKind
		if errors.As(err, &other) {
			return nil, false, other.rpcError(s.appLang(ctx, p.Lang)) // 409 launcher_other_kind, with the kinds for the app
		}
		if storedPickRefused(err) {
			return nil, false, err // the conversation's pick is out of scope or gone: its code goes to the app (model_pick.go)
		}
		return nil, false, badRequest(err, s.appLang(ctx, p.Lang)) // a typed model that is no id is the app's user's to read
	}
	s.leaveOutRefusedEffort(ctx, p.MachineID, params) // the hub sends it itself, so call does not see it
	if text, ok := params["text"].(string); ok && !p.VerbatimText {
		text, own = s.fillMentions(ctx, text, main)
		if main {
			seeded, carried, err := s.legacyContextPending(ctx, p.SessionID)
			if err != nil {
				return nil, false, err
			}
			own = own && !carried && !seeded
			text = turnctx.WithTasksWatch(text, turnctx.MainWatch(s.takesBoard(ctx, p.MachineID, p.SessionID), s.tasksWatch(time.Now())))
		}
		params["text"] = text
	}
	return params, own, nil
}

// sendModel puts into p (a message for one of the assistant's conversations, sid on machine) which launcher and model
// run it: one picked in the chat's menu (sent with the message) wins; else the main conversation and a scheduled
// task's own conversation (the morning briefing's, #1544) or a leader conversation follows Main chat
// in Model configuration. Those follow
// the setting on every message, not what they ran last: once a run had moved one to another launcher, every later
// message stayed there (#1518). A launcher or model that is gone falls back to the assistant's. A picked one is checked
// and fingerprinted like a configured one. The phone's messages, the node's own and the follow-ups the assistant
// schedules for itself (runTask) all go through here.
//
// A model picked for this message may be one the launcher's list does not have (typed in the chip, #1644): it has to
// be a model id, and it is kept. Only a model carried over from what the conversation ran is held to the list (and the
// ids typed for that launcher before), so a model the gateway dropped does not fail every later turn.
//
// A message that picks neither a launcher nor a model runs on the conversation's own pick when it has one (PUT
// …/conversations/{id}/model, model_pick.go), its effort under the message's own: that is the user's choice for the
// conversation, so it is never replaced; a pick that can't run here refuses the message, saying why in lang.
func (s *Service) sendModel(ctx context.Context, machine, sid string, p map[string]any, lang i18n.Lang) error {
	ctx = withLauncherPurpose(ctx, "assistant")
	delete(p, "external")
	cfg := s.settings(ctx)
	p["is_main"] = cfg.Main != "" && cfg.Main == sid && cfg.mainRouteMachine() == machine
	delete(p, "idle_compaction")
	if p["is_main"] == true {
		p["idle_compaction"] = s.idleCompactionPolicy(ctx)
	}
	putMainCompactWindow(cfg, p)
	if handled, err := s.logicalSendModel(ctx, machine, sid, p); handled {
		return err
	}
	if cfg.InterjectBackground != nil && *cfg.InterjectBackground {
		p["interject_background"] = true
	}
	if cfg.ClaudeInteractive != nil && *cfg.ClaudeInteractive {
		p["claude_interactive"] = true // what the conversation's Claude runs in (#10058, node/assistant_tui.go)
	}
	followsSetting := cfg.Main != "" && cfg.Main == sid && cfg.mainRouteMachine() == machine || s.isTaskConversation(ctx, machine, sid) ||
		s.startedByTask(sid)
	// The node publishes and persists model recovery for the main conversation (#7824).
	picked := false // a model picked with this message
	if m, ok := p["model"].(string); ok && strings.TrimSpace(m) != "" {
		m = strings.TrimSpace(m)
		if err := checkModelID(m); err != nil {
			return err
		}
		p["model"], picked = m, true
	}
	l, _ := p["launcher"].(string)
	if proto.IsExternalLauncher(l) {
		return i18n.Err("external-adapter.scope_required") // only the kept pick, never a message's launcher
	}
	asked := l != "" // picked in the chat's menu for this message
	if asked {
		if err := s.otherKindPick(ctx, machine, sid, l); err != nil {
			return err // another agent kind can't resume this conversation: refused, not swapped on the node
		}
	}
	if !asked {
		if pick, ok := s.modelPickOf(ctx, machine, sid); ok {
			if proto.IsExternalLauncher(pick.Launcher) {
				if model, _ := p["model"].(string); picked && model != pick.Model {
					return i18n.Err("external-adapter.scope_required") // change the persisted pick, not a message's model
				}
				return s.sendOnPick(ctx, machine, sid, p, pick, lang)
			}
			if !picked {
				return s.sendOnPick(ctx, machine, sid, p, pick, lang)
			}
		}
		// An unreadable pick book is not permission to switch a conversation that
		// already runs externally back to the global default.
		s.modelPicks.mu.Lock()
		known := s.modelPicks.loaded
		s.modelPicks.mu.Unlock()
		if !known {
			if c, ok := s.session(ctx, machine, sid); ok && proto.IsExternalLauncher(c.Launcher) {
				return i18n.Err("assistant-model_pick.err_unreadable")
			}
		}
	}
	var inheritedModel string
	if l == "" {
		c, known := s.session(ctx, machine, sid)
		if known && c.SourceKind == proto.SourceRuntime {
			// Preserve existing runtime inheritance unless the main chat has its
			// own binding. That binding still passes the execution identity check.
			if p["is_main"] != true {
				return nil
			}
			record, err := s.modelRecord(ctx, purposeMain)
			if err != nil {
				return err
			}
			if record.Binding == (ModelBinding{}) {
				return nil
			}
		}
		if known && !followsSetting {
			l = c.Launcher // no launcher picked: the one this conversation runs
			if l != "" {
				p["launcher"] = l
			}
			// And the model it runs, so no pick keeps it; one that is no model id (Claude's "<synthetic>") is not.
			if _, asked := p["model"]; !asked {
				model := c.Model // older nodes only report the transcript name
				if c.RequestedModel != nil {
					model = *c.RequestedModel
				}
				if proto.ValidModelID(model) {
					p["model"], inheritedModel = model, model
				}
			}
		}
	}
	if proto.IsExternalLauncher(l) {
		return i18n.Err("external-adapter.scope_required") // a side conversation cannot inherit an old external launcher
	}
	// One picked for this message that can't run the assistant is refused, saying why. Otherwise keep the conversation's
	// binding intact: finishMainChatModel owns rediscovery and explicitly configured substitutes for a launcher that is
	// gone or no longer compatible. Replacing it with launcherNow here would bypass that policy before it can run.
	if l != "" && asked {
		if fit, refusal := s.mainChatFit(ctx, machine, l); fit == mainChatRefused {
			return refusal
		}
	}
	pickedLauncher := l != ""
	purpose := chatPurpose(p)
	if pickedLauncher {
		if err := s.applyPickedModel(ctx, p); err != nil {
			return err
		}
	} else {
		if err := preservePermissionMode(p, func() error { return s.applyModel(ctx, purpose, p) }); err != nil {
			return err
		}
	}
	if purpose == purposeMain {
		if err := s.mainDefaultExecution(ctx, machine, sid, p); err != nil {
			return err
		}
	}
	if _, err := s.finishMainChatModel(ctx, machine, purpose, p, pickedLauncher); err != nil {
		return err
	}
	err := s.validateChatSelection(ctx, machine, p, asked || l != "", picked)
	var refusal *i18n.Message
	if !picked && inheritedModel != "" && p["launcher"] == l && p["model"] == inheritedModel &&
		errors.As(err, &refusal) && refusal.Key == "assistant-models.err_selection_unlisted" {
		s.logf("[%s] %s: model %s is not in %s's list any more, using its default", machine, short(sid), inheritedModel, l)
		delete(p, "model")
		if err := s.applyPickedModel(ctx, p); err != nil {
			return err
		}
		leaveLauncherNote(ctx, i18n.T(lang, "assistant-start.model_missing", i18n.Args{"model": inheritedModel, "launcher": l}))
		return nil
	}
	return err
}

func (s *Service) resolveNewChatContext(ctx context.Context, machine string, params map[string]any, configured ModelBinding, explicitLauncher, explicitModel bool) error {
	launcher, _ := params["launcher"].(string)
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	fillPurposeContext(params, configured)
	if proto.IsExternalLauncher(launcher) || launcher == "" {
		raw, _ := json.Marshal(params["context_policy"])
		policy, err := contextpolicy.Decode(raw)
		if err != nil {
			return err
		}
		if !contextpolicy.Empty(policy) {
			return contextpolicy.Refuse(contextpolicy.Unsupported)
		}
		delete(params, "context_policy")
		return nil
	}
	if effort == "auto" {
		effort = ""
	}
	namesDefault := s.namesChatDefault(ctx, chatPurpose(params))
	if params["task_execution"] == true {
		// A fresh run owns the binding validated for this occurrence. It names only that
		// exact catalog model, with none of the permissions of a manual model pick.
		namesDefault = func(launcher, model string) bool {
			return configured.Provider == launcherProvider(launcher) && configured.Model == model
		}
	}
	return s.resolveLaunchSelection(withLauncherPurpose(ctx, "assistant"), machine, models.SelectionRequest{
		Launcher: launcher, Model: model, Effort: effort, ExplicitLauncher: explicitLauncher, ExplicitModel: explicitModel,
		NamesDefault: namesDefault,
	}, params)
}

func (s *Service) validateChatSelection(ctx context.Context, machine string, params map[string]any, explicitLauncher, explicitModel bool) error {
	launcher, _ := params["launcher"].(string)
	if launcher == "" || proto.IsExternalLauncher(launcher) {
		return nil
	}
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	if effort == "auto" {
		effort = "" // An active session can reset to its model's own effort.
	}
	selected, err := s.validateSelection(withLauncherPurpose(ctx, "assistant"), machine, models.SelectionRequest{
		Launcher: launcher, Model: model, Effort: effort, ExplicitLauncher: explicitLauncher, ExplicitModel: explicitModel,
		NamesDefault: s.namesChatDefault(ctx, chatPurpose(params)),
	})
	if err == nil && selected != "" {
		params["model"] = selected
	}
	return err
}

// preservePermissionMode runs fn against an existing conversation's send params without letting a purpose's
// configured permission_mode be injected into or overwrite the session's active permission mode.
func preservePermissionMode(p map[string]any, fn func() error) error {
	prevMode, hadMode := p["permission_mode"]
	if err := fn(); err != nil {
		return err
	}
	if hadMode {
		p["permission_mode"] = prevMode
	} else {
		delete(p, "permission_mode")
	}
	return nil
}

// sendOnPick puts conversation sid's pick into p (sendModel): its launcher, model and effort (an effort sent with the
// message wins), checked and fingerprinted like a message's pick. One that can't run on machine, or runs the other
// agent kind (launcher_kind.go), refuses the message.
func (s *Service) sendOnPick(ctx context.Context, machine, sid string, p map[string]any, pick modelPick, lang i18n.Lang) error {
	if proto.IsExternalLauncher(pick.Launcher) {
		var err error
		ctx, err = s.externalPickContext(ctx, machine, sid, pick)
		if err != nil {
			return err
		}
	} else if err := s.modelPickRefusal(ctx, machine, pick.Launcher, lang, true); err != nil {
		return err
	}
	if err := s.otherKindPick(ctx, machine, sid, pick.Launcher); err != nil {
		return err
	}
	if err := preservePermissionMode(p, func() error { return s.applyPick(ctx, p, pick) }); err != nil {
		return err
	}
	return s.validateChatSelection(ctx, machine, p, true, pick.Model != "")
}

// startedByTask: sid is a conversation a scheduled task started (origin task), also once it is no task's current
// conversation (a task's "New chat next time", a deleted task): it follows the setting like the current one, which is
// what the apps show for every conversation of that origin (#9248).
func (s *Service) startedByTask(sid string) bool {
	o, ok := s.conversationOrigins()
	return ok && o[sid].origin == OriginTask
}

// isTaskConversation: sid on machine is a scheduled task's own conversation.
func (s *Service) isTaskConversation(ctx context.Context, machine, sid string) bool {
	return slices.ContainsFunc(s.taskViews(ctx), func(t TaskView) bool { return t.RunSessionID == sid && t.RunMachineID == machine })
}

// Rename is assistant.rename: the user renames conversation p.SessionID in the app ({title?, tab_name?}). The main
// conversation has no title to change; a Codex one keeps the assistant's title (its tab is still renamed). The node
// renames; a new title is the user's from now on. An extension's (p.Extension, as the hub's auth found it) is only a
// hint (titleHinted): the hub still names a conversation it started, as it names the others.
// An active direction updates its canonical name instead, preserving the ordinary title.
func (s *Service) Rename(ctx context.Context, p RenameParams) (json.RawMessage, error) {
	params := p.Params
	if params == nil {
		params = map[string]any{}
	}
	params["session_id"] = p.SessionID
	title, _ := params["title"].(string)
	if strings.TrimSpace(title) != "" && s.isMain(ctx, p.SessionID) {
		return nil, badRequest(errRenameMain, s.lang(ctx)) // the apps show the persona there (#1313)
	}
	if c, found := s.session(ctx, p.MachineID, p.SessionID); found && !c.Assistant {
		return s.renameAgent(ctx, p, c)
	}
	if c, _ := s.session(ctx, p.MachineID, p.SessionID); c.Agent == "codex" {
		delete(params, "title") // only the assistant's title for Codex (its conversation_rename does the same)
	}
	out := json.RawMessage(`{"ok":true}`)
	if params["title"] != nil || params["tab_name"] != nil {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := s.call(cctx, p.MachineID, DeviceSessionRename, params, &out); err != nil {
			return nil, err
		}
	}
	switch {
	case strings.TrimSpace(title) == "":
	case p.Extension != "":
		s.titleHinted(p.MachineID, p.SessionID, title)
	default:
		s.titleSet(p.MachineID, p.SessionID, title, titleByUser)
	}
	return out, nil
}

// answerLanguage is the interface language (inbox summaries, titles); replyLang is what models answer in: the setting, else that.
var answerLanguage = replylang.Interface

func (s *Service) replyLang(ctx context.Context, locale string) string {
	return replylang.Resolve(s.settings(ctx).ReplyLanguage, locale)
}

func (s *Service) instructionSyncNode(machine string) bool {
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	return ok && nodes.NodeAnnounced(machine, nodeproto.InstructionSync) && nodes.NodeAnnounced(machine, nodeproto.RuleNotice)
}

func (s *Service) acceptInstructionEdit(ctx context.Context, machine, dir string, edit assistantwire.NotesEdit, acceptedFile string) error {
	notes := assistantwire.NormalizeNotes(edit.Text)
	if notes != edit.Text || len(notes) > assistantwire.MaxInstructionNoteBytes ||
		len(edit.BaseSHA256) != sha256.Size*2 || len(edit.FileSHA256) != sha256.Size*2 {
		return errors.New("invalid instruction notes proposal")
	}
	if s.store() == nil {
		return errors.New("instruction notes require a persistent profile store")
	}
	// Acknowledge only the accepted file. The next refresh will reconcile the second edit.
	if acceptedFile != "" {
		return s.instructionConflict(ctx, machine, dir, assistantwire.InstructionConflict{
			File: "AGENTS.md", Reason: "changed_during_prepare", BaseSHA256: acceptedFile, LocalSHA256: edit.FileSHA256,
		})
	}
	var current assistantwire.NotesVersion
	_, err := s.updateSettings(ctx, func(v *Settings) error {
		current = assistantwire.NotesVersion{Revision: v.NotesRevision, Text: s.notesFor(ctx, *v)}
		if err := rulefiles.CheckEdit(current, edit); err != nil {
			return err
		}
		v.Notes = &notes
		return nil
	})
	switch {
	case errors.Is(err, rulefiles.ErrNotesAlreadyCurrent):
		return nil
	case errors.Is(err, rulefiles.ErrNotesConflict):
		return s.instructionConflict(ctx, machine, dir, assistantwire.InstructionConflict{
			File: "AGENTS.md", Reason: "notes_diverged", BaseRevision: edit.BaseRevision, RemoteRevision: current.Revision,
			BaseSHA256: edit.BaseSHA256, LocalSHA256: assistantwire.InstructionSHA(notes),
			RemoteSHA256: assistantwire.InstructionSHA(assistantwire.NormalizeNotes(current.Text)),
		})
	case err != nil:
		return err
	default:
		s.settingsChanged(ctx)
		return nil
	}
}

func (s *Service) instructionConflict(ctx context.Context, machine, dir string, conflict assistantwire.InstructionConflict) error {
	args := i18n.Args{"file": path.Join(dir, conflict.File), "machine": s.machineName(machine)}
	lang := s.lang(ctx)
	var msg string
	if conflict.Reason == "notes_diverged" {
		msg = i18n.T(lang, "assistant-start.instruction_notes_diverged", args)
	} else {
		msg = i18n.T(lang, "assistant-start.instruction_file_conflict", args)
	}
	details, _ := json.Marshal(struct {
		assistantwire.InstructionConflict
		Delivered string `json:"delivered"`
	}{conflict, "none"})
	if main := s.settings(ctx).Main; main != "" {
		id := "instruction-conflict-" + assistantwire.InstructionSHA(main+"\x00"+machine+"\x00"+dir+"\x00"+string(details))
		if _, err := s.appendFeedOnce(ctx, id, main, feedNotice, "", noticeBody{Text: msg}); err != nil {
			s.logf("assistant: record instruction file conflict: %v", err)
		}
	}
	return &rpc.Error{Code: assistantwire.CodeInstructionFileConflict, Message: msg, Data: details}
}
