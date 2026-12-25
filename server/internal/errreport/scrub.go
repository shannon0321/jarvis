// Package errreport is the generic error and crash reporting of Persona: the
// reports of the hub, the manager and the apps are trimmed, scrubbed, fingerprinted, deduplicated and rate limited
// here before an extension with an error_reports contribution is given them. Nothing here knows where they go.
package errreport

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

// Limits of one report (longer is cut, more is dropped), as the schema says (ErrorReport).
const (
	MessageMost    = 1024
	ValueMost      = 1024
	NameMost       = 256
	ExceptionsMost = 5
	FramesMost     = 64
	CrumbsMost     = 30
	CrumbMost      = 200
	TagsMost       = 16
	TagValueMost   = 64
	FieldMost      = 64
)

// Redacted stands in for what scrubbing took out.
const Redacted = "<redacted>"

// Scrubber takes out of a report what must never leave: user content, secrets, user names in paths, machine names,
// addresses. Names are the machine names and host names to hide (the hub's own, the user's computers).
type Scrubber struct {
	names []string
	homes []string // this computer's home directory, as named and with its links followed, longest first
}

// NewScrubber hides these machine names and host names (case-insensitive; short ones are left: "a" is no name), and
// this computer's own home directory wherever it is.
func NewScrubber(names ...string) *Scrubber {
	s := &Scrubber{homes: homeDirs()}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if utf8.RuneCountInString(n) < 3 || slices.Contains(s.names, strings.ToLower(n)) {
			continue
		}
		s.names = append(s.names, strings.ToLower(n))
		// a host name's first label is the machine's name too ("box" of "box.example.com")
		if i := strings.IndexByte(n, '.'); i >= 3 && !slices.Contains(s.names, strings.ToLower(n[:i])) {
			s.names = append(s.names, strings.ToLower(n[:i]))
		}
	}
	// longest first: "box.example.com" goes before "box"
	slices.SortFunc(s.names, func(a, b string) int { return len(b) - len(a) })
	return s
}

var (
	email = lazyre.New(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	// URLs keep scheme and path; the host, the user info, the query and the fragment go.
	urlRe = lazyre.New(`\b([a-zA-Z][a-zA-Z0-9+.\-]{1,15})://([^/\s"'<>]*)([^\s"'<>?#]*)(\?[^\s"'<>#]*)?(#[^\s"'<>]*)?`)
	ipv4  = lazyre.New(`\b(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}(:\d{1,5})?\b`)
	// IPv6: one or more groups, a ::, and any number of groups (a form ending in :: has no word boundary to end on,
	// hence its own alternative); or at least five groups (so 12:30:45 times are not addresses). The :: forms go
	// first: the five-group form also matches the groups before a ::, and would leave the rest behind.
	ipv6 = lazyre.New(`(?i)\[?\b([0-9a-f]{1,4}:){1,7}(:[0-9a-f]{1,4}){1,6}\b\]?|\[?\b([0-9a-f]{1,4}:){1,7}:\]?|\[?\b([0-9a-f]{1,4}:){4,7}[0-9a-f]{1,4}\b\]?|\[?::ffff:[0-9.]+\]?|\[::1\]`)
	// the user's name in home directories: /Users/x/ and /home/x/ (below one mount too, /srv/home/x/), /root,
	// C:\Users\x\
	homeDir = lazyre.New(`(?i)((?:/[^/\\\s"'<>:]+)?/(?:Users|home)/|/root\b|[A-Z]:\\Users\\|[A-Z]:/Users/)([^/\\\s"'<>]*)`)
	// quoted spans: what errors carry of the user's content most often. A quoted body may span lines (a message the
	// user wrote); only the single-quote form stays on one line, so apostrophes in prose do not pair across lines.
	quoted = lazyre.New("\"[^\"]*\"|“[^”]*”|「[^」]*」|『[^』]*』|`[^`]*`|'[^'\\n]{2,}'")
)

// Text scrubs one string of a report.
func (s *Scrubber) Text(v string) string {
	if v == "" {
		return v
	}
	v = strings.ToValidUTF8(v, "")
	v = urlRe.ReplaceAllStringFunc(v, func(m string) string {
		p := urlRe.FindStringSubmatch(m)
		return p[1] + "://<host>" + p[3]
	})
	for _, home := range s.homes { // first: a path segment can look like a secret to what follows
		v = replaceDir(v, home)
	}
	v = redact.Strict(v, Redacted)
	v = email.ReplaceAllString(v, "<email>")
	v = homeDir.ReplaceAllString(v, "~")
	v = ipv6.ReplaceAllString(v, "<ip>")
	v = ipv4.ReplaceAllString(v, "<ip>")
	for _, n := range s.names {
		v = replaceFold(v, n, "<machine>")
	}
	return v
}

// Message scrubs a message or an exception's value: Text, and quoted spans become "<redacted>" (an error that
// quotes what the user wrote must not carry it).
func (s *Scrubber) Message(v string) string {
	v = quoted.ReplaceAllString(v, `"`+Redacted+`"`)
	return s.Text(v)
}

// homeDirs are the home directory as the OS names it and with its links followed (another volume may hold it).
func homeDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	dirs := []string{filepath.Clean(home)}
	if real, err := filepath.EvalSymlinks(home); err == nil && real != dirs[0] {
		dirs = append(dirs, real)
	}
	dirs = slices.DeleteFunc(dirs, func(dir string) bool { return filepath.Dir(dir) == dir }) // never a root
	slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) })
	return dirs
}

// replaceDir puts "~" for every dir in s that stands as a whole path, not inside a longer name or path.
func replaceDir(s, dir string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, dir)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(dir)
		if i > 0 && nameByte(s[i-1]) || continuesName(s, end) {
			b.WriteString(s[:end])
		} else {
			b.WriteString(s[:i])
			b.WriteString("~")
		}
		s = s[end:]
	}
}

// continuesName: the path goes on within the same name at i ("sam" in "samson", "sam.old"; not in "sam." at an end).
func continuesName(s string, i int) bool {
	if i < len(s) && s[i] == '.' {
		i++
	}
	return i < len(s) && nameByte(s[i])
}

func nameByte(c byte) bool {
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

// replaceFold replaces every case-insensitive match of old (lowercase, as strings.ToLower gives it) in s. The match
// runs on the lowercase of s. A rune whose lowercase has another byte length (U+0130, the Kelvin sign) shifts the
// lowercase against s, so outside ASCII every lowercase byte keeps where its rune starts in s.
func replaceFold(s, old, repl string) string {
	if old == "" {
		return s
	}
	lower := strings.ToLower(s)
	if !strings.Contains(lower, old) {
		return s
	}
	var from []int // from[j] is where the rune of lower[j] starts in s; nil for ASCII, where both line up byte for byte
	if !isASCII(s) {
		lower, from = foldMap(s)
	}
	at := func(j int) int { // where lower[j:] starts in s
		if from == nil {
			return j
		}
		return from[j]
	}
	var b strings.Builder
	done, next := 0, 0 // done: s is written up to here; next: lower is searched from here
	for {
		i := strings.Index(lower[next:], old)
		if i < 0 {
			b.WriteString(s[done:])
			return b.String()
		}
		i += next
		b.WriteString(s[done:at(i)])
		b.WriteString(repl)
		next = i + len(old)
		done = at(next)
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// foldMap lowercases s rune by rune as strings.ToLower does, and keeps from[j], the offset in s of the rune that gave
// lower[j] (from[len(lower)] is len(s)).
func foldMap(s string) (lower string, from []int) {
	var b strings.Builder
	b.Grow(len(s))
	from = make([]int, 0, len(s)+1)
	for i, r := range s { // an invalid byte comes as utf8.RuneError and is written as U+FFFD, as strings.ToLower does
		n, _ := b.WriteRune(unicode.ToLower(r))
		for range n {
			from = append(from, i)
		}
	}
	return b.String(), append(from, len(s))
}

// Report scrubs and trims r in place: every string a person or a machine could be told by; ids, enums and numbers
// are checked by Normalize.
func (s *Scrubber) Report(r *wire.ErrorReport) {
	r.Message = cut(s.Message(r.Message), MessageMost)
	r.Release = cut(s.Text(r.Release), FieldMost)
	r.Build = cut(s.Text(r.Build), FieldMost)
	r.Commit = cut(s.Text(r.Commit), FieldMost)
	r.OS = cut(s.Text(r.OS), 32)
	r.OSVersion = cut(s.Text(r.OSVersion), FieldMost)
	r.DeviceModel = cut(s.Text(r.DeviceModel), FieldMost)
	if len(r.Exceptions) > ExceptionsMost {
		r.Exceptions = r.Exceptions[len(r.Exceptions)-ExceptionsMost:] // the innermost cause is last: keep it
	}
	for i := range r.Exceptions {
		e := &r.Exceptions[i]
		e.Type = cut(s.Text(e.Type), NameMost)
		e.Value = cut(s.Message(e.Value), ValueMost)
		if len(e.Frames) > FramesMost {
			e.Frames = e.Frames[len(e.Frames)-FramesMost:] // innermost last: the frames nearest the error stay
		}
		for j := range e.Frames {
			f := &e.Frames[j]
			f.Function = cut(s.Text(f.Function), NameMost)
			f.Module = cut(s.Text(f.Module), NameMost)
			f.File = cut(s.Text(f.File), NameMost)
			f.Line, f.Column = max(f.Line, 0), max(f.Column, 0)
		}
	}
	if len(r.Breadcrumbs) > CrumbsMost {
		r.Breadcrumbs = r.Breadcrumbs[len(r.Breadcrumbs)-CrumbsMost:]
	}
	for i := range r.Breadcrumbs {
		c := &r.Breadcrumbs[i]
		c.Category = cut(s.Text(c.Category), 64)
		c.Message = cut(s.Message(c.Message), CrumbMost)
		c.Level = crumbLevel(c.Level)
		c.Time = crumbTime(c.Time)
	}
	if len(r.Tags) > 0 {
		tags := map[string]string{}
		for _, k := range slices.Sorted(mapKeys(r.Tags)) {
			if len(tags) == TagsMost || !tagKey.MatchString(k) {
				continue
			}
			tags[k] = cut(s.Message(r.Tags[k]), TagValueMost)
		}
		r.Tags = tags
	}
}

// crumbLevels are the levels a breadcrumb may have; any other value is dropped, so the field never carries free text.
var crumbLevels = []string{"debug", "info", "warning", "error", "fatal"}

func crumbLevel(v string) string {
	if v = strings.ToLower(v); slices.Contains(crumbLevels, v) {
		return v
	}
	return ""
}

// crumbTime keeps a breadcrumb's time only as an RFC 3339 time, in UTC; anything else is dropped.
func crumbTime(v string) string {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

var tagKey = lazyre.New(`^[a-z][a-z0-9_.]{0,31}$`)

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// cut keeps at most n bytes of v, on a rune boundary.
func cut(v string, n int) string {
	if len(v) <= n {
		return v
	}
	for n > 0 && !utf8.RuneStart(v[n]) {
		n--
	}
	return v[:n]
}
