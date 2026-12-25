package a2acard

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// JWSMode is how strictly a peer's card signatures are checked.
type JWSMode string

// The JWS modes.
const (
	JWSOff             JWSMode = "off"               // no check at all
	JWSVerifyIfPresent JWSMode = "verify_if_present" // an unsigned card is accepted; a signed one must verify
	JWSRequired        JWSMode = "required"          // the card must carry a signature that verifies
)

// Valid reports whether m is one of the modes.
func (m JWSMode) Valid() bool { return m == JWSOff || m == JWSVerifyIfPresent || m == JWSRequired }

// The statuses of a JWSResult.
const (
	JWSStatusOff      = "off"      // Mode off: nothing was checked
	JWSStatusUnsigned = "unsigned" // verify_if_present and the card carries no signature
	JWSStatusVerified = "verified" // a signature verified with a trusted key
	JWSStatusFailed   = "failed"   // refuse the card
)

// The bounds on what Verify reads.
const (
	maxSignatures = 8
	maxJWKSBytes  = 64 << 10
	maxJWKSKeys   = 64
	maxHeaderJSON = 8 // nesting of a JWS header (a jwk inside it is 2)
	minRSABits    = 2048
	maxRSABits    = 16384
)

// KeyResolver fetches a JWK Set (RFC 7517) from a jku URL Verify has already checked (https, same origin as the
// card). The caller fetches it like the card: an egressguard client, no credentials, bounded.
type KeyResolver interface {
	JWKS(ctx context.Context, jkuURL string) ([]byte, error)
}

// VerifyOptions say how to verify a card's signatures.
type VerifyOptions struct {
	Mode JWSMode // "" is JWSVerifyIfPresent
	// PinnedThumbprint is the RFC 7638 thumbprint (base64url SHA-256) of the key the owner trusts; "" for none.
	PinnedThumbprint string
	CardURL          string      // where the card was fetched from: a jku must be on its origin
	Keys             KeyResolver // fetches a jku's key set
}

// JWSResult is the outcome of Verify. For a verified card KID, Alg, JKU and Thumbprint describe the signature and
// key that verified; for a failed one they describe the first signature, and Error says why it failed.
type JWSResult struct {
	Status     string `json:"status"`
	KID        string `json:"kid,omitempty"`
	Alg        string `json:"alg,omitempty"`
	Thumbprint string `json:"thumbprint,omitempty"`
	JKU        string `json:"jku,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Verify checks the card's JWS signatures (RFC 7515 JSON serialization, detached payload: the RFC 8785 canonical form
// of the card without its "signatures" member, A2A §8.4). The card verifies when any signature does.
//
// Only ES256 and ES384 (raw r||s signatures), EdDSA with Ed25519 (also named Ed25519), RS256 and PS256 are accepted;
// "none", HS* and anything else fail, so does any "crit" header (no extension is understood) and an "alg" outside the
// protected header. The key must be trusted:
//  1. an embedded "jwk" header only when its RFC 7638 thumbprint equals PinnedThumbprint;
//  2. otherwise a "jku" that is https and on the same origin (scheme, host, port) as CardURL, fetched through Keys,
//     the key chosen by "kid" (the only key when there is no kid), and equal to the pin when one is set;
//  3. otherwise the signature fails ("no trusted key").
//
// Mode off returns JWSStatusOff without reading anything. An unsigned card is JWSStatusUnsigned under
// verify_if_present and JWSStatusFailed under required.
func Verify(ctx context.Context, raw []byte, o VerifyOptions) JWSResult {
	mode := o.Mode
	if mode == "" {
		mode = JWSVerifyIfPresent
	}
	switch mode {
	case JWSOff:
		return JWSResult{Status: JWSStatusOff}
	case JWSVerifyIfPresent, JWSRequired:
	default:
		return failed("unknown JWS mode %q", o.Mode)
	}
	v, err := decodeStrict(raw, MaxDepth)
	if err != nil {
		return failed("card: %v", err)
	}
	card, ok := v.(map[string]any)
	if !ok {
		return failed("card: not a JSON object")
	}
	sigs, isList := card["signatures"].([]any)
	if card["signatures"] == nil || (isList && len(sigs) == 0) {
		if mode == JWSRequired {
			return failed("the card is not signed")
		}
		return JWSResult{Status: JWSStatusUnsigned}
	}
	if !isList {
		return failed("signatures is not an array")
	}
	if len(sigs) > maxSignatures {
		return failed("%d signatures, at most %d", len(sigs), maxSignatures)
	}
	unsigned := maps.Clone(card)
	delete(unsigned, "signatures")
	payload, err := canonical(unsigned)
	if err != nil {
		return failed("card: %v", err)
	}
	vr := verifier{ctx: ctx, o: o, payload: base64.RawURLEncoding.EncodeToString(payload), sets: map[string]jwks{}}
	var first JWSResult
	for i, s := range sigs {
		r := vr.verify(s)
		if r.Status == JWSStatusVerified {
			return r
		}
		if i == 0 {
			first = r
		}
	}
	if len(sigs) > 1 {
		first.Error = "no signature verified; the first: " + first.Error
	}
	return first
}

func failed(format string, args ...any) JWSResult {
	return JWSResult{Status: JWSStatusFailed, Error: fmt.Sprintf(format, args...)}
}

// verifier verifies the signatures of one card, fetching each jku once.
type verifier struct {
	ctx     context.Context
	o       VerifyOptions
	payload string // base64url of the canonical card without signatures
	sets    map[string]jwks
}

type jwks struct {
	keys []map[string]any
	err  error
}

// trustedKey is a key a signature may be verified with.
type trustedKey struct {
	jwk        map[string]any
	thumbprint string
}

func (v *verifier) verify(s any) JWSResult {
	res := JWSResult{Status: JWSStatusFailed}
	m, ok := s.(map[string]any)
	if !ok {
		res.Error = "signature is not an object"
		return res
	}
	h, err := sigHeaders(m)
	res.KID, res.Alg, res.JKU = h.kid, h.alg, h.jku
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if !allowedAlg(h.alg) {
		res.Error = fmt.Sprintf("algorithm %q is not accepted", h.alg)
		return res
	}
	sigText, ok := m["signature"].(string)
	if !ok {
		res.Error = "signature value missing"
		return res
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(sigText)
	if err != nil {
		res.Error = "signature value is not base64url"
		return res
	}
	keys, err := v.trustedKeys(h)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	input := []byte(h.protectedB64 + "." + v.payload)
	err = errors.New("no key")
	for _, k := range keys {
		var pub crypto.PublicKey
		if pub, err = publicKey(k.jwk, h.alg); err != nil {
			continue
		}
		if err = verifySignature(h.alg, pub, input, sig); err == nil {
			res.Status, res.Thumbprint = JWSStatusVerified, k.thumbprint
			return res
		}
	}
	res.Error = err.Error()
	return res
}

// trustedKeys are the keys a signature with headers h may be verified with (see Verify).
func (v *verifier) trustedKeys(h headers) ([]trustedKey, error) {
	pin := strings.TrimRight(strings.TrimSpace(v.o.PinnedThumbprint), "=")
	if h.jwk != nil && pin != "" {
		if tp, err := thumbprintOf(h.jwk); err == nil && tp == pin {
			return []trustedKey{{h.jwk, tp}}, nil
		}
	}
	if h.jku == "" {
		if h.jwk != nil {
			return nil, errors.New("no trusted key: the embedded jwk is not the pinned key")
		}
		return nil, errors.New("no trusted key: neither a pinned jwk nor a jku")
	}
	if err := checkJKU(h.jku, v.o.CardURL); err != nil {
		return nil, err
	}
	set, ok := v.sets[h.jku]
	if !ok {
		set = v.fetch(h.jku)
		v.sets[h.jku] = set
	}
	if set.err != nil {
		return nil, set.err
	}
	var out []trustedKey
	for _, k := range set.keys {
		kid, _ := k["kid"].(string)
		if (h.kid == "" && len(set.keys) != 1) || (h.kid != "" && kid != h.kid) {
			continue
		}
		tp, err := thumbprintOf(k)
		if err != nil || (pin != "" && tp != pin) {
			continue
		}
		out = append(out, trustedKey{k, tp})
	}
	if len(out) == 0 {
		if pin != "" {
			return nil, fmt.Errorf("no trusted key: the jku has no pinned key with kid %q", h.kid)
		}
		return nil, fmt.Errorf("no trusted key: the jku has no key with kid %q", h.kid)
	}
	return out, nil
}

// fetch reads the JWK Set at jku through the caller's KeyResolver.
func (v *verifier) fetch(jku string) jwks {
	if v.o.Keys == nil {
		return jwks{err: errors.New("no key resolver for the jku")}
	}
	raw, err := v.o.Keys.JWKS(v.ctx, jku)
	if err != nil {
		return jwks{err: fmt.Errorf("jku: %w", err)}
	}
	if len(raw) > maxJWKSBytes {
		return jwks{err: errors.New("jku: key set too large")}
	}
	doc, err := decodeStrict(raw, maxHeaderJSON)
	if err != nil {
		return jwks{err: fmt.Errorf("jku: %v", err)}
	}
	m, _ := doc.(map[string]any)
	list, ok := m["keys"].([]any)
	if !ok {
		return jwks{err: errors.New("jku: not a JWK Set")}
	}
	if len(list) > maxJWKSKeys {
		return jwks{err: errors.New("jku: too many keys")}
	}
	var keys []map[string]any
	for _, k := range list {
		if km, ok := k.(map[string]any); ok {
			keys = append(keys, km)
		}
	}
	return jwks{keys: keys}
}

// checkJKU accepts a jku that is an https URL (or loopback http URL) without credentials on the card's origin.
func checkJKU(jku, cardURL string) error {
	u, err := url.Parse(jku)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && !(u.Scheme == "http" && egressguard.IsLoopbackHost(u.Hostname()))) {
		return fmt.Errorf("jku %q is not an https URL", jku)
	}
	if u.User != nil {
		return errors.New("jku must not carry credentials")
	}
	c, err := url.Parse(cardURL)
	if err != nil || cardURL == "" || c.Hostname() == "" {
		return errors.New("jku: the card URL is unknown")
	}
	if origin(u) != origin(c) {
		return fmt.Errorf("jku %q is not on the card's origin %s", jku, origin(c))
	}
	return nil
}

// origin is scheme://host[:port] with the host lower-cased and the scheme's default port left out.
func origin(u *url.URL) string {
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// headers are a signature's JOSE header parameters.
type headers struct {
	protectedB64 string
	alg          string // from the protected header only
	kid, jku     string
	jwk          map[string]any
}

// sigHeaders reads a signature's protected and unprotected headers. They must not share a name (RFC 7515 §7.2.1),
// "alg" must be protected, and "crit" fails: Persona understands no extension.
func sigHeaders(m map[string]any) (headers, error) {
	var h headers
	p, ok := m["protected"].(string)
	if !ok || p == "" {
		return h, errors.New("protected header missing")
	}
	h.protectedB64 = p
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(p)
	if err != nil {
		return h, errors.New("protected header is not base64url")
	}
	pv, err := decodeStrict(decoded, maxHeaderJSON)
	if err != nil {
		return h, fmt.Errorf("protected header: %v", err)
	}
	protected, ok := pv.(map[string]any)
	if !ok {
		return h, errors.New("protected header is not an object")
	}
	unprotected := map[string]any{}
	if u, present := m["header"]; present && u != nil {
		if unprotected, ok = u.(map[string]any); !ok {
			return h, errors.New("unprotected header is not an object")
		}
	}
	all := maps.Clone(protected)
	for k, v := range unprotected {
		if _, dup := all[k]; dup {
			return h, fmt.Errorf("header parameter %q is both protected and unprotected", k)
		}
		all[k] = v
	}
	str := func(name string) (string, error) {
		v, present := all[name]
		if !present {
			return "", nil
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("header parameter %q is not a string", name)
		}
		return s, nil
	}
	if h.kid, err = str("kid"); err != nil {
		return h, err
	}
	if h.jku, err = str("jku"); err != nil {
		return h, err
	}
	if h.alg, err = str("alg"); err != nil {
		return h, err
	}
	if _, ok := protected["alg"]; !ok {
		h.alg = ""
		return h, errors.New(`"alg" must be in the protected header`)
	}
	if jwk, present := all["jwk"]; present {
		if h.jwk, ok = jwk.(map[string]any); !ok {
			return h, errors.New(`header parameter "jwk" is not an object`)
		}
	}
	if _, present := all["crit"]; present {
		return h, errors.New(`unsupported critical header ("crit")`)
	}
	return h, nil
}

func allowedAlg(alg string) bool {
	switch alg {
	case "ES256", "ES384", "EdDSA", "Ed25519", "RS256", "PS256":
		return true
	}
	return false
}

// publicKey reads jwk as a key for alg: EC P-256 for ES256, EC P-384 for ES384, OKP Ed25519 for EdDSA, RSA of 2048
// to 16384 bits for RS256 and PS256. A key whose "use", "key_ops" or "alg" forbids verifying with alg is refused.
func publicKey(jwk map[string]any, alg string) (crypto.PublicKey, error) {
	if use, present := jwk["use"]; present && use != "sig" {
		return nil, errors.New(`key "use" is not "sig"`)
	}
	if ops, present := jwk["key_ops"]; present {
		list, _ := ops.([]any)
		if !slices.Contains(list, any("verify")) {
			return nil, errors.New(`key "key_ops" does not allow "verify"`)
		}
	}
	if a, present := jwk["alg"]; present && a != alg {
		return nil, fmt.Errorf("key is for %v, not %s", a, alg)
	}
	kty, _ := jwk["kty"].(string)
	crv, _ := jwk["crv"].(string)
	b64 := func(name string) ([]byte, error) {
		s, _ := jwk[name].(string)
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil || len(b) == 0 {
			return nil, fmt.Errorf("key member %q is not base64url", name)
		}
		return b, nil
	}
	switch alg {
	case "ES256", "ES384":
		curve, size, want := elliptic.P256(), 32, "P-256"
		if alg == "ES384" {
			curve, size, want = elliptic.P384(), 48, "P-384"
		}
		if kty != "EC" || crv != want {
			return nil, fmt.Errorf("%s needs an EC %s key", alg, want)
		}
		x, err := b64("x")
		if err != nil {
			return nil, err
		}
		y, err := b64("y")
		if err != nil {
			return nil, err
		}
		if len(x) != size || len(y) != size {
			return nil, errors.New("EC key coordinates have the wrong length")
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, slices.Concat([]byte{4}, x, y))
		if err != nil {
			return nil, fmt.Errorf("EC key: %v", err)
		}
		return pub, nil
	case "EdDSA", "Ed25519":
		if kty != "OKP" || crv != "Ed25519" {
			return nil, fmt.Errorf("%s needs an OKP Ed25519 key", alg)
		}
		x, err := b64("x")
		if err != nil {
			return nil, err
		}
		if len(x) != ed25519.PublicKeySize {
			return nil, errors.New("Ed25519 key has the wrong length")
		}
		return ed25519.PublicKey(x), nil
	case "RS256", "PS256":
		if kty != "RSA" {
			return nil, fmt.Errorf("%s needs an RSA key", alg)
		}
		n, err := b64("n")
		if err != nil {
			return nil, err
		}
		e, err := b64("e")
		if err != nil {
			return nil, err
		}
		N := new(big.Int).SetBytes(n)
		E := new(big.Int).SetBytes(e)
		if bits := N.BitLen(); bits < minRSABits || bits > maxRSABits {
			return nil, fmt.Errorf("RSA key of %d bits (%d to %d accepted)", bits, minRSABits, maxRSABits)
		}
		if E.BitLen() > 31 || E.Int64() < 3 || E.Bit(0) == 0 {
			return nil, errors.New("RSA key exponent out of range")
		}
		return &rsa.PublicKey{N: N, E: int(E.Int64())}, nil
	}
	return nil, fmt.Errorf("algorithm %q is not accepted", alg)
}

// verifySignature checks sig over input with pub as alg prescribes (RFC 7518 §3, RFC 8037 §3.1).
func verifySignature(alg string, pub crypto.PublicKey, input, sig []byte) error {
	bad := errors.New("signature does not verify")
	switch alg {
	case "ES256", "ES384":
		k, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return bad
		}
		var digest []byte
		size := 32
		if alg == "ES256" {
			d := sha256.Sum256(input)
			digest = d[:]
		} else {
			d := sha512.Sum384(input)
			digest, size = d[:], 48
		}
		if len(sig) != 2*size {
			return errors.New("ECDSA signature is not raw r||s of the curve's size")
		}
		r := new(big.Int).SetBytes(sig[:size])
		s := new(big.Int).SetBytes(sig[size:])
		if !ecdsa.Verify(k, digest, r, s) {
			return bad
		}
		return nil
	case "EdDSA", "Ed25519":
		k, ok := pub.(ed25519.PublicKey)
		if !ok || !ed25519.Verify(k, input, sig) {
			return bad
		}
		return nil
	case "RS256", "PS256":
		k, ok := pub.(*rsa.PublicKey)
		if !ok {
			return bad
		}
		d := sha256.Sum256(input)
		var err error
		if alg == "RS256" {
			err = rsa.VerifyPKCS1v15(k, crypto.SHA256, d[:], sig)
		} else {
			err = rsa.VerifyPSS(k, crypto.SHA256, d[:], sig,
				&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256})
		}
		if err != nil {
			return bad
		}
		return nil
	}
	return fmt.Errorf("algorithm %q is not accepted", alg)
}

// Thumbprint is the RFC 7638 thumbprint of a JWK (EC, OKP per RFC 8037, or RSA): the base64url (unpadded) SHA-256 of
// its required members in lexicographic order without whitespace.
func Thumbprint(jwk []byte) (string, error) {
	v, err := decodeStrict(jwk, maxHeaderJSON)
	if err != nil {
		return "", fmt.Errorf("a2acard: thumbprint: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return "", errors.New("a2acard: thumbprint: the JWK is not an object")
	}
	tp, err := thumbprintOf(m)
	if err != nil {
		return "", fmt.Errorf("a2acard: thumbprint: %w", err)
	}
	return tp, nil
}

func thumbprintOf(jwk map[string]any) (string, error) {
	kty, _ := jwk["kty"].(string)
	var members []string
	switch kty {
	case "EC", "OKP":
		members = []string{"crv", "kty", "x", "y"}
		if kty == "OKP" {
			members = members[:3]
		}
	case "RSA":
		members = []string{"e", "kty", "n"}
	default:
		return "", fmt.Errorf("unsupported key type %q", kty)
	}
	required := map[string]any{}
	for _, name := range members {
		s, ok := jwk[name].(string)
		if !ok || s == "" {
			return "", fmt.Errorf("JWK member %q missing", name)
		}
		required[name] = s
	}
	c, err := canonical(required)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}
