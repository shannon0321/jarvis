package extcli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/shannon0321/jarvis/server/internal/clitext"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func (c *Client) install(ctx context.Context, upgrade, source string, yes bool, stdin io.Reader, stdout io.Writer) error {
	l := c.Lang()
	var pv extension.Preview
	if rest, ok := strings.CutPrefix(source, "market:"); ok {
		market, id, ok := strings.Cut(rest, "/")
		if !ok {
			return errors.New(i18n.T(l, "extmgr-cli.market_source"))
		}
		if err := c.Do(ctx, "POST", "/api/v1/extensions/-/catalog/preview", map[string]string{"market": market, "extension": id, "plugin": id}, &pv); err != nil {
			return err
		}
		if pv.Upgrade {
			upgrade = pv.Manifest.ID
			if pv.RenameFrom != "" {
				upgrade = pv.RenameFrom
			}
		}
	} else if err := c.Do(ctx, "POST", "/api/v1/extensions/-/preview", map[string]string{"source": source, "upgrade": upgrade}, &pv); err != nil {
		return err
	}
	printPreview(l, stdout, &pv)
	printBundle(l, stdout, &pv)
	if !yes && !confirm(l, stdin, stdout) {
		return errors.New(i18n.T(l, "extmgr-cli.install_declined"))
	}
	var d extensionDetail
	body := map[string]any{"preview_id": pv.ID, "permissions_digest": pv.Digest, "bundle": bundleRefs(&pv)}
	path := "/api/v1/extensions/-/install"
	if upgrade != "" {
		path = "/api/v1/extensions/" + url.PathEscape(upgrade) + "/-/upgrade"
	}
	if err := c.Do(ctx, "POST", path, body, &d); err != nil {
		return err
	}
	fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.installed", i18n.Args{"id": d.ID, "version": d.Version, "status": d.Status}))
	if len(d.NeedsSetup) > 0 {
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.needs_setup", i18n.Args{"list": cliList(l, d.NeedsSetup)}))
	}
	return nil
}

func (c *Client) rollback(ctx context.Context, id string, stdout io.Writer) error {
	l := c.Lang()
	var d extensionDetail
	if err := c.Do(ctx, "POST", "/api/v1/extensions/"+url.PathEscape(id)+"/-/rollback", map[string]string{}, &d); err != nil {
		return err
	}
	fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.rolled_back", i18n.Args{"id": d.ID, "version": d.Version}))
	return nil
}

func (c *Client) uninstall(ctx context.Context, id string, options []string, stdout, stderr io.Writer) error {
	l := c.Lang()
	q := url.Values{}
	for f, k := range map[string]string{"--keep-data": "keep_data", "--cascade": "cascade", "--members": "members"} {
		if slices.Contains(options, f) {
			q.Set(k, "1")
		}
	}
	path := "/api/v1/extensions/" + url.PathEscape(id) + "/-/"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out struct {
		Warnings []string `json:"warnings"`
	}
	if err := c.Do(ctx, "DELETE", path, nil, &out); err != nil {
		return err
	}
	fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.uninstalled", i18n.Args{"id": id}))
	for _, warning := range out.Warnings {
		fmt.Fprintln(stderr, i18n.T(l, "extmgr-cli.warning", i18n.Args{"text": warning}))
	}
	return nil
}

func (c *Client) market(ctx context.Context, positional, options []string, stdin io.Reader, stdout io.Writer) error {
	l := c.Lang()
	switch positional[0] {
	case "list":
		var out struct {
			Markets []marketView `json:"markets"`
		}
		if err := c.Do(ctx, "GET", "/api/v1/extensions/-/markets", nil, &out); err != nil {
			return err
		}
		if len(out.Markets) == 0 {
			fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.markets_empty"))
		}
		for _, m := range out.Markets {
			line := fmt.Sprintf("%-10s %-24s %s  %-12s %s", m.ID, m.Name,
				i18n.T(l, "extmgr-cli.extension_count", i18n.Args{"count": m.Extensions}), signatureLabel(l, m.Signature), m.Spec)
			if m.Error != "" {
				line += i18n.T(l, "extmgr-cli.paren", i18n.Args{"text": m.Error})
			}
			fmt.Fprintln(stdout, line)
		}
		return nil
	case "add":
		body := map[string]string{"spec": positional[1]}
		if slices.Contains(options, "--token") {
			tok, err := readSecret(l, stdin, stdout)
			if err != nil {
				return err
			}
			body["token"] = tok
		}
		for _, a := range options {
			if from, ok := strings.CutPrefix(a, "--token-from="); ok {
				body["token_from"] = from
			}
		}
		var m marketView
		if err := c.Do(ctx, "POST", "/api/v1/extensions/-/markets", body, &m); err != nil {
			return err
		}
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.market", i18n.Args{"id": m.ID, "name": m.Name, "count": m.Extensions}))
		for _, w := range m.Warnings {
			fmt.Fprintln(stdout, "  "+i18n.T(l, "extmgr-cli.warning", i18n.Args{"text": w}))
		}
		return nil
	case "set-spec":
		var m marketView
		if err := c.Do(ctx, "PUT", "/api/v1/extensions/-/markets/"+url.PathEscape(positional[1]), map[string]string{"spec": positional[2]}, &m); err != nil {
			return err
		}
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.market_spec", i18n.Args{"id": m.ID, "name": m.Name, "count": m.Extensions, "spec": m.Spec}))
		return nil
	case "token":
		tok := ""
		if !slices.Contains(options, "--clear") {
			var err error
			if tok, err = readSecret(l, stdin, stdout); err != nil {
				return err
			}
			if strings.TrimSpace(tok) == "" {
				return errors.New(i18n.T(l, "extmgr-cli.token_empty"))
			}
		}
		var m marketView
		if err := c.Do(ctx, "PUT", "/api/v1/extensions/-/markets/"+url.PathEscape(positional[1])+"/token", map[string]string{"token": tok}, &m); err != nil {
			return err
		}
		args := i18n.Args{"id": m.ID, "name": m.Name, "count": m.Extensions}
		line := i18n.T(l, "extmgr-cli.market_token_cleared", args)
		if m.HasToken {
			line = i18n.T(l, "extmgr-cli.market_token_set", args)
		}
		if m.Error != "" {
			line += i18n.T(l, "extmgr-cli.paren", i18n.Args{"text": m.Error})
		}
		fmt.Fprintln(stdout, line)
		return nil
	case "remove", "refresh":
		if positional[0] == "remove" {
			return c.Do(ctx, "DELETE", "/api/v1/extensions/-/markets/"+url.PathEscape(positional[1]), nil, nil)
		}
		var m marketView
		if err := c.Do(ctx, "POST", "/api/v1/extensions/-/markets/"+url.PathEscape(positional[1])+"/refresh", nil, &m); err != nil {
			return err
		}
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.market", i18n.Args{"id": m.ID, "name": m.Name, "count": m.Extensions}))
		return nil
	}
	return errors.New(clitext.Named(extensionUsage))
}

func (c *Client) search(ctx context.Context, positional []string, stdout io.Writer) error {
	l := c.Lang()
	var out struct {
		Extensions []catalogItem `json:"extensions"`
		Legacy     []catalogItem `json:"plugins"` // a hub before #1844
	}
	if err := c.Do(ctx, "GET", "/api/v1/extensions/-/catalog?q="+url.QueryEscape(strings.Join(positional, " ")), nil, &out); err != nil {
		return err
	}
	out.Extensions = append(out.Extensions, out.Legacy...)
	if len(out.Extensions) == 0 {
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.search_empty"))
	}
	for _, p := range out.Extensions {
		state := ""
		switch {
		case p.Upgradable:
			state = i18n.T(l, "extmgr-cli.search_upgradable", i18n.Args{"version": p.Installed})
		case p.Installed != "":
			state = i18n.T(l, "extmgr-cli.search_installed", i18n.Args{"version": p.Installed})
		case p.Problem != "":
			state = i18n.T(l, "extmgr-cli.paren", i18n.Args{"text": p.Problem})
		}
		fmt.Fprintf(stdout, "market:%s/%s  %s %s%s\n    %s\n", p.Market, p.ID, p.Name, p.Version, state, p.Description)
	}
	return nil
}

func (c *Client) autoUpgrade(ctx context.Context, positional []string, stdout io.Writer) error {
	l := c.Lang()
	if positional[0] != "on" && positional[0] != "off" {
		return errors.New(clitext.Named(extensionUsage))
	}
	on := positional[0] == "on"
	if len(positional) > 1 {
		var d extensionDetail
		if err := c.Do(ctx, "PUT", "/api/v1/extensions/"+url.PathEscape(positional[1])+"/-/auto-upgrade", map[string]bool{"auto": on}, &d); err != nil {
			return err
		}
		key := "extmgr-cli.auto_upgrade_one_off"
		if on {
			key = "extmgr-cli.auto_upgrade_one_on"
		}
		fmt.Fprintln(stdout, i18n.T(l, key, i18n.Args{"id": d.ID}))
		return nil
	}
	var v upgradesView
	if err := c.Do(ctx, "PUT", "/api/v1/extensions/-/upgrades", map[string]bool{"auto": on}, &v); err != nil {
		return err
	}
	fmt.Fprintln(stdout, autoUpgradeLine(l, v.Auto))
	if v.Auto && len(v.Off) > 0 {
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.auto_upgrade_off_ones", i18n.Args{"list": cliList(l, v.Off)}))
	}
	return nil
}

func (c *Client) upgrades(ctx context.Context, stdout io.Writer, consentText func(i18n.Lang, UpgradeConsent) string) error {
	l := c.Lang()
	var v upgradesView
	if err := c.Do(ctx, "GET", "/api/v1/extensions/-/upgrades", nil, &v); err != nil {
		return err
	}
	printUpgrades(l, stdout, v, consentText)
	return nil
}

// printPreview is what an install or upgrade will do, in l (the hub wrote the permission lines and warnings in the
// language the command asked for, Client.call).
func printPreview(l i18n.Lang, w io.Writer, pv *extension.Preview) {
	m := pv.Manifest
	if pv.RenameFrom != "" {
		fmt.Fprintln(w, i18n.T(l, "extension-identity.confirmation", i18n.Args{"from": pv.RenameFrom, "to": m.ID}))
	}
	if pv.Upgrade {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_upgrade", i18n.Args{"id": m.ID, "from": pv.From, "to": m.Version}))
	} else {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_install", i18n.Args{"id": m.ID, "version": m.Version, "name": m.Name}))
	}
	if m.Publisher != "" {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_publisher", i18n.Args{"publisher": m.Publisher}))
	}
	if m.Description != "" {
		fmt.Fprintln(w, m.Description)
	}
	for point, ids := range m.Contributions() {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_provides", i18n.Args{"point": point, "list": cliList(l, ids)}))
	}
	fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_can"))
	if len(pv.Permissions) == 0 {
		fmt.Fprintln(w, "  "+i18n.T(l, "extmgr-cli.preview_no_program"))
	}
	for _, p := range pv.Permissions {
		fmt.Fprintln(w, "  · "+i18n.T(l, "extmgr-cli.preview_permission", i18n.Args{"title": p.Title, "detail": p.Detail}))
	}
	if pv.MorePermissions {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_more_permissions"))
	}
	for _, warn := range pv.Warnings {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.preview_note", i18n.Args{"text": warn}))
	}
}

func confirm(l i18n.Lang, stdin io.Reader, stdout io.Writer) bool {
	fmt.Fprint(stdout, i18n.T(l, "extmgr-cli.confirm")+" [y/N] ")
	line, _ := bufio.NewReader(stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

// autoUpgradeLine is whether market extensions upgrade themselves.
func autoUpgradeLine(l i18n.Lang, on bool) string {
	if on {
		return i18n.T(l, "extmgr-cli.auto_upgrade_on")
	}
	return i18n.T(l, "extmgr-cli.auto_upgrade_off")
}

// readSecret reads a secret from the terminal without echo, or the first line of a pipe.
func readSecret(l i18n.Lang, stdin io.Reader, stdout io.Writer) (string, error) {
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(stdout, i18n.T(l, "extmgr-cli.secret_prompt")+" ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stdout)
		return strings.TrimSpace(string(b)), err
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// printUpgrades lists the newer versions by what happens to them.
func printUpgrades(l i18n.Lang, w io.Writer, v upgradesView, consentText func(i18n.Lang, UpgradeConsent) string) {
	fmt.Fprintln(w, autoUpgradeLine(l, v.Auto))
	groups := []struct {
		title  string
		states []string
	}{
		{"extmgr-cli.upgrades_available", []string{upgradeAvailable, upgradeWaitingIdle, upgradeOff, upgradeFailed, upgradeIncompatible}},
		{"extmgr-cli.upgrades_needs_consent", []string{upgradeNeedsConsent}},
		{"extmgr-cli.upgrades_skipped", []string{upgradeSkipped}},
	}
	what := map[string]string{upgradeAvailable: "extmgr-cli.upgrade_state_available", upgradeWaitingIdle: "extmgr-cli.upgrade_state_waiting_idle",
		upgradeOff: "extmgr-cli.upgrade_state_off", upgradeFailed: "extmgr-cli.upgrade_state_failed",
		upgradeIncompatible: "extmgr-cli.upgrade_state_incompatible", upgradeSkipped: "extmgr-cli.upgrade_state_skipped"}
	any := false
	for _, g := range groups {
		var lines []string
		for _, up := range v.Upgrades {
			if !slices.Contains(g.states, up.State) {
				continue
			}
			line := fmt.Sprintf("  %-20s %s → %s", up.ID, up.From, up.To)
			switch {
			case up.State == upgradeNeedsConsent:
				// A renamed extension is in its market under its new ID (#2511).
				line += "  " + i18n.T(l, "extmgr-cli.upgrade_consent", i18n.Args{"detail": consentText(l, up.UpgradeConsent),
					"command": clitext.Named("personad extension install market:" + up.Market + "/" + cmp.Or(up.RenameTo, up.ID))})
			case up.Detail != "":
				line += "  " + i18n.T(l, "extmgr-cli.upgrade_state_detail", i18n.Args{"state": i18n.T(l, what[up.State]), "detail": up.Detail})
			default:
				line += "  " + i18n.T(l, what[up.State])
			}
			lines = append(lines, line)
		}
		if len(lines) > 0 {
			any = true
			fmt.Fprintln(w, i18n.T(l, g.title))
			for _, line := range lines {
				fmt.Fprintln(w, line)
			}
		}
	}
	if !any {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.upgrades_none"))
	}
}

// signatureLabel is a market's signature in a line of the command line.
func signatureLabel(l i18n.Lang, s marketSignatureView) string {
	switch s.State {
	case extension.SigSigned:
		return i18n.T(l, "extmgr-cli.signature_signed", i18n.Args{"key": s.KeyID})
	case extension.SigInvalid:
		return i18n.T(l, "extmgr-cli.signature_invalid")
	case extension.SigKeyChanged:
		return i18n.T(l, "extmgr-cli.signature_key_changed", i18n.Args{"key": s.KeyID})
	}
	return i18n.T(l, "extmgr-cli.signature_unsigned")
}

// printBundle says what installs with a preview: its dependencies and their state, the previews that come along
// (each with what it may do), and what no market has.
func printBundle(l i18n.Lang, w io.Writer, pv *extension.Preview) {
	for _, d := range pv.Depends {
		state := ""
		switch d.State {
		case extension.DepOK:
			state = i18n.T(l, "extmgr-cli.dep_ok")
		case extension.DepMissing:
			state = i18n.T(l, "extmgr-cli.dep_missing")
		case extension.DepDisabled:
			state = i18n.T(l, "extmgr-cli.dep_disabled")
		case extension.DepOld:
			state = i18n.T(l, "extmgr-cli.dep_old", i18n.Args{"version": d.Installed})
		}
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.dep", i18n.Args{"id": d.ID, "version": d.Version, "state": state}))
	}
	if len(pv.Bundle) > 0 {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.bundle"))
	}
	for _, b := range pv.Bundle {
		key := "extmgr-cli.bundle_install"
		if b.Upgrade {
			key = "extmgr-cli.bundle_upgrade"
		}
		fmt.Fprintln(w, "  "+i18n.T(l, key, i18n.Args{"id": b.Manifest.ID, "version": b.Manifest.Version, "name": b.Manifest.Name}))
		for _, p := range b.Permissions {
			fmt.Fprintln(w, "    · "+i18n.T(l, "extmgr-cli.preview_permission", i18n.Args{"title": p.Title, "detail": p.Detail}))
		}
	}
	for _, u := range pv.Unresolved {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.unresolved", i18n.Args{"id": u}))
	}
}

// bundleRefs are a preview's bundle as the install request sends it back.
func bundleRefs(pv *extension.Preview) []bundleRef {
	out := []bundleRef{}
	for _, b := range pv.Bundle {
		out = append(out, bundleRef{PreviewID: b.ID, Digest: b.Digest})
	}
	return out
}

type bundleRef struct {
	PreviewID string `json:"preview_id"`
	Digest    string `json:"permissions_digest"`
}

type marketView struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Spec       string              `json:"spec"`
	HasToken   bool                `json:"has_token"`
	Extensions int                 `json:"extensions"`
	Warnings   []string            `json:"warnings"`
	Error      string              `json:"error"`
	Signature  marketSignatureView `json:"signature"`
}
type marketSignatureView struct {
	State string `json:"state"`
	KeyID string `json:"key_id"`
}

type catalogItem struct {
	Market      string `json:"market"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Problem     string `json:"problem"`
	Installed   string `json:"installed"`
	Upgradable  bool   `json:"upgradable"`
}

type upgradesView struct {
	Auto     bool          `json:"auto"`
	Upgrades []upgradeView `json:"upgrades"`
	Off      []string      `json:"off"`
}
type upgradeView struct {
	UpgradeConsent
	ID     string `json:"id"`
	Market string `json:"market"`
	From   string `json:"from"`
	To     string `json:"to"`
	State  string `json:"state"`
}

// UpgradeConsent is the part of an upgrade used to describe its consent requirement.
type UpgradeConsent struct {
	RenameFrom       string                     `json:"rename_from"`
	RenameTo         string                     `json:"rename_to"`
	AddedPermissions []extension.PermissionLine `json:"added_permissions"`
	Detail           string                     `json:"detail"`
}

const (
	upgradeAvailable    = "available"        // it goes in at the next look
	upgradeWaitingIdle  = "waiting_idle"     // the plugin (or the assistant) is busy
	upgradeNeedsConsent = "needs_permission" // it asks for more: the user confirms it in the app
	upgradeOff          = "off"              // auto-upgrade is off for it (or for all), or paused while it is switched off
	upgradeSkipped      = "skipped"          // this version rolled back: not tried again
	upgradeFailed       = "failed"           // installing it failed: tried again after the market's next read
	upgradeIncompatible = "incompatible"     // no package for this hub, or a newer hub needed
)
