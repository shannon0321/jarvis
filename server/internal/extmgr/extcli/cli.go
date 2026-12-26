package extcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/clitext"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// `personad extension …` on the hub's machine: what installs, upgrades and removes
// extensions. It talks to the running hub over loopback with the master token in hub.json, like `hub admin`.
// `personad ext …` is the same, and so is `personad plugin …` (its name before #1844).

const extensionUsage = `usage: personad extension <command> (also: personad ext, personad plugin)
  list                              the extensions and their state
  show <id>                         one extension: permissions, settings, secrets set or not
  install <source> [--yes]          install (source: a directory, dir:/p, file:/p.tar.gz | .zip,
                                    https://…/p.tar.gz#sha256=<hex>, remote:rpc=/p.sock,http=/q.sock);
                                    shows what it may do and asks first unless --yes
  upgrade <id> <source> [--yes]     a newer version of an installed extension
  rollback <id>                     back to the version before the last upgrade
  attach <id> remote:rpc=/p.sock,http=/q.sock
                                    reach an installed package's program, running on its own at the same version, on
                                    its sockets; the package, settings, secrets and data stay
  detach <id>                       run the attached package's program here again
  enable <id> | disable <id> [--cascade]
                                    --cascade: the extensions that depend on it are switched off too
  sandbox <id> on|off|default       control whether it runs in a sandbox (default: on)
  auth <id> [login|logout]          an extension's sign-in (manifest.auth): its state; login shows the link, code and QR
                                    code here and waits until it is done; logout signs it out
  config <id> key=value …           set settings (a value is JSON when it parses, text otherwise)
  secret <id> <name>                set a secret, read from stdin (never an argument)
  secret <id> <name> --delete
  uninstall <id> [--keep-data] [--cascade] [--members]
                                    --members: a pack's members go with it
  market list                       the extension markets this hub reads
  market add <spec> [--token]       a market: https://example.com/extensions/ (its persona-extensions.json),
                                    a .json URL, github:owner/repo[@ref] or
                                    git:<address>[#branch]; --token reads one from stdin, --token-from=<market id>
                                    uses that registered market's token (never shown)
  market set-spec <id> <spec>       the market moved (a renamed repository): same id, so what was installed from it
                                    stays its own
  market remove <id> | refresh <id>
  market token <id> [--clear]       set the market's token (read from stdin) and read it again; --clear removes it
  search [words]                    the markets' extensions
  install market:<market>/<id>      install (or upgrade) one of a market's extensions
  auto-upgrade on|off [<id>]        market extensions upgrade themselves (all of them, or one)
  upgrades                          newer versions: going in, waiting for your confirmation, skipped
  audit [<id>] [--limit=N]          who installed, switched, signed in, deleted what, and when, newest first
                                    (an extension, a connector, feishu for the Feishu bot; all of them without an id)`

// Hooks provide the commands and response formatting owned by the manager.
type Hooks struct {
	Connect            func(i18n.Lang) (*Client, error)
	Auth               func(context.Context, *Client, []string, io.Reader, io.Writer) error
	Audit              func(context.Context, *Client, []string, io.Writer) error
	NewDetail          func() any
	UpgradeConsentText func(i18n.Lang, UpgradeConsent) string
}

// Run runs the extension command with the given arguments and terminal streams.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, hooks Hooks) error {
	if len(args) == 0 {
		return errors.New(clitext.Named(extensionUsage + extensionBuildUsage))
	}
	switch args[0] {
	case "new", "test", "pack":
		return extensionBuildCommand(ctx, args, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, clitext.Named(extensionUsage+extensionBuildUsage))
		return nil
	}

	// Reject a mistyped option before opening the hub configuration or making a request.
	cmd := args[0]
	positional, options, err := parseExtensionArgs(args)
	if err != nil {
		return err
	}
	c, err := hooks.Connect(i18n.Terminal())
	if err != nil {
		return err
	}
	switch cmd {
	case "dev":
		return c.dev(ctx, dirArg(positional), stdout, stderr)
	case "list":
		return c.list(ctx, stdout)
	case "show":
		return c.show(ctx, positional[0], stdout, hooks.NewDetail())
	case "install":
		return c.install(ctx, "", positional[0], slices.Contains(options, "--yes"), stdin, stdout)
	case "upgrade":
		return c.install(ctx, positional[0], positional[1], slices.Contains(options, "--yes"), stdin, stdout)
	case "market":
		return c.market(ctx, positional, options, stdin, stdout)
	case "search":
		return c.search(ctx, positional, stdout)
	case "auto-upgrade":
		return c.autoUpgrade(ctx, positional, stdout)
	case "audit":
		return hooks.Audit(ctx, c, args[1:], stdout)
	case "upgrades":
		return c.upgrades(ctx, stdout, hooks.UpgradeConsentText)
	case "rollback":
		return c.rollback(ctx, positional[0], stdout)
	case "attach", "detach":
		return c.setAttachment(ctx, cmd, positional, stdout)
	case "enable", "disable":
		return c.setEnabled(ctx, positional[0], cmd == "enable", slices.Contains(options, "--cascade"), stdout)
	case "auth":
		return hooks.Auth(ctx, c, positional, stdin, stdout)
	case "sandbox":
		return c.sandbox(ctx, positional[0], positional[1], stdout)
	case "config":
		return c.configure(ctx, positional[0], positional[1:], stdout)
	case "secret":
		return c.secret(ctx, positional[0], positional[1], slices.Contains(options, "--delete"), stdin, stdout)
	case "uninstall":
		return c.uninstall(ctx, positional[0], options, stdout, stderr)
	case "contributions":
		return c.contributions(ctx, positional[0], stdout)
	case "contribution":
		return c.setContribution(ctx, positional[0], positional[1], positional[2], stdout)
	}
	return unknownExtensionCommand(cmd)
}

func (c *Client) list(ctx context.Context, stdout io.Writer) error {
	l := c.Lang()
	var out struct {
		Extensions []extensionView `json:"extensions"`
		Legacy     []extensionView `json:"plugins"` // a hub before #1844
	}
	if err := c.Do(ctx, "GET", "/api/v1/extensions", nil, &out); err != nil {
		return err
	}
	out.Extensions = append(out.Extensions, out.Legacy...)
	if len(out.Extensions) == 0 {
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.list_empty"))
	}
	for _, p := range out.Extensions {
		line := fmt.Sprintf("%-20s %-10s %-9s %-12s %s", p.ID, p.Version, p.Source, p.Status, p.Name)
		if p.Error != "" {
			line += i18n.T(l, "extmgr-cli.paren", i18n.Args{"text": p.Error})
		}
		if len(p.NeedsSetup) > 0 {
			line += i18n.T(l, "extmgr-cli.list_needs_setup", i18n.Args{"list": cliList(l, p.NeedsSetup)})
		}
		line += attachedLine(l, p.Attached, p.Error == "")
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}
	return nil
}

func (c *Client) show(ctx context.Context, id string, stdout io.Writer, d any) error {
	if err := c.Do(ctx, "GET", "/api/v1/extensions/"+url.PathEscape(id)+"/-/", nil, d); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(d, "", "  ")
	fmt.Fprintln(stdout, string(b))
	return nil
}

func (c *Client) setAttachment(ctx context.Context, cmd string, positional []string, stdout io.Writer) error {
	l := c.Lang()
	body := map[string]string{}
	if cmd == "attach" {
		body["source"] = positional[1]
	}
	var d extensionDetail
	if err := c.Do(ctx, "POST", "/api/v1/extensions/"+url.PathEscape(positional[0])+"/-/"+cmd, body, &d); err != nil {
		return err
	}
	fmt.Fprintln(stdout, idStatus(l, d))
	return nil
}

func (c *Client) setEnabled(ctx context.Context, id string, enabled, cascade bool, stdout io.Writer) error {
	l := c.Lang()
	var d extensionDetail
	body := map[string]bool{"enabled": enabled, "cascade": cascade}
	if err := c.Do(ctx, "PUT", "/api/v1/extensions/"+url.PathEscape(id)+"/-/enabled", body, &d); err != nil {
		return err
	}
	fmt.Fprintln(stdout, idStatus(l, d))
	return nil
}

func (c *Client) sandbox(ctx context.Context, id, mode string, stdout io.Writer) error {
	l := c.Lang()
	var on *bool
	switch mode {
	case "on", "off":
		v := mode == "on"
		on = &v
	case "default":
	default:
		return errors.New("personad extension sandbox <id> on|off|default")
	}
	var d extensionDetail
	if err := c.Do(ctx, "PUT", "/api/v1/extensions/"+url.PathEscape(id)+"/-/sandbox", map[string]*bool{"enabled": on}, &d); err != nil {
		return err
	}
	switch sb := d.Sandbox; {
	case sb == nil:
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.sandbox_none", i18n.Args{"id": d.ID}))
	case sb.Enabled && sb.Active:
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.sandbox_active", i18n.Args{"id": d.ID}))
	case sb.Enabled:
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.sandbox_proxy_only", i18n.Args{"id": d.ID, "why": sb.Why}))
	default:
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.sandbox_off", i18n.Args{"id": d.ID}))
	}
	return nil
}

func (c *Client) configure(ctx context.Context, id string, values []string, stdout io.Writer) error {
	l := c.Lang()
	var d extensionDetail
	if err := c.Do(ctx, "GET", "/api/v1/extensions/"+url.PathEscape(id)+"/-/", nil, &d); err != nil {
		return err
	}
	cfg := map[string]json.RawMessage{}
	_ = json.Unmarshal(d.Config, &cfg)
	for _, kv := range values {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("%q is not key=value", kv)
		}
		if v == "" {
			delete(cfg, k)
			continue
		}
		if json.Valid([]byte(v)) {
			cfg[k] = json.RawMessage(v)
		} else {
			cfg[k], _ = json.Marshal(v)
		}
	}
	if err := c.Do(ctx, "PUT", "/api/v1/extensions/"+url.PathEscape(id)+"/-/config", map[string]any{"config": cfg}, &d); err != nil {
		return err
	}
	fmt.Fprintln(stdout, idStatus(l, d))
	return nil
}

func (c *Client) secret(ctx context.Context, id, name string, deleteSecret bool, stdin io.Reader, stdout io.Writer) error {
	l := c.Lang()
	path := "/api/v1/extensions/" + url.PathEscape(id) + "/-/secrets/" + url.PathEscape(name)
	var d extensionDetail
	if deleteSecret {
		if err := c.Do(ctx, "DELETE", path, nil, &d); err != nil {
			return err
		}
		fmt.Fprintln(stdout, i18n.T(l, "extmgr-cli.secret_deleted", i18n.Args{"id": d.ID, "name": name}))
		return nil
	}
	value, err := readSecret(l, stdin, stdout)
	if err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" { // the hub would refuse it with a size error
		return errors.New(i18n.T(l, "extmgr-cli.secret_empty"))
	}
	if err := c.Do(ctx, "PUT", path, map[string]string{"value": value}, &d); err != nil {
		return err
	}
	fmt.Fprintln(stdout, idStatus(l, d))
	return nil
}

func unknownExtensionCommand(name string) error {
	return fmt.Errorf("unknown extension command %q\n%s\n%s", name, clitext.Named(extensionUsage), extensionModelUsage)
}

// extensionArgs is what a hub command takes (extensionUsage).
type extensionArgs struct {
	min, max  int      // positional arguments (a market command's include its own word); max -1: any number
	options   []string // exact words; one ending in "=" takes a value after it (--token-from=<id>)
	exclusive bool     // at most one of the options
	usage     string   // printed with a mistake; extensionUsage when empty
}

// extensionCommandArgs are the hub commands and their arguments; `audit` parses its own, and new / test / pack need
// no hub.
var extensionCommandArgs = map[string]extensionArgs{
	"list":            {},
	"upgrades":        {},
	"show":            {min: 1, max: 1},
	"rollback":        {min: 1, max: 1},
	"attach":          {min: 2, max: 2},
	"detach":          {min: 1, max: 1},
	"install":         {min: 1, max: 1, options: []string{"--yes"}},
	"upgrade":         {min: 2, max: 2, options: []string{"--yes"}},
	"enable":          {min: 1, max: 1, options: []string{"--cascade"}},
	"disable":         {min: 1, max: 1, options: []string{"--cascade"}},
	"sandbox":         {min: 2, max: 2},
	"auth":            {min: 1, max: 2},
	"config":          {min: 2, max: -1},
	"secret":          {min: 2, max: 2, options: []string{"--delete"}},
	"uninstall":       {min: 1, max: 1, options: []string{"--keep-data", "--cascade", "--members"}},
	"search":          {max: -1},
	"auto-upgrade":    {min: 1, max: 2},
	"dev":             {max: 1},
	"contributions":   {min: 1, max: 1, usage: extensionModelUsage},
	"contribution":    {min: 3, max: 3, usage: extensionModelUsage},
	"market list":     {min: 1, max: 1},
	"market add":      {min: 2, max: 2, options: []string{"--token", "--token-from="}, exclusive: true},
	"market set-spec": {min: 3, max: 3},
	"market remove":   {min: 2, max: 2},
	"market refresh":  {min: 2, max: 2},
	"market token":    {min: 2, max: 2, options: []string{"--clear"}},
}

// isExtensionOption is a word that is not a positional argument.
func isExtensionOption(a string) bool { return len(a) > 1 && strings.HasPrefix(a, "-") }

// parseExtensionArgs refuses a hub command line extensionCommandArgs does not allow: an unknown command, an option
// the command does not take, a missing or an extra argument.
func parseExtensionArgs(args []string) (positional, options []string, err error) {
	if args[0] == "audit" {
		return nil, nil, nil
	}
	for _, a := range args[1:] {
		if isExtensionOption(a) {
			options = append(options, a)
		} else {
			positional = append(positional, a)
		}
	}
	name := args[0]
	if name == "market" {
		if len(positional) == 0 {
			return nil, nil, errors.New(clitext.Named(extensionUsage))
		}
		name += " " + positional[0]
	}
	spec, ok := extensionCommandArgs[name]
	if !ok {
		return nil, nil, unknownExtensionCommand(name)
	}
	usage := clitext.Named(extensionUsage)
	if spec.usage != "" {
		usage = spec.usage
	}
	mistake := func(format string, a ...any) error {
		return fmt.Errorf("%s: %s\n%s", clitext.Named("personad extension "+name), fmt.Sprintf(format, a...), usage)
	}
	for _, o := range options {
		known := func(want string) bool { return o == want || strings.HasSuffix(want, "=") && strings.HasPrefix(o, want) }
		switch {
		case strings.HasSuffix(o, "=") && slices.Contains(spec.options, o): // --token-from= with nothing after it
			return nil, nil, mistake("%s needs a value", o)
		case !slices.ContainsFunc(spec.options, known):
			return nil, nil, mistake("unknown option %q", o)
		case spec.exclusive && o != options[0]:
			return nil, nil, mistake("%q and %q do not go together", options[0], o)
		}
	}
	if len(positional) < spec.min {
		return nil, nil, errors.New(usage)
	}
	if spec.max >= 0 && len(positional) > spec.max {
		return nil, nil, mistake("unexpected argument %q", positional[spec.max])
	}
	return positional, options, nil
}

// cliList joins a command line's list in l.
func cliList(l i18n.Lang, items []string) string {
	return strings.Join(items, i18n.T(l, "extmgr-cli.list_separator"))
}

// idStatus is an extension's state after a command changed it: its ID and status word.
func idStatus(l i18n.Lang, d extensionDetail) string {
	return i18n.T(l, "extmgr-cli.id_status", i18n.Args{"id": d.ID, "status": d.Status})
}

// attachedLine is what `extension list` adds for an attached extension: online or offline and since when, why it is
// offline when the line does not say it yet, and the version the program says it is when that was not approved.
func attachedLine(l i18n.Lang, a *extensionAttached, withError bool) string {
	if a == nil {
		return ""
	}
	line := i18n.T(l, "extmgr-cli.attached_offline")
	if a.Online {
		line = i18n.T(l, "extmgr-cli.attached_online")
	}
	if !a.Since.IsZero() {
		line += i18n.T(l, "extmgr-cli.attached_since", i18n.Args{"time": a.Since.Format("01-02 15:04:05")})
	}
	if withError && a.Error != "" {
		line += i18n.T(l, "extmgr-cli.attached_error", i18n.Args{"error": a.Error})
	}
	if a.Version != "" {
		line += i18n.T(l, "extmgr-cli.attached_version", i18n.Args{"version": a.Version})
	}
	return line
}

// Client calls the hub for a command; lang is the terminal's (i18n.Terminal), what the command prints in
// and asks the hub to write its text in.
type Client struct {
	listen string
	token  string
	lang   i18n.Lang
}

// NewClient connects extension commands to the local hub.
func NewClient(listen, token string, lang i18n.Lang) *Client {
	return &Client{listen: listen, token: token, lang: lang}
}

// Lang is the client's language: an unset one is English, as i18n.Terminal's is without a locale, so what the client
// words itself and what it asks the hub for always agree.
func (c *Client) Lang() i18n.Lang { return c.lang.Or(i18n.En) }

// Do calls the hub on this machine from loopback (managerconf.CLIHubURL, CLIDial) with the master token.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	err := c.call(ctx, method, path, body, out)
	if legacy, ok := strings.CutPrefix(path, "/api/v1/extensions"); ok && errors.Is(err, errNoRoute) {
		// A hub before #1844 (not restarted since this binary came): the old paths.
		err = c.call(ctx, method, "/api/v1/plugins"+legacy, body, out)
	}
	if errors.Is(err, errNoRoute) {
		return errors.New(i18n.T(c.Lang(), "extmgr-cli.hub_too_old"))
	}
	return err
}

// errNoRoute is a 404 that is not the hub's JSON answer: the hub has no such route.
var errNoRoute = errors.New("no such route")

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	_, port, err := net.SplitHostPort(c.listen)
	if n, perr := strconv.Atoi(port); err != nil || perr != nil || n <= 0 || n > 65535 {
		return errors.New("hub.json listen has no valid port")
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, managerconf.CLIHubURL(c.listen)+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	// The hub's text (errors, permission lines, statuses it words) comes in the terminal's language, not the user
	// language an app last set (#5520).
	req.Header.Set("Accept-Language", string(c.Lang()))
	transport := &http.Transport{Proxy: nil, DialContext: managerconf.CLIDial}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 10 * time.Minute, Transport: transport} // a download may take a while
	res, err := client.Do(req)
	if err != nil {
		var ne *net.OpError
		if errors.As(err, &ne) {
			return errors.New(i18n.T(c.Lang(), "extmgr-cli.hub_not_running"))
		}
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode == http.StatusNotFound && !json.Valid(data) {
		return errNoRoute
	}
	if res.StatusCode != http.StatusOK {
		why := apierr.Describe(data) // with the cause the hub moved to detail (#5728)
		if why == "" {
			why = strings.TrimSpace(string(data))
		}
		return errors.New(i18n.T(c.Lang(), "extmgr-cli.http_error", i18n.Args{"error": why, "status": res.StatusCode}))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// These views decode the fields used by the terminal commands.
type extensionView struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Status     string             `json:"status"`
	Error      string             `json:"error"`
	Version    string             `json:"version"`
	Source     string             `json:"source"`
	NeedsSetup []string           `json:"needs_setup"`
	Attached   *extensionAttached `json:"attached"`
}
type extensionAttached struct {
	Online  bool      `json:"online"`
	Since   time.Time `json:"since"`
	Error   string    `json:"error"`
	Version string    `json:"version"`
}
type extensionDetail struct {
	extensionView
	Config  json.RawMessage `json:"config"`
	Sandbox *struct {
		Enabled bool   `json:"enabled"`
		Active  bool   `json:"active"`
		Why     string `json:"why"`
	} `json:"sandbox"`
	Contributions []contributionView `json:"contributions"`
}
