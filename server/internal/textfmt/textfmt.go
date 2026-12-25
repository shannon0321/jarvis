// Package textfmt is the small text formatting the hub and the assistant (internal/assistant, a process of its own)
// both write with, for people and for models: a clip or a cut, one line, how long ago, a short id, how an agent's
// session is named and its state. One copy that both import; neither imports the other.
package textfmt

import (
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Clip is s cut to its first n runes plus an ellipsis; a string of at most n runes comes back as it is, without a copy.
func Clip(s string, n int) string {
	if head, cut := runePrefix(s, n); cut {
		return head + "…"
	}
	return s
}

// Cut is s cut to its first n runes, without an ellipsis; a string of at most n runes comes back as it is, without a
// copy.
func Cut(s string, n int) string {
	head, _ := runePrefix(s, n)
	return head
}

// ClipBytes is s within n bytes, cut between runes with an ellipsis in place of what it left off; "" when not even a
// first rune and the ellipsis fit.
func ClipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	end := n - len("…")
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	if end <= 0 {
		return ""
	}
	return s[:end] + "…"
}

// runePrefix is s's first n runes, and whether that left anything off. Ranging over s steps through the same runes as
// []rune(s) (one U+FFFD per invalid byte), so the cut lands where string([]rune(s)[:n]) puts it: a valid prefix is cut
// at its byte offset, and one with invalid bytes still has them replaced. An uncut s is kept as it is, invalid bytes
// and all.
func runePrefix(s string, n int) (string, bool) {
	if len(s) <= n { // n bytes are at most n runes
		return s, false
	}
	runes := 0
	for i := range s {
		if runes == n { // rune n+1 starts at i
			if utf8.ValidString(s[:i]) {
				return s[:i], true
			}
			return string([]rune(s[:i])), true
		}
		runes++
	}
	return s, false
}

// OneLine is s with every run of white space (line breaks among them) one space, trimmed.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// FirstNonEmpty is the first of s with more than white space in it, as given (not trimmed); "" when there is none.
func FirstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// FirstLine is the first line of s with text, without a Markdown heading's #s.
func FirstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(l, "# "))
		if l != "" {
			return l
		}
	}
	return ""
}

// Ago is how long ago t was, in words ("just now", "5 minutes ago"…); "" for the zero time.
func Ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}

// Short keeps eight hexadecimal characters after an ID's runtime prefix, if present.
func Short(id string) string {
	const digits = 8
	if prefix, body, ok := strings.Cut(id, "-"); ok && prefix != "" && len(body) >= digits {
		var decoded [digits / 2]byte
		if _, err := hex.Decode(decoded[:], []byte(body[:digits])); err == nil {
			return id[:len(prefix)+1+digits]
		}
	}
	return id[:min(len(id), digits)]
}

// StateNames are the agent states (proto.State*) as the apps say them.
var StateNames = map[string]string{
	proto.StateNeedsYou: "needs you", proto.StateWorking: "working", proto.StateUnread: "finished, unseen", proto.StateIdle: "idle",
	proto.StateOffline: "offline", proto.StateUnknown: "unknown",
}

// AgentLabel is how an agent's session is named: its title (its directory's name while it has none), under its
// herdr space and slot.
func AgentLabel(s proto.Session) string {
	title := s.Title
	if title == "" || title == "Claude Code" {
		title = path.Base(s.Cwd)
	}
	if s.SpaceName != "" {
		slot := s.SlotName
		if slot == "" || slot == title {
			return s.SpaceName + " › " + title
		}
		return s.SpaceName + " › " + slot + "「" + title + "」"
	}
	return title
}
