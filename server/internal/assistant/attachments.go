package assistant

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Attachments (#2437): pictures and files the user gave the assistant, handed to an agent on whichever computer it
// runs. task_plan and agent_send name them by number (turnAttachments): 1 is the first picture or file the owner sent
// in the turn the call is made in (assistant/turnctx), and the server finds its path, so a model never names a path
// as an attachment. A path of one written in the prompt or text counts too, where the user's own files land
// (mentionedAttachments). On the assistant's computer the paths go to the agent as they are. On another one the manager copies the
// files there first (file.chunk from the assistant's node, file.upload with dest=terminal on the agent's:
// uploads/terminal/<date>/, swept after 7 days) and the text names the copies, so a path that exists only where the
// assistant runs never reaches an agent that cannot open it. A copy that fails does not stop the hand-off: the agent
// is told which named attachment is missing.

const (
	attachmentsMost     = agentguard.AttachmentsMost
	attachmentMostBytes = proto.MaxTerminalUploadBytes
)

var (
	appUploadName = agentguard.AppUploadName
	isPicturePath = agentguard.IsPicturePath
)

// attachmentRules says which paths on the assistant's computer are the user's attachments in conversation self: under
// the node's uploads directory, Claude Code's …/<self>/images/, Antigravity's brain/<id>/.user_uploaded/, or (for a
// path a text mentions) an app upload one of the user's messages carries.
type attachmentRules struct {
	home, homeReal, uploads, self string
	said                          func() string
}

func (s *Service) attachmentRules(ctx context.Context, from, self string) attachmentRules {
	r := attachmentRules{self: self}
	if m, ok := s.fleetMachine(from); ok {
		r.home, r.homeReal = m.Home, m.HomeReal
		if m.Home != "" {
			r.uploads = stateDirOn(m.Home, m.DataDir, "uploads") + "/"
		}
	} else if d, ok := s.device(ctx, from); ok && d.Home != "" {
		r.home, r.uploads = d.Home, stateDirOn(d.Home, d.DataDir, "uploads")+"/"
	}
	var text *string
	r.said = func() string {
		if text == nil {
			t := s.userSaid(ctx, from, self)
			text = &t
		}
		return *text
	}
	return r
}

func (r attachmentRules) resolve(p string) string { return agentguard.ResolveAttachmentPath(p, r.home) }

// saved: p is where Persona, Claude Code, or Antigravity keeps the user's uploads for this conversation.
func (r attachmentRules) saved(clean string) bool {
	return agentguard.SavedAttachment(r.uploads, r.home, r.homeReal, r.self, clean)
}

// mentioned: p written in a text is taken as an attachment by itself only where the user's own files land, never any
// path the user named (a file of a repository there would be copied instead of edited where it is).
func (r attachmentRules) mentioned(p string) bool {
	clean := r.resolve(p)
	return r.saved(clean) || appUploadName.MatchString(path.Base(clean)) && strings.Contains(r.said(), p)
}

// turnAttachments are the paths of the attachments picks names, on the assistant's computer (from): n is the n-th
// picture or file the owner sent in conversation self in the turn ctx's call is made in, in the order sent. A number
// none of those has is refused, so the tool cannot move any other file between computers.
func (s *Service) turnAttachments(ctx context.Context, from, self string, picks []int) ([]string, error) {
	if len(picks) == 0 {
		return nil, nil
	}
	if len(picks) > attachmentsMost {
		return nil, fmt.Errorf("at most %d attachments", attachmentsMost)
	}
	sent := s.ownerTurnAttachments(ctx, from, self)
	if len(sent) == 0 {
		return nil, errors.New("attachments: the owner sent no picture or file in this turn, so there is none to hand on")
	}
	out := make([]string, 0, len(picks))
	var problems []error
	for _, n := range picks {
		switch {
		case n < 1 || n > len(sent):
			problems = append(problems, fmt.Errorf("attachment %d: the owner sent %d in this turn, numbered 1 to %d in the order sent", n, len(sent), len(sent)))
		case !slices.Contains(out, sent[n-1]):
			out = append(out, sent[n-1])
		}
	}
	return out, errors.Join(problems...)
}

// ownerTurnAttachments are the paths of the pictures and files the owner's messages in conversation self carry in the
// turn ctx's call is made in, in the order sent: each message as the transcript has it (its pictures as the node saved
// them), else as the app sent it, and in it every path where the user's uploads land or that names a file the app
// uploaded.
func (s *Service) ownerTurnAttachments(ctx context.Context, from, self string) []string {
	t, ok := turnctx.From(ctx)
	own := turnctx.LocalOwnerInputs(t, self)
	native := !ok || t.Conversation == self && t.Origin == ""
	if len(own) == 0 && (!native || !strings.HasPrefix(self, "agy-")) {
		return nil
	}
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(ctx, from, DeviceSessionItems, map[string]any{"session_id": self, "turns": 3, "lazy_images": true}, &res); err != nil {
		s.logf("attachments: read %s on %s: %v", self, from, err)
	}
	r := s.attachmentRules(ctx, from, self)
	if len(own) == 0 {
		row, listed := s.session(ctx, from, self)
		if !listed || row.SourceKind != proto.SourceRuntime || row.SourceInstanceID != "agy" || row.Status != proto.StatusWorking {
			return nil
		}
		return attachmentPaths(turnctx.NativeAgyOwnerText(res.Items), r, nil, false)
	}
	var out []string
	used := map[int]bool{}
	for _, o := range own {
		text := o.Text
		if i := ownerItem(res.Items, o, used); i >= 0 {
			used[i], text = true, res.Items[i].Text
		}
		out = attachmentPaths(text, r, out, true)
	}
	return out
}

func attachmentPaths(text string, r attachmentRules, out []string, appName bool) []string {
	for _, named := range agentguard.MentionedPaths(text) {
		p := r.resolve(named)
		if (r.saved(p) || appName && appUploadName.MatchString(path.Base(p))) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// ownerItem is the index in items of the owner's message o: the user item under its client_msg_id, else the latest one
// not yet used that is no message of Persona's and starts with its words; -1 when none is.
func ownerItem(items []proto.Item, o turnctx.OwnerInput, used map[int]bool) int {
	for i, it := range items {
		if it.Role == "user" && o.MessageID != "" && it.ClientMsgID == o.MessageID {
			return i
		}
	}
	words := strings.TrimSpace(o.Text)
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == "user" && !used[i] && words != "" && prompts.ItemSource(it) == nil && strings.HasPrefix(strings.TrimSpace(it.Text), words) {
			return i
		}
	}
	return -1
}

// mentionedAttachments are the user's attachments a text names by path that are not among named already.
func (s *Service) mentionedAttachments(ctx context.Context, from, self, text string, named []string) []string {
	var out []string
	var r *attachmentRules
	seen := map[string]bool{}
	for _, p := range named {
		seen[p] = true
	}
	for _, p := range agentguard.MentionedPaths(text) {
		if seen[p] || len(out) >= attachmentsMost {
			continue
		}
		seen[p] = true
		if r == nil {
			rr := s.attachmentRules(ctx, from, self)
			r = &rr
		}
		if r.mentioned(p) {
			out = append(out, p)
		}
	}
	return out
}

// userSaid is the text of the user's messages in conversation self on machine (its recent turns): where the paths of
// the files they sent are.
func (s *Service) userSaid(ctx context.Context, machine, self string) string {
	if machine == "" || self == "" {
		return ""
	}
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": self, "turns": 40, "lazy_images": true}, &res); err != nil {
		s.logf("attachments: read %s on %s: %v", self, machine, err)
		return ""
	}
	var b strings.Builder
	for _, it := range res.Items {
		if it.Role == "user" && it.Text != "" {
			b.WriteString(it.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// handedAttachments are the attachments as they reach the agent's computer.
type handedAttachments struct {
	Files, Pictures []string          // their paths there
	Missing         []string          // named ones that could not come, with why
	Copied          bool              // copied there from the assistant's computer
	moved           map[string]string // a path on the assistant's computer → its copy's, for the text
}

// handAttachments gets the named paths and those a text mentioned from the assistant's computer (from) to the agent's
// (to): the same paths on the same computer, copies on another. A mentioned one that cannot be copied (a directory,
// one too big) is left as the text has it, unlisted.
func (s *Service) handAttachments(ctx context.Context, from, to string, named, mentioned []string) handedAttachments {
	var h handedAttachments
	same := from == "" || from == to || s.sameMachine(from, to)
	if same {
		for _, p := range named {
			h.add(p, isPicturePath(p))
		}
		return h
	}
	h.Copied = true
	for i, p := range append(append([]string(nil), named...), mentioned...) {
		at, picture, err := s.copyAttachment(ctx, from, to, p)
		if err != nil {
			if i < len(named) {
				h.Missing = append(h.Missing, i18n.T(s.lang(ctx), "assistant-attachments.missing_detail", i18n.Args{"path": p, "error": err.Error()}))
			}
			continue
		}
		if h.moved == nil {
			h.moved = map[string]string{}
		}
		h.moved[p] = at
		h.add(at, picture)
	}
	return h
}

func (h *handedAttachments) add(p string, picture bool) {
	if picture {
		h.Pictures = append(h.Pictures, p)
	} else {
		h.Files = append(h.Files, p)
	}
}

// copyAttachment copies p from one computer into the other's uploads/terminal and says where it is and whether it is a
// picture.
func (s *Service) copyAttachment(ctx context.Context, from, to, p string) (string, bool, error) {
	name, mime, data, err := s.readAttachment(ctx, from, p)
	if err != nil {
		return "", false, err
	}
	at, err := s.uploadBytesInto(ctx, to, name, data, "terminal")
	if err != nil {
		return "", false, err
	}
	return at, strings.HasPrefix(mime, "image/") || isPicturePath(p), nil
}

// text is what ends the agent's message: the files, what is missing and the pictures (prompts/assistant/task_attachments).
func (h handedAttachments) text() string {
	if len(h.Files)+len(h.Missing)+len(h.Pictures) == 0 {
		return ""
	}
	return prompts.RenderTaskAttachments(prompts.TaskAttachments{Files: h.Files, Missing: h.Missing, Pictures: h.Pictures, Copied: h.Copied})
}

// said is what the tool's answer adds: how many went and which did not.
func (h handedAttachments) said() string {
	n := len(h.Files) + len(h.Pictures)
	if n == 0 && len(h.Missing) == 0 {
		return ""
	}
	out := fmt.Sprintf(" Attachments: %d handed", n)
	if h.Copied && n > 0 {
		out += " (copied to the agent's computer; the text names the copies)"
	}
	if len(h.Missing) > 0 {
		out += "; not handed: " + strings.Join(h.Missing, "; ")
	}
	return out + "."
}

// withAttachments is text with each copied path named by its copy, ended by the attachments' part.
func withAttachments(text string, h handedAttachments) string {
	for from, to := range h.moved {
		text = strings.ReplaceAll(text, from, to)
	}
	if a := h.text(); a != "" {
		return text + "\n\n" + a
	}
	return text
}

// readAttachment reads a file on machine whole, in file.chunk's pieces (as the hub's downloads read one), refusing one
// over attachmentMostBytes before any of it is read.
func (s *Service) readAttachment(ctx context.Context, machine, p string) (name, mime string, data []byte, err error) {
	var head proto.FileChunk
	if err := s.call(ctx, machine, "file.chunk", proto.FileChunkRequest{Path: p}, &head); err != nil {
		return "", "", nil, err
	}
	if head.Size > attachmentMostBytes {
		return "", "", nil, fmt.Errorf("over %d MB", attachmentMostBytes>>20)
	}
	data = make([]byte, 0, head.Size)
	for int64(len(data)) < head.Size {
		var c proto.FileChunk
		req := proto.FileChunkRequest{Path: p, Offset: int64(len(data)), Length: proto.FileDownloadChunkBytes, Revision: head.Revision}
		if err := s.call(ctx, machine, "file.chunk", req, &c); err != nil {
			return "", "", nil, err
		}
		if len(c.Data) == 0 {
			return "", "", nil, fmt.Errorf("the file ended early")
		}
		data = append(data, c.Data...)
	}
	name = head.Name
	if name == "" {
		name = path.Base(p)
	}
	return name, head.Mime, data, nil
}
