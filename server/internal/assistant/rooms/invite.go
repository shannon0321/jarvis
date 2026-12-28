package rooms

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// An invitation is one line to send in any messenger: invitationPrefix and base64url JSON
// (assistantwire.RoomInvitation).
const invitationPrefix = "persona-connect:"

var invitationCode = lazyre.New(invitationPrefix + `([A-Za-z0-9_-]+)`)

// writeInvitation is inv as the text a colleague pastes.
func writeInvitation(inv assistantwire.RoomInvitation) string {
	raw, _ := json.Marshal(inv)
	return invitationPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// readInvitation finds the invitation in a pasted message and checks it.
func readInvitation(text string) (assistantwire.RoomInvitation, error) {
	var inv assistantwire.RoomInvitation
	m := invitationCode.FindStringSubmatch(text)
	if m == nil {
		return inv, Fail(assistantwire.CodeRoomInvitation, errors.New("no invitation in the text"))
	}
	raw, err := base64.RawURLEncoding.DecodeString(m[1])
	if err == nil {
		err = json.Unmarshal(raw, &inv)
	}
	switch {
	case err != nil:
		return inv, Fail(assistantwire.CodeRoomInvitation, err)
	case inv.V != assistantwire.RoomVersion:
		return inv, Fail(assistantwire.CodeRoomInvitation, errors.New("an invitation of another version"))
	case !validID(inv.Room, roomPrefix) || !validCredential(inv.Credential) || len(inv.Manager) > 64 || !validPin(inv.Pin):
		return inv, Fail(assistantwire.CodeRoomInvitation, errors.New("an incomplete invitation"))
	}
	inv.Addresses, err = reachable(inv.Addresses)
	return inv, err
}

// validCredential bounds a bearer token: printable ASCII without blanks.
func validCredential(s string) bool {
	return s != "" && len(s) <= 512 && strings.IndexFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) < 0
}

// validPin reports that pin is empty or a key's: its SHA-256 in base64url (link.Pin).
func validPin(pin string) bool {
	sum, err := base64.RawURLEncoding.DecodeString(pin)
	return pin == "" || err == nil && len(sum) == sha256.Size
}

// addressesMost is how many addresses of the host an invitation carries.
const addressesMost = 4

// reachable are the addresses somebody else can reach a hub at, in their order and at most addressesMost. When one of
// them is https, only the https ones: nobody's words cross in the clear because somebody blocked a port.
func reachable(addresses []string) ([]string, error) {
	var out []string
	for _, address := range addresses {
		if a, ok := othersReach(address); ok && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	secure := func(a string) bool { return strings.HasPrefix(a, "https:") }
	if slices.ContainsFunc(out, secure) {
		out = slices.DeleteFunc(out, func(a string) bool { return !secure(a) })
	}
	if len(out) == 0 {
		return nil, Fail(assistantwire.CodeRoomAddress, errors.New("no address that others reach"))
	}
	return out[:min(len(out), addressesMost)], nil
}

// othersReach is address as it is kept; false for one that is not a web address, or that only the computer itself or
// its own link reaches.
func othersReach(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || len(address) > 2048 {
		return "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	ip, err := netip.ParseAddr(host)
	ip = ip.Unmap()
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		err == nil && (ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast()) {
		return "", false
	}
	return strings.TrimRight(u.String(), "/"), true
}
