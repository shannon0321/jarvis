package assistant

import (
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// What stays of the secret hand-off (#3962): the answers to a hand-off card that secret_run's cards are claimed
// with (claimHandoffLocked), and the messages a person's own app sent (humanSends), which missing_reply.go reads.

// nodeAnnouncer is the devices' word on what a computer's node announced (devices.Devices).
type nodeAnnouncer interface {
	NodeAnnounced(id, capability string) bool
}

// errHandoffElsewhere: an approval of a hand-off card that did not come from a device the hub vouched for.
var errHandoffElsewhere = i18n.Err("hub-secret_handoff.approve_elsewhere")

// handoffCardWait is how long a hand-off card waits for its answer.
var handoffCardWait = 10 * time.Minute

// handoffTurnMost is the most items the node gives for one turn (node.go's page cap): a turn that long is not read.
const handoffTurnMost = 2000

// humanSends are the messages a person's own app sent into each conversation, by client_msg_id, as the hub vouched
// (SendParams.Human; a new conversation's first message is not one, #5200), with the start of their words: the node
// ties an id to the first line that begins like the text sent, so a line is the user's only when it holds those words
// too. An id counts once: for the first transcript line it was read on, never another line carrying it; and a send of
// it the hub did not vouch for, or a second one with other words, voids it. Kept a day, at most humanSendsMost per
// conversation, in memory only (a restart forgets them, and the card is shown).
type humanSends struct {
	mu sync.Mutex
	m  map[string]map[string]humanSend // session → client_msg_id → the send
}

type humanSend struct {
	words      string // the text sent, its words joined by single spaces, at most humanWordsMost bytes
	at         time.Time
	line       string // the transcript line it counted for (handoffLine), once one was read
	void       bool   // sent again by someone else, or with other words: it counts for nothing
	replyAsked bool   // the manager already tried the follow-up (missing_reply.go)
	replyOnly  bool   // an app start or legacy owner send, usable only for missing-reply recovery
}

// withoutContext is a vouched message's words, or its line's, compared without any context block: the ones the
// transcript drops from every user line, and the workspace mentions, which the app wrote one way and the manager sent
// filled in (a vouched message holds no other block, workspace_mention.go fillWorkspaces).
func withoutContext(text string) string {
	return transcript.ViewErrorsRe.ReplaceAllString(contextBlockRe.ReplaceAllString(text, ""), "")
}

// handoffLine is the transcript line an item belongs to: its id before the last "#", as the node ties a send to a line
// (node echo.go echoLineKey); "" for an item without an id.
func handoffLine(id string) string {
	if i := strings.LastIndexByte(id, '#'); i >= 0 {
		return id[:i]
	}
	return id
}

// humanWordsMost bounds the words kept of a send: enough that another's line cannot hold them by chance.
const humanWordsMost = 256

// humanWords are text's words joined by single spaces, cut to at most most bytes on a rune boundary.
func humanWords(text string, most int) string {
	w := strings.Join(strings.Fields(text), " ")
	if len(w) <= most {
		return w
	}
	cut := most
	for cut > 0 && !utf8.RuneStart(w[cut]) {
		cut--
	}
	return w[:cut]
}

const (
	humanSendsMost = 64
	humanSendsKeep = 24 * time.Hour
)

func (h *humanSends) note(session, id, text string) {
	h.record(session, id, text, false)
}

func (h *humanSends) noteForReply(session, id, text string) {
	h.record(session, id, text, true)
}

func (h *humanSends) record(session, id, text string, replyOnly bool) {
	if session == "" || id == "" {
		return
	}
	words := humanWords(withoutContext(text), humanWordsMost)
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := h.sessionLocked(session)
	if sent, ok := ids[id]; ok { // the same id again: the same message (the node sends it once), else nothing
		if sent.words != words {
			sent.void = true
		}
		sent.replyOnly = sent.replyOnly || replyOnly
		ids[id] = sent
		return
	}
	makeRoomLocked(ids, true)
	ids[id] = humanSend{words: words, at: time.Now(), replyOnly: replyOnly}
}

// voidSend: a send into session carried id, and it is not one that counts (the hub did not vouch for it, or it carries
// someone else's words). Were id one a person's app sent, it no longer counts (another author's line may carry it
// now); in a conversation with vouched sends, one not known yet is kept void while there is room, so a later vouched
// send of it does not count either. A conversation with none keeps nothing, and void ids never push out vouched ones.
func (h *humanSends) voidSend(session, id string) {
	if session == "" || id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.m[session]) == 0 {
		return
	}
	ids := h.sessionLocked(session)
	sent, ok := ids[id]
	if !ok {
		if len(ids) == 0 || !makeRoomLocked(ids, false) {
			return
		}
		sent.at = time.Now()
	}
	sent.void = true
	ids[id] = sent
}

// sessionLocked is session's sends, the stale ones dropped; a conversation not known yet first drops the
// conversations all of whose sends are stale. h.mu held.
func (h *humanSends) sessionLocked(session string) map[string]humanSend {
	now := time.Now()
	if h.m == nil {
		h.m = map[string]map[string]humanSend{}
	}
	ids := h.m[session]
	if ids == nil {
		for k, other := range h.m {
			fresh := false
			for _, sent := range other {
				if now.Sub(sent.at) <= humanSendsKeep {
					fresh = true
					break
				}
			}
			if !fresh {
				delete(h.m, k)
			}
		}
		ids = map[string]humanSend{}
		h.m[session] = ids
	}
	for k, sent := range ids {
		if now.Sub(sent.at) > humanSendsKeep {
			delete(ids, k)
		}
	}
	return ids
}

// makeRoomLocked makes room for one more in ids, which holds at most humanSendsMost: the oldest void id goes first,
// then, when vouched ones may (vouched), the oldest of all; false when there is no room. h.mu held.
func makeRoomLocked(ids map[string]humanSend, vouched bool) bool {
	if len(ids) < humanSendsMost {
		return true
	}
	oldest, oldestAt := "", time.Time{}
	for _, voidOnly := range []bool{true, false} {
		if !voidOnly && !vouched {
			break
		}
		for k, sent := range ids {
			if voidOnly && !sent.void {
				continue
			}
			if oldest == "" || sent.at.Before(oldestAt) {
				oldest, oldestAt = k, sent.at
			}
		}
		if oldest != "" {
			delete(ids, oldest)
			return true
		}
	}
	return false
}

// has: id is a send the hub vouched for into session, text (the line the node tied to it) holds its words, and line is
// the transcript line it counts for: the first one it was read on (a picture of it, picture, is tied by the id alone,
// on the same line).
func (h *humanSends) has(session, id, text string, picture bool, line string) bool {
	if session == "" || id == "" || id == firstReplySendID {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	sent, ok := h.m[session][id]
	if !ok || sent.replyOnly || !sent.matches(text, picture, line) {
		return false
	}
	if sent.line == "" {
		sent.line = line
		h.m[session][id] = sent
	}
	return true
}

func (sent humanSend) matches(text string, picture bool, line string) bool {
	return line != "" && !sent.void && time.Since(sent.at) <= humanSendsKeep &&
		(sent.line == "" || sent.line == line) &&
		(picture || strings.Contains(humanWords(withoutContext(text), 1<<20), sent.words))
}

// claimReply checks the input and records the attempt together, independently of other chats.
// The caller accepts an ID-less input only on the conversation's first transcript page.
func (h *humanSends) claimReply(session string, owner proto.Item) bool {
	id := owner.ClientMsgID
	if id == firstReplySendID {
		return false
	}
	if id == "" {
		id = firstReplySendID
	}
	line := handoffLine(owner.ID)
	h.mu.Lock()
	defer h.mu.Unlock()
	sent, ok := h.m[session][id]
	if !ok || sent.replyAsked || !sent.matches(owner.Text, false, line) {
		return false
	}
	sent.line, sent.replyAsked = line, true
	h.m[session][id] = sent
	return true
}

// handoffClaim is the approval that claimed a hand-off card, with the device the hub vouched for: the answer the
// card's tool goes by, whatever else reaches its question.
type handoffClaim struct {
	approver assistantwire.HandoffApprover
	r        proto.Resolution
	at       time.Time
}

// claimHandoffLocked records, under s.fleet.mu as hand-off card id is claimed with r, whether r is an approval from a
// device the hub vouched for. Claims left behind by a tool that stopped waiting go after an hour.
func (s *Service) claimHandoffLocked(id string, r proto.Resolution, approver *assistantwire.HandoffApprover) {
	if approver == nil || approver.DeviceID == "" || !proto.SecretHandoffApproves(r) || r.AnsweredBy != "" || r.Remembered {
		delete(s.fleet.handoffBy, id)
		return
	}
	now := time.Now()
	if s.fleet.handoffBy == nil {
		s.fleet.handoffBy = map[string]handoffClaim{}
	}
	for k, c := range s.fleet.handoffBy {
		if now.Sub(c.at) > time.Hour {
			delete(s.fleet.handoffBy, k)
		}
	}
	s.fleet.handoffBy[id] = handoffClaim{approver: *approver, r: r, at: now}
}

// takeHandoffClaim is the approval that claimed hand-off card id, and forgets it.
func (s *Service) takeHandoffClaim(id string) (handoffClaim, bool) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	c, ok := s.fleet.handoffBy[id]
	delete(s.fleet.handoffBy, id)
	return c, ok
}

// refusedWith: err is a node's or the devices' refusal with code.
func refusedWith(err error, code string) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == code
}
