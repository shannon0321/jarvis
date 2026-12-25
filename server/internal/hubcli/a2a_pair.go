package hubcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/clitext"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/hubclient"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// `hub a2a-pair`: an agent that holds the lease credential the owner issued for it (its only scope
// a2a.lease:<peer_id>) asks the hub to register it as that peer. The request waits for the owner's approval in the
// web app and grants nothing by itself. The command speaks with that credential alone: it never reads the hub's
// configuration or its administrator token, so it cannot approve anything.

const (
	defaultHubURL     = "http://127.0.0.1:18660"
	hubURLEnv         = "PERSONA_HUB_URL"
	maxCredentialFile = 16 << 10
	a2aPairTimeout    = 15 * time.Second
)

// leaseCredential is what a2a-pair reads from --token-file: the bearer token and the peer it is for.
type leaseCredential struct {
	token, peer string
}

// readLeaseCredential reads the JSON file `token create` saved (its one scope names the peer), or a file with the
// token alone (then --peer names the peer).
func readLeaseCredential(path, peer string, lang i18n.Lang) (leaseCredential, error) {
	file, err := os.Open(path)
	if err != nil {
		return leaseCredential{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxCredentialFile+1))
	if err != nil {
		return leaseCredential{}, err
	}
	bad := errors.New(i18n.T(lang, "hub-cli.a2a_pair_bad_credential", i18n.Args{"file": path}))
	if len(raw) > maxCredentialFile {
		return leaseCredential{}, bad
	}
	text := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(text, "{") {
		if peer == "" {
			return leaseCredential{}, errors.New(i18n.T(lang, "hub-cli.a2a_pair_needs_peer"))
		}
		if !extwire.ValidAdapterID(peer) || !plainToken(text) {
			return leaseCredential{}, bad
		}
		return leaseCredential{token: text, peer: peer}, nil
	}
	var cred issuedToken
	if json.Unmarshal([]byte(text), &cred) != nil || !plainToken(cred.Token) || len(cred.Scopes) != 1 {
		return leaseCredential{}, bad
	}
	id := extwire.A2APeerScope(cred.Scopes[0], extwire.ScopeA2ALease)
	if id == "" {
		return leaseCredential{}, bad
	}
	if peer != "" && peer != id {
		return leaseCredential{}, errors.New(i18n.T(lang, "hub-cli.a2a_pair_peer_mismatch", i18n.Args{"peer": peer, "scope": cred.Scopes[0]}))
	}
	return leaseCredential{token: cred.Token, peer: id}, nil
}

func plainToken(s string) bool {
	return s != "" && len(s) <= 4096 && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

// hubAddress is --hub, else PERSONA_HUB_URL, else the hub's default address on this machine.
func hubAddress(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if env := strings.TrimSpace(os.Getenv(hubURLEnv)); env != "" {
		return env
	}
	return defaultHubURL
}

type pairingReply struct {
	PeerID    string     `json:"peer_id"`
	State     string     `json:"state"`
	Duplicate bool       `json:"duplicate"`
	ExpiresAt *time.Time `json:"expires_at"`
}

func a2aPairCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	lang := i18n.Terminal()
	usage := i18n.T(lang, "hub-cli.a2a_pair_usage", i18n.Args{"command": commandName() + " " + Word + "a2a-pair"})
	if len(args) == 1 && clitext.IsHelpArg(args[0]) {
		_, err := fmt.Fprintln(stdout, usage)
		return err
	}
	flags := flag.NewFlagSet(Word+"a2a-pair", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("token-file", "", i18n.T(lang, "hub-cli.a2a_pair_flag_token_file"))
	hubFlag := flags.String("hub", "", i18n.T(lang, "hub-cli.a2a_pair_flag_hub"))
	peer := flags.String("peer", "", i18n.T(lang, "hub-cli.a2a_pair_flag_peer"))
	name := flags.String("name", "", i18n.T(lang, "hub-cli.a2a_pair_flag_name"))
	description := flags.String("description", "", i18n.T(lang, "hub-cli.a2a_pair_flag_description"))
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(usage)
	}
	if flags.NArg() != 0 || *path == "" {
		return usageError(usage)
	}
	cred, err := readLeaseCredential(*path, *peer, lang)
	if err != nil {
		return err
	}
	address := hubAddress(*hubFlag)
	base, err := hubclient.BaseURL(address)
	if err != nil {
		return errors.New(i18n.T(lang, "hub-cli.a2a_pair_bad_hub", i18n.Args{"hub": clitext.Inert(address)}))
	}
	ask := map[string]string{}
	if v := strings.TrimSpace(*name); v != "" {
		ask["name"] = v
	}
	if v := strings.TrimSpace(*description); v != "" {
		ask["description"] = v
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	route := strings.TrimPrefix(assistantwire.A2APairingRequestRoute, http.MethodPost+" ")
	status, raw, err := hubclient.New(base, cred.token, lang, a2aPairTimeout).
		PostOperation(ctx, strings.Replace(route, "{peer_id}", url.PathEscape(cred.peer), 1), "", body, 16<<10)
	if err != nil {
		return errors.New(i18n.T(lang, "hub-cli.a2a_pair_unreachable", i18n.Args{"hub": base.Redacted()}))
	}
	if status != http.StatusOK {
		detail := apierr.Describe(raw)
		if detail == "" {
			detail = http.StatusText(status)
		}
		detail = clitext.Inert(strings.ReplaceAll(detail, cred.token, "[redacted]"))
		return errors.New(i18n.T(lang, "hub-cli.a2a_pair_refused", i18n.Args{"status": status, "error": detail}))
	}
	var reply pairingReply
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&reply); err != nil || reply.PeerID != cred.peer {
		return errors.New(i18n.T(lang, "hub-cli.a2a_pair_bad_response"))
	}
	switch {
	case reply.State == "registered":
		_, err = fmt.Fprintln(stdout, i18n.T(lang, "hub-cli.a2a_pair_registered", i18n.Args{"peer": cred.peer}))
	case reply.State == "pending_approval" && reply.ExpiresAt != nil:
		key := "hub-cli.a2a_pair_pending"
		if reply.Duplicate {
			key = "hub-cli.a2a_pair_pending_again"
		}
		_, err = fmt.Fprintln(stdout, i18n.T(lang, key, i18n.Args{"peer": cred.peer, "expires": reply.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC")}))
	default:
		return errors.New(i18n.T(lang, "hub-cli.a2a_pair_bad_response"))
	}
	return err
}
