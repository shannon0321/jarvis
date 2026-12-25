package peer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Claude Code's peer inbox (read from its 2.1.308 bundle; 2.1.291 is the same
// "The peer inbox"): every interactive claude since 2.1.29x listens on a local socket for messages other Claude
// sessions send it (SendMessage), and names it in its sessions/<pid>.json as messagingSocketPath, with peerProtocol 1.
// On Windows it is a named pipe, \\.\pipe\LOCAL\cc-msg-<32 hex>; on macOS and Linux a unix socket,
// $XDG_RUNTIME_DIR/cc-socks/<pid>.sock or /tmp/cc-socks-<uid>/<pid>.sock.
//
// The wire is one JSON object per line, written by the sender and never answered on the connection: the sender writes
// its lines and closes. The first line may be {"type":"auth","token":"<peerToken>"}; on Windows it must be (an inbox
// there drops a connection whose first line is not a good auth line). The token is in <config dir>/sessions/
// <pid>.<sha256 of the canonical socket path>.key, a small JSON file only this user may read: {"peerToken": 32 hex,
// "procStartFt" / "procStart", "pidDomain"}. A message is {"type":"user","message":{"role":"user","content":"…"}}
// with optional msgV (1), msg_id (a uuid), priority ("next", the default; "now" or "later"), from ("uds:<socket>",
// the sender's own inbox) and session_id (when set and not the session's, the line is dropped).
//
// The content is what the model reads, after Claude Code's own line "Another Claude session sent a message:" and its
// warning that a peer is not the user. A Claude sender wraps the body in <cross-session-message from=… from-session=…
// hop-chain=… from-name=… from-mode=… from-plugin=…> (attributes in that order, each optional; 2.1.326); the session
// takes the sender's name, its mode and the body from that envelope into the transcript line's origin, and a message
// without one is written with neither (transcript/peer.go peerMessage then has nothing to show). So the node wraps it
// too, named "Persona" (peerSender), with no from (it has no inbox of its own) and with from-mode only as peerAttest says:
// the class of whoever's words it carries, never one chosen to suit the receiver.
//
// What the session does with it is its own business, and the sender is not told: it may take it (queued: run as a
// turn when the session rests, absorbed at the next tool boundary while it works), hold it for the person at the
// computer to approve (from-mode below; Claude Code's crossSessionInbound setting can say accept, hold or refuse
// instead), refuse it, or drop it (rate limit, the same body as the last within 30 s, a full queue). Receipts go back
// only to a sender's own inbox. So a send is
// observed in the transcript. Desktop delivery tracks the native message ID instead of matching a text prefix.
//
// from-mode is the sender's permission-mode class, "bypass" or "prompting" (2.1.326, read from its bundle). The session
// puts itself in a class too: bypass in bypassPermissions (and in plan mode entered with bypass available), prompting
// otherwise. A message whose sender states the session's own class is taken; one that states the other class is held
// (mode-mismatch); one that states none is taken by a prompting session and held by a bypass one (no-mode-asserted).

const (
	// Version is the only messagingSocketPath protocol the node speaks (sessions/<pid>.json peerProtocol).
	Version = 1
	// LineLimit is the inbox's line cap (1 MiB, characters): a longer line drops the connection.
	LineLimit = 1 << 20
	// peerDialWait bounds connecting and the inbox reading the line.
	peerDialWait = 5 * time.Second
	// peerKeyMax: a key file is a few hundred bytes; Claude Code reads at most 4 KiB of one.
	peerKeyMax = 4 << 10
	// peerSender is the name the node signs its messages with (the envelope's from-name, the chat's "From"); the
	// transcript reader takes the user's words out of a message signed so.
	peerSender = transcript.PersonaPeer
	// peerTag is Claude Code's envelope for a message from another session.
	peerTag = "cross-session-message"
)

const (
	Unsupported = "peer_unsupported"
	Unreachable = "peer_unreachable"
	TooLong     = "peer_too_long"
)

type Endpoint struct {
	PID      int
	Socket   string
	Protocol int
	KeyDir   string
}

type Message struct {
	ID, Session, Text, Priority, Language, FromMode string
	Source                                          bool
}

// Refusal is why a send through the inbox was refused before anything reached the session: code (peer_*) and what
// the node says, in Chinese as the node's other refusals (the hub localizes by code, rpc-errors.peer_*).
type Refusal struct {
	Code, Message string
	Cause         error
}

func (e *Refusal) Error() string {
	if e.Cause != nil {
		return e.Message + "（" + e.Cause.Error() + "）"
	}
	return e.Message
}

func (e *Refusal) Unwrap() error { return e.Cause }

const (
	NoInboxMessage     = "这个 Claude 没有开放会话之间的消息通道（它的版本太旧，或这项功能在那边关着）：在电脑上接着用它。这次没有发送。"
	peerProtocolMsg    = "这个 Claude 的消息通道版本 Persona 不认识：在电脑上接着用它，或更新 Persona。这次没有发送。"
	peerPlatformMsg    = "这台电脑上连不了这个 Claude 的消息通道：在电脑上接着用它。这次没有发送。"
	peerKeyMsg         = "找不到这个 Claude 的消息通道钥匙（它可能刚重启或正在退出）：稍后再发，或在电脑上接着用它。这次没有发送。"
	UnreachableMessage = "连不上这个 Claude 的消息通道（它可能刚退出）：稍后再发，或在电脑上接着用它。这次没有发送。"
	peerTooLongMsg     = "消息太长，会话之间的消息通道一次放不下：分成几条发。这次没有发送。"
	peerWriteBrokeMsg  = "给这个 Claude 的消息写到一半连接断了，不知道它收到没有：先在电脑上看一眼再决定要不要重发。"
)

// Send writes the native message. A successful write does not confirm that Claude accepted it.
func (p Endpoint) Send(ctx context.Context, m Message, reserve func() error) error {
	if p.Socket == "" {
		return &Refusal{Code: Unsupported, Message: NoInboxMessage}
	}
	if p.Protocol != Version {
		return &Refusal{Code: Unsupported, Message: peerProtocolMsg, Cause: fmt.Errorf("peerProtocol %d", p.Protocol)}
	}
	if !peerPathUsable(p.Socket) {
		return &Refusal{Code: Unsupported, Message: peerPlatformMsg}
	}
	token, err := peerToken(p)
	if err != nil {
		if AuthRequired {
			return &Refusal{Code: Unreachable, Message: peerKeyMsg, Cause: err}
		}
		token = "" // auth is optional on this platform: an inbox whose key file is missing takes the line without it
	}
	msg, err := message(m)
	if err != nil {
		return &Refusal{Code: Unsupported, Message: NoInboxMessage, Cause: err}
	}
	var buf []byte
	if token != "" {
		auth, _ := json.Marshal(map[string]string{"type": "auth", "token": token})
		buf = append(append(buf, auth...), '\n')
	}
	buf = append(append(buf, msg...), '\n')
	if len(buf) > LineLimit {
		return &Refusal{Code: TooLong, Message: peerTooLongMsg}
	}
	dctx, cancel := context.WithTimeout(ctx, peerDialWait)
	defer cancel()
	conn, err := dialPeer(dctx, p.Socket)
	if err != nil {
		return &Refusal{Code: Unreachable, Message: UnreachableMessage, Cause: err}
	}
	defer conn.Close()
	if reserve != nil {
		if err := reserve(); err != nil {
			return err
		}
	}
	_ = conn.SetWriteDeadline(time.Now().Add(peerDialWait))
	if _, err := conn.Write(buf); err != nil {
		return fmt.Errorf("%s: %w", peerWriteBrokeMsg, err)
	}
	// Until the inbox read it: on a pipe, a flush returns once the other end read everything; on a socket, its end
	// closing after ours (peerFinish).
	if err := peerFinish(conn, peerDialWait); err != nil {
		return fmt.Errorf("%s: %w", peerWriteBrokeMsg, err)
	}
	return nil
}

func message(m Message) ([]byte, error) {
	msgID := m.ID
	if msgID == "" {
		msgID = NewMessageID()
	}
	if strings.TrimSpace(m.Text) == "" {
		return nil, errors.New("empty message")
	}
	body := m.Text
	if !m.Source {
		body = prompts.RenderPeerMessage(prompts.PeerMessage{Language: m.Language, Text: m.Text})
	}
	return marshalNoEscape(map[string]any{
		"type":       "user",
		"message":    map[string]string{"role": "user", "content": Envelope(body, m.FromMode)},
		"priority":   m.Priority,
		"msgV":       1,
		"msg_id":     msgID,
		"uuid":       msgID,
		"session_id": m.Session,
	})
}

// Envelope wraps text as a Claude sender does: the tag on its own lines around the body, with the body's own
// closing tags made inert (</… becomes <\/…, as Claude Code's stt does), which Claude Code checks by writing the
// envelope again; from-mode follows from-name when fromMode is set, the order Claude Code writes and parses them in.
func Envelope(text, fromMode string) string {
	attrs := ` from-name="` + peerSender + `"`
	if fromMode != "" {
		attrs += ` from-mode="` + fromMode + `"`
	}
	return "<" + peerTag + attrs + ">" + "\n" + peerCloseRe.ReplaceAllString(text, `<\$1`) + "\n</" + peerTag + ">"
}

var peerCloseRe = lazyre.New(`(?i)<(/` + peerTag + `)`)

// marshalNoEscape is json.Marshal without HTML escaping (<, >, & as they are, as JavaScript writes them).
func marshalNoEscape(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// NewMessageID is a random uuid (version 4), the shape Claude Code checks msg_id against.
func NewMessageID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// peerPipeRe is a Windows named pipe path as Claude Code takes one: \\.\pipe\<name> or \\.\pipe\LOCAL\<name>.
var peerPipeRe = lazyre.New(`(?i)^[\\/]{2}[.?][\\/]pipe[\\/](?:(LOCAL)[\\/])?([^\\/]+)$`)

// KeyName is the key file's name for the inbox at socket, as Claude Code derives it: the sha256 (hex) of the
// canonical path — for a pipe \\.\pipe\ and its name (with LOCAL\ when it has it) in lower case, for a socket the
// absolute path — after the pid. "" for a path Claude Code would not name a key for.
func KeyName(pid int, socket string) string {
	var canon string
	if m := peerPipeRe.FindStringSubmatch(socket); m != nil {
		name := m[2]
		if name == "." || name == ".." || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return ""
		}
		if m[1] != "" {
			name = "LOCAL\\" + name
		}
		canon = `\\.\pipe\` + strings.ToLower(name)
	} else {
		if slices.Contains(strings.Split(filepath.ToSlash(socket), "/"), "..") || !filepath.IsAbs(socket) {
			return ""
		}
		canon = filepath.Clean(socket)
	}
	sum := sha256.Sum256([]byte(canon))
	return strconv.Itoa(pid) + "." + hex.EncodeToString(sum[:]) + ".key"
}

// peerToken reads the inbox's token from its key file next to the claude's sessions/<pid>.json.
func peerToken(p Endpoint) (string, error) {
	name := KeyName(p.PID, p.Socket)
	if name == "" {
		return "", errors.New("no key name for this socket path")
	}
	f, err := os.Open(filepath.Join(p.KeyDir, name))
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, peerKeyMax+1))
	if err != nil {
		return "", err
	}
	if len(b) > peerKeyMax {
		return "", errors.New("key file too large")
	}
	var k struct {
		PeerToken string `json:"peerToken"`
	}
	if err := json.Unmarshal(b, &k); err != nil {
		return "", err
	}
	if !peerTokenRe.MatchString(k.PeerToken) {
		return "", errors.New("key file has no token")
	}
	return k.PeerToken, nil
}

var peerTokenRe = lazyre.New(`^[0-9a-f]{32}$`)

// Reachable reports whether the Claude inbox looks usable from here — a path this platform dials, the protocol the node
// speaks, and (where the inbox requires it) a key file. It opens nothing: a session's capabilities say "send" only
// when this holds, and a send still reports what actually happened.
func (p Endpoint) Reachable() bool {
	if p.Socket == "" || p.Protocol != Version || !peerPathUsable(p.Socket) {
		return false
	}
	if !AuthRequired {
		return true
	}
	_, err := peerToken(p)
	return err == nil
}

// ReceiptNeedle is the first words of text as the envelope carries them (closing tags made inert, Envelope): at
// most 40 runes, to the end of its first line; "" when there is nothing to look for.
func ReceiptNeedle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(peerCloseRe.ReplaceAllString(text, `<\$1`)), "\n")
	r := []rune(strings.TrimSpace(line))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}
