package shellcmd

import "strings"

// BashAliases is `alias -p` (`alias name='value'`, one a line) as zsh's records: name US word US … RS, the words of
// the value split and unquoted the way the shell would, separators (; && || | &) words of their own.
func BashAliases(out string) string {
	var b strings.Builder
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "alias ")
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, "-- ")
		name, value, ok := strings.Cut(rest, "=")
		if !ok || name == "" {
			continue
		}
		raw := Words(value)
		if len(raw) != 1 {
			continue
		}
		b.WriteString(name)
		b.WriteByte('\x1f')
		for _, w := range Words(raw[0]) {
			b.WriteString(w)
			b.WriteByte('\x1f')
		}
		b.WriteByte('\x1e')
	}
	return b.String()
}

// Words splits s into words as a POSIX shell would before expanding anything: blanks separate, quotes and
// backslashes are removed, and an unquoted ; & | && || is a word of its own. Nothing is expanded or run.
func Words(s string) []string {
	var words []string
	var cur strings.Builder
	in := false
	flush := func() {
		if in {
			words = append(words, cur.String())
			cur.Reset()
			in = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			flush()
		case c == '\'':
			in = true
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				cur.WriteString(s[i+1:])
				i = len(s)
				continue
			}
			cur.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			in = true
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					i++
				}
				cur.WriteByte(s[i])
			}
		case c == '\\':
			in = true
			if i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			}
		case c == ';' || c == '&' || c == '|':
			flush()
			op := string(c)
			if c != ';' && i+1 < len(s) && s[i+1] == c {
				op += string(c)
				i++
			}
			words = append(words, op)
		default:
			in = true
			cur.WriteByte(c)
		}
	}
	flush()
	return words
}
