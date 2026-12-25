package a2acard

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// maxCanonicalDepth bounds the nesting Canonicalize accepts, so that no input can exhaust the stack. A card never
// gets near it: Parse refuses anything deeper than MaxDepth.
const maxCanonicalDepth = 512

// The strict decoder's errors.
var (
	errDuplicateKey  = errors.New("duplicate object key")
	errInvalidUTF8   = errors.New("invalid UTF-8")
	errLoneSurrogate = errors.New("lone UTF-16 surrogate escape")
	errTooDeep       = errors.New("nesting too deep")
)

// decodeStrict reads one JSON value as a tree of map[string]any, []any, string, json.Number, bool and nil. It refuses
// what RFC 8785 (via I-JSON, RFC 7493) refuses and what different parsers would read differently: invalid UTF-8,
// lone surrogate escapes, duplicate object keys, and trailing data. Nesting deeper than maxDepth objects and arrays
// (the outermost one counts 1) is refused too.
func decodeStrict(raw []byte, maxDepth int) (any, error) {
	if !utf8.Valid(raw) {
		return nil, errInvalidUTF8
	}
	if err := checkSurrogateEscapes(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	v, err := decodeFrom(dec, tok, 0, maxDepth)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	return v, nil
}

// decodeFrom decodes the value that starts with tok; depth is the number of containers tok is inside.
func decodeFrom(dec *json.Decoder, tok json.Token, depth, maxDepth int) (any, error) {
	d, ok := tok.(json.Delim)
	if !ok {
		switch tok.(type) {
		case string, json.Number, bool, nil:
			return tok, nil
		}
		return nil, fmt.Errorf("unexpected token %v", tok)
	}
	depth++
	if depth > maxDepth {
		return nil, errTooDeep
	}
	switch d {
	case '{':
		obj := map[string]any{}
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if tok == json.Delim('}') {
				return obj, nil
			}
			key, ok := tok.(string)
			if !ok {
				return nil, fmt.Errorf("unexpected token %v", tok)
			}
			if _, dup := obj[key]; dup {
				return nil, fmt.Errorf("%w %q", errDuplicateKey, key)
			}
			tok, err = dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := decodeFrom(dec, tok, depth, maxDepth)
			if err != nil {
				return nil, err
			}
			obj[key] = v
		}
	case '[':
		arr := []any{}
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if tok == json.Delim(']') {
				return arr, nil
			}
			v, err := decodeFrom(dec, tok, depth, maxDepth)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
	}
	return nil, fmt.Errorf("unexpected delimiter %v", d)
}

// checkSurrogateEscapes refuses a \uD800–\uDFFF escape that is not half of a high+low pair: encoding/json would turn
// it into U+FFFD silently, so two documents with different bytes would canonicalize alike. Malformed escapes are
// left to the decoder, which refuses them.
func checkSurrogateEscapes(raw []byte) error {
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !inString {
			inString = c == '"'
			continue
		}
		switch c {
		case '"':
			inString = false
		case '\\':
			if i+1 >= len(raw) {
				return nil
			}
			if raw[i+1] != 'u' {
				i++
				continue
			}
			r, ok := hex4(raw, i+2)
			if !ok {
				return nil
			}
			i += 5 // the last hex digit
			switch {
			case r >= 0xD800 && r < 0xDC00:
				if i+6 < len(raw) && raw[i+1] == '\\' && raw[i+2] == 'u' {
					if lo, ok := hex4(raw, i+3); ok && lo >= 0xDC00 && lo < 0xE000 {
						i += 6
						continue
					}
				}
				return errLoneSurrogate
			case r >= 0xDC00 && r < 0xE000:
				return errLoneSurrogate
			}
		}
	}
	return nil
}

// hex4 reads the four hex digits at raw[at:at+4].
func hex4(raw []byte, at int) (rune, bool) {
	if at+4 > len(raw) {
		return 0, false
	}
	n, err := strconv.ParseUint(string(raw[at:at+4]), 16, 16)
	return rune(n), err == nil
}

// Canonicalize returns the RFC 8785 (JSON Canonicalization Scheme) form of the JSON document raw: no insignificant
// whitespace, object members sorted by the UTF-16 code units of their names, numbers serialized as ECMAScript's
// Number.prototype.toString does, strings escaped as RFC 8785 §3.2.2.2 prescribes. Invalid UTF-8, lone surrogates,
// duplicate keys and numbers outside IEEE 754 double range are refused.
func Canonicalize(raw []byte) ([]byte, error) {
	v, err := decodeStrict(raw, maxCanonicalDepth)
	if err != nil {
		return nil, fmt.Errorf("a2acard: canonicalize: %w", err)
	}
	return canonical(v)
}

// canonical serializes a tree decodeStrict returned (or one built from such trees and plain strings).
func canonical(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := writeCanonical(&b, v); err != nil {
		return nil, fmt.Errorf("a2acard: canonicalize: %w", err)
	}
	return b.Bytes(), nil
}

func writeCanonical(b *bytes.Buffer, v any) error {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case string:
		writeCanonicalString(b, t)
	case json.Number:
		s, err := canonicalNumber(string(t))
		if err != nil {
			return err
		}
		b.WriteString(s)
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonicalString(b, e)
		}
		b.WriteByte(']')
	case map[string]any:
		type member struct {
			name  string
			units []uint16
		}
		members := make([]member, 0, len(t))
		for k := range t {
			members = append(members, member{k, utf16.Encode([]rune(k))})
		}
		slices.SortFunc(members, func(a, b member) int { return slices.Compare(a.units, b.units) })
		b.WriteByte('{')
		for i, m := range members {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonicalString(b, m.name)
			b.WriteByte(':')
			if err := writeCanonical(b, t[m.name]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("unexpected value of type %T", v)
	}
	return nil
}

// writeCanonicalString writes s as RFC 8785 §3.2.2.2 does: '"' and '\' escaped, the C0 controls with a short escape
// where JSON has one (\b \t \n \f \r) and as lower-case \u00xx otherwise; every other character as itself.
func writeCanonicalString(b *bytes.Buffer, s string) {
	const hexDigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if c < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hexDigits[c>>4])
				b.WriteByte(hexDigits[c&0xF])
				continue
			}
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
}

// canonicalNumber formats a JSON number literal as ECMAScript's Number.prototype.toString formats the IEEE 754
// double nearest to it (ECMA-262 Number::toString, which RFC 8785 §3.2.2.3 adopts).
func canonicalNumber(lit string) (string, error) {
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil && (math.IsInf(f, 0) || !errors.Is(err, strconv.ErrRange)) {
		return "", fmt.Errorf("number %q is not an IEEE 754 double", lit)
	}
	if f == 0 {
		return "0", nil // also -0
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	// The shortest digits that round-trip, and n: the value is 0.digits × 10^n.
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde±xx
	mant, expText, _ := strings.Cut(e, "e")
	exp, err := strconv.Atoi(expText)
	if err != nil {
		return "", fmt.Errorf("number %q: %w", lit, err)
	}
	digits := strings.Replace(mant, ".", "", 1)
	k, n := len(digits), exp+1
	var out string
	switch {
	case k <= n && n <= 21:
		out = digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		out = digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		out = "0." + strings.Repeat("0", -n) + digits
	default:
		expSign := "+"
		if n-1 < 0 {
			expSign = "-"
		}
		out = digits[:1]
		if k > 1 {
			out += "." + digits[1:]
		}
		out += "e" + expSign + strconv.Itoa(abs(n-1))
	}
	return sign + out, nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// CardSHA256 is the hex SHA-256 of the card's canonical form (signatures included): the card's identity.
func CardSHA256(raw []byte) (string, error) {
	c, err := Canonicalize(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:]), nil
}

// The security-critical parts of a card, in the order SecurityDiff names them.
const (
	PartInterfaces           = "interfaces"
	PartSecuritySchemes      = "securitySchemes"
	PartSecurityRequirements = "securityRequirements"
	PartSigners              = "signers"
)

var securityPartNames = [...]string{PartInterfaces, PartSecuritySchemes, PartSecurityRequirements, PartSigners}

// SecuritySHA256 is the hex SHA-256 of the canonical form of the card's security-critical parts:
//
//	{"interfaces":[{url,protocolBinding,protocolVersion,tenant}… sorted by url],
//	 "securitySchemes":{…}, "securityRequirements":[…], "signers":[sorted signing key ids]}
//
// An absent securitySchemes counts as {} and an absent securityRequirements as []. A change to any of these (a
// Rug-Pull: the agent moves its endpoint, swaps its authentication, or its signing key) pauses the peer until its
// owner approves the card again; a change to anything else (a description, a skill) does not.
func SecuritySHA256(raw []byte) (string, error) {
	parts, err := securityParts(raw)
	if err != nil {
		return "", err
	}
	c, err := canonical(map[string]any{
		PartInterfaces:           parts[0],
		PartSecuritySchemes:      parts[1],
		PartSecurityRequirements: parts[2],
		PartSigners:              parts[3],
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:]), nil
}

// SecurityDiff names the security-critical parts that differ between two cards, in the order interfaces,
// securitySchemes, securityRequirements, signers; nil when none does. A card that cannot be read differs in every
// part.
func SecurityDiff(oldRaw, newRaw []byte) []string {
	oldParts, errOld := securityParts(oldRaw)
	newParts, errNew := securityParts(newRaw)
	if errOld != nil || errNew != nil {
		return slices.Clone(securityPartNames[:])
	}
	var changed []string
	for i, name := range securityPartNames {
		a, errA := canonical(oldParts[i])
		b, errB := canonical(newParts[i])
		if errA != nil || errB != nil || !bytes.Equal(a, b) {
			changed = append(changed, name)
		}
	}
	return changed
}

// securityParts extracts the four security-critical parts of a card, normalized as SecuritySHA256 describes.
func securityParts(raw []byte) ([4]any, error) {
	var parts [4]any
	v, err := decodeStrict(raw, maxCanonicalDepth)
	if err != nil {
		return parts, fmt.Errorf("a2acard: %w", err)
	}
	card, ok := v.(map[string]any)
	if !ok {
		return parts, fmt.Errorf("%w: not a JSON object", ErrInvalid)
	}

	type iface struct {
		key  []uint16
		item map[string]any
	}
	var ifaces []iface
	list, _ := card["supportedInterfaces"].([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		item := map[string]any{}
		for _, k := range []string{"url", "protocolBinding", "protocolVersion", "tenant"} {
			s, _ := m[k].(string)
			item[k] = s
		}
		// Sorted by url, then by the rest, so that the order the card lists them in does not matter.
		c, err := canonical(item)
		if err != nil {
			return parts, err
		}
		url, _ := item["url"].(string)
		ifaces = append(ifaces, iface{utf16.Encode([]rune(url + "\x00" + string(c))), item})
	}
	slices.SortFunc(ifaces, func(a, b iface) int { return slices.Compare(a.key, b.key) })
	sorted := make([]any, len(ifaces))
	for i, f := range ifaces {
		sorted[i] = f.item
	}
	parts[0] = sorted

	parts[1] = card["securitySchemes"]
	if parts[1] == nil {
		parts[1] = map[string]any{}
	}
	parts[2] = card["securityRequirements"]
	if parts[2] == nil {
		parts[2] = []any{}
	}
	parts[3] = signerKIDs(card["signatures"])
	return parts, nil
}

// signerKIDs is the sorted, de-duplicated list of the key ids the signatures name.
func signerKIDs(v any) []string {
	sigs, _ := v.([]any)
	kids := []string{}
	for _, s := range sigs {
		m, _ := s.(map[string]any)
		if kid := signerKID(m); !slices.Contains(kids, kid) {
			kids = append(kids, kid)
		}
	}
	slices.Sort(kids)
	return kids
}

// signerKID is the key id a signature names: its protected header's "kid", else its unprotected header's; "" when
// neither can be read.
func signerKID(m map[string]any) string {
	if p, ok := m["protected"].(string); ok {
		if b, err := base64.RawURLEncoding.Strict().DecodeString(p); err == nil {
			if v, err := decodeStrict(b, maxHeaderJSON); err == nil {
				if h, ok := v.(map[string]any); ok {
					if kid, ok := h["kid"].(string); ok {
						return kid
					}
				}
			}
		}
	}
	if h, ok := m["header"].(map[string]any); ok {
		if kid, ok := h["kid"].(string); ok {
			return kid
		}
	}
	return ""
}
