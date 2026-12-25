package assetrecovery

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

var (
	reReqwestForURL = lazyre.New(`(?i)\bfor\s+url\s*\(\s*https?://[^\s\)]+\s*\)`)
	// Strips HTTP client request-target error trailers such as
	// ", url: http://127.0.0.1:8790/v1/responses" at the end of an error line.
	reTrailingRequestURL = lazyre.New(`(?i)(?:,\s*|;\s*|\(\s*)url\s*:\s*https?://(?:\[[0-9a-fA-F:.%]+\][^\s,;)\]"'<>]*|[^\s,;)\]"'<>]+)(?:\s*,\s*(?:request[-_ ]?id|trace[-_ ]?id|cf-ray|x-request-id)\s*:\s*[^\s,;)\]"'<>]+)*\s*\)?\s*$`)
	reEmbeddedURL        = lazyre.New(`(?i)\b(?:https?|wss?|ftp|file)://[^\s"'<>]+`)
	reDefangedSummary    = lazyre.New(`^redacted (?:resource|identifier)(?: \((?:type=[a-z]{2,16}(?:, tail=\.\.\.[^\s<>'"()/\\]{2,4})?|tail=\.\.\.[^\s<>'"()/\\]{2,4})\))?$`)
)

type extractedEntity struct {
	raw      string
	baseURL  string
	defanged string
	isURL    bool
}

// stripRequestTargetURLs removes HTTP client request-target URL error wrappers
// and line-ending ", url: http(s)://..." trailers before running entity
// extraction regexes so local/remote gateway endpoints are not misclassified
// as restricted assets.
func stripRequestTargetURLs(turnError string) string {
	lines := strings.Split(turnError, "\n")
	for i, line := range lines {
		cleaned := reReqwestForURL.ReplaceAllString(line, "for url")
		cleaned = reTrailingRequestURL.ReplaceAllString(cleaned, "")
		lines[i] = cleaned
	}
	return strings.Join(lines, "\n")
}

func defangCandidate(raw string) (extractedEntity, bool) {
	cleaned := textfmt.Clip(textfmt.OneLine(raw), maxEntityRunes)
	if cleaned == "" {
		return extractedEntity{}, false
	}
	if reDefangedSummary.MatchString(cleaned) {
		return extractedEntity{defanged: cleaned}, true
	}

	trimmed := trimEntityPunctuation(cleaned)
	if trimmed == "" {
		return extractedEntity{}, false
	}

	if u, urlRaw, ok := extractExplicitURL(trimmed); ok {
		if shouldIgnoreURL(u) {
			return extractedEntity{}, false
		}
		return extractedEntity{
			raw:      urlRaw,
			baseURL:  baseURLWithoutQuery(u),
			defanged: defangURL(u),
			isURL:    true,
		}, true
	}

	if u, ok := parseSchemelessURL(trimmed); ok {
		if shouldIgnoreURL(u) {
			return extractedEntity{}, false
		}
		return extractedEntity{
			raw:      trimmed,
			baseURL:  schemelessBaseWithoutQuery(trimmed),
			defanged: defangURL(u),
			isURL:    true,
		}, true
	}

	if isLocalOrLoopbackHost(trimmed) {
		return extractedEntity{}, false
	}

	return extractedEntity{
		raw:      trimmed,
		defanged: defangIdentifier(trimmed),
		isURL:    false,
	}, true
}

func extractExplicitURL(s string) (*url.URL, string, bool) {
	candidate := ""
	if hasURLScheme(s) && !strings.ContainsAny(s, " \t\r\n") {
		candidate = s
	} else if match := reEmbeddedURL.FindString(s); match != "" {
		candidate = trimEntityPunctuation(match)
	}
	if candidate == "" {
		return nil, "", false
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Scheme == "" {
		return nil, "", false
	}
	return u, candidate, true
}

func hasURLScheme(s string) bool {
	idx := strings.Index(s, "://")
	if idx <= 0 {
		return false
	}
	for i := 0; i < idx; i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func parseSchemelessURL(s string) (*url.URL, bool) {
	if s == "" || strings.ContainsAny(s, " \t\r\n") || strings.Contains(s, "://") {
		return nil, false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") {
		return nil, false
	}
	hostPort := s
	if idx := strings.IndexAny(hostPort, "/?#"); idx >= 0 {
		hostPort = hostPort[:idx]
	}
	host := stripPortAndBrackets(hostPort)
	if host == "" {
		return nil, false
	}
	if isLocalOrLoopbackHost(host) {
		u, err := url.Parse("http://" + s)
		if err != nil {
			return nil, false
		}
		return u, true
	}
	if !strings.Contains(s, "/") || !looksLikeHost(host) {
		return nil, false
	}
	u, err := url.Parse("https://" + s)
	if err != nil || u.Hostname() == "" {
		return nil, false
	}
	return u, true
}

func shouldIgnoreURL(u *url.URL) bool {
	if u == nil {
		return true
	}
	if strings.EqualFold(u.Scheme, "file") {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return true
	}
	return isLocalOrLoopbackHost(host)
}

func isLocalOrLoopbackHost(raw string) bool {
	h := stripPortAndBrackets(raw)
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if zone := strings.IndexByte(h, '%'); zone >= 0 {
		h = h[:zone]
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}

func stripPortAndBrackets(hostPort string) string {
	s := strings.TrimSpace(hostPort)
	if s == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return s[1 : len(s)-1]
	}
	return s
}

func looksLikeHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		_ = ip
		return true
	}
	if !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-'
			if !ok {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	for i := 0; i < len(tld); i++ {
		c := tld[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func defangURL(u *url.URL) string {
	parts := strings.Split(strings.TrimSpace(u.Path), "/")
	segs := make([]string, 0, len(parts))
	for _, seg := range parts {
		if trimmed := strings.TrimSpace(seg); trimmed != "" {
			segs = append(segs, trimmed)
		}
	}

	var category, idSeg string
	switch len(segs) {
	case 0:
		idSeg = queryEntityID(u.Query())
	case 1:
		if qid := queryEntityID(u.Query()); qid != "" {
			if cat, ok := normalizeCategory(segs[0]); ok {
				category = cat
			}
			idSeg = qid
		} else {
			idSeg = segs[0]
		}
	default:
		idIdx := len(segs) - 1
		if len(segs) >= 3 && isTrailingActionSegment(segs[idIdx]) && !isSimpleCategoryWord(segs[idIdx-1]) {
			idIdx--
		}
		idSeg = segs[idIdx]
		if idIdx > 0 {
			if cat, ok := normalizeCategory(segs[idIdx-1]); ok {
				category = cat
			}
		}
	}

	return formatDefanged("resource", category, shortTail(idSeg))
}

func defangIdentifier(id string) string {
	var category string
	target := id
	if sep := strings.LastIndexAny(id, ":/"); sep > 0 && sep < len(id)-1 {
		prefix := id[:sep]
		suffix := strings.TrimSpace(id[sep+1:])
		if lastPrefixSep := strings.LastIndexAny(prefix, ":/"); lastPrefixSep >= 0 {
			prefix = prefix[lastPrefixSep+1:]
		}
		if cat, ok := normalizeCategory(prefix); ok && suffix != "" && !strings.ContainsAny(suffix, " \t\r\n") {
			category = cat
			target = suffix
		}
	}
	return formatDefanged("identifier", category, shortTail(target))
}

func formatDefanged(kind, category, tail string) string {
	switch {
	case category != "" && tail != "":
		return fmt.Sprintf("redacted %s (type=%s, tail=%s)", kind, category, tail)
	case category != "":
		return fmt.Sprintf("redacted %s (type=%s)", kind, category)
	case tail != "":
		return fmt.Sprintf("redacted %s (tail=%s)", kind, tail)
	default:
		return "redacted " + kind
	}
}

func normalizeCategory(seg string) (string, bool) {
	if !isSimpleCategoryWord(seg) {
		return "", false
	}
	return strings.ToLower(seg), true
}

// isSimpleCategoryWord accepts only pure all-lowercase or all-uppercase ASCII
// words of length 2..16 so mixed-case tokens, IDs with digits, and compound
// names are never echoed as a resource type.
func isSimpleCategoryWord(seg string) bool {
	if len(seg) < 2 || len(seg) > 16 {
		return false
	}
	hasLower, hasUpper := false, false
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		default:
			return false
		}
	}
	return hasLower != hasUpper
}

func isTrailingActionSegment(seg string) bool {
	switch strings.ToLower(seg) {
	case "view", "edit", "preview", "raw", "download", "share", "open":
		return true
	default:
		return false
	}
}

func queryEntityID(q url.Values) string {
	for _, key := range []string{"id", "doc_id", "file_id", "page_id", "node_token", "token", "key"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" {
			return val
		}
	}
	return ""
}

// shortTail returns a redacted trailing suffix of at most 4 runes and at most
// half of the identifier length so the full identifier is never exposed.
func shortTail(id string) string {
	runes := []rune(strings.TrimSpace(id))
	n := len(runes)
	if n < 4 {
		return ""
	}
	tailLen := min(4, n/2)
	tailRunes := runes[n-tailLen:]
	for _, r := range tailRunes {
		if r <= 0x20 || r == '<' || r == '>' || r == '"' || r == '\'' || r == '(' || r == ')' || r == '/' || r == '\\' {
			return ""
		}
	}
	return "..." + string(tailRunes)
}

func trimEntityPunctuation(s string) string {
	s = strings.TrimSpace(s)
	for s != "" {
		first := s[0]
		if first == '"' || first == '\'' || first == '`' || first == '<' || first == '(' || first == '{' {
			s = strings.TrimSpace(s[1:])
			continue
		}
		if first == '[' && !strings.HasPrefix(s, "[::") && !strings.HasPrefix(s, "[0:") && strings.HasSuffix(s, "]") && !strings.Contains(s, "]:") {
			s = strings.TrimSpace(s[1:])
			continue
		}
		break
	}
	for s != "" {
		last := s[len(s)-1]
		switch last {
		case '"', '\'', '`', '>', ',', ';', ':', '.', '!', '?', '\\':
			s = strings.TrimSpace(s[:len(s)-1])
		case ')':
			if strings.Count(s, "(") < strings.Count(s, ")") {
				s = strings.TrimSpace(s[:len(s)-1])
			} else {
				return s
			}
		case ']':
			if strings.Count(s, "[") < strings.Count(s, "]") {
				s = strings.TrimSpace(s[:len(s)-1])
			} else {
				return s
			}
		case '}':
			if strings.Count(s, "{") < strings.Count(s, "}") {
				s = strings.TrimSpace(s[:len(s)-1])
			} else {
				return s
			}
		default:
			return s
		}
	}
	return s
}

func baseURLWithoutQuery(u *url.URL) string {
	if u == nil || strings.Trim(u.Path, "/") == "" {
		return ""
	}
	cp := *u
	cp.RawQuery = ""
	cp.Fragment = ""
	return cp.String()
}

func schemelessBaseWithoutQuery(raw string) string {
	idx := strings.IndexAny(raw, "?#")
	if idx <= 0 {
		return ""
	}
	base := raw[:idx]
	if !strings.Contains(base, "/") {
		return ""
	}
	return base
}

func replaceURLToken(text, rawURL, replacement string) string {
	if rawURL == "" || !strings.Contains(text, rawURL) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for rest := text; ; {
		idx := strings.Index(rest, rawURL)
		if idx < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:idx])
		end := idx + len(rawURL)
		if end < len(rest) && (rest[end] == '?' || rest[end] == '#') {
			for end < len(rest) && !isURLTokenStop(rest[end]) {
				end++
			}
			for end > idx+len(rawURL) && (rest[end-1] == '.' || rest[end-1] == '!' || rest[end-1] == '?' || rest[end-1] == ':') {
				end--
			}
		}
		b.WriteString(replacement)
		rest = rest[end:]
	}
	return b.String()
}

func isURLTokenStop(c byte) bool {
	if c <= 0x20 {
		return true
	}
	switch c {
	case '"', '\'', '`', '<', '>', '(', ')', '[', ']', '{', '}', ',', ';':
		return true
	default:
		return false
	}
}
