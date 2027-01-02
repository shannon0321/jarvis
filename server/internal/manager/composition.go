package manager

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/sdk/go/wire"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/keyrotate"
	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/devices"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/errreport"
	"github.com/shannon0321/jarvis/server/internal/extmgr"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// RunAssistant is `personad assistant`. The hub's child reads its token from stdin, an external manager uses
// PERSONA_ASSISTANT_TOKEN, and the built-in service uses its manager.json binding.
func RunAssistant(ctx context.Context, build update.Build, stdin io.Reader) error {
	return RunAssistantWith(ctx, build, stdin, MainHooks{})
}

// ServiceReload binds a verified replacement's admission fence to the service it checks.
type ServiceReload struct {
	Check      assistant.Idle
	PauseTools func() func()
}

// MainHooks are what a caller of RunAssistantWith gets of the running manager besides.
type MainHooks struct {
	Ready func(ServiceReload)
}

// RunAssistantWith runs the built-in manager with lifecycle hooks.
func RunAssistantWith(ctx context.Context, build update.Build, stdin io.Reader, h MainHooks) error {
	errs := newErrorTee(build) // its log's error lines become error reports
	logger := log.New(errs, "assistant: ", log.LstdFlags)
	home := identity.HomeDir()
	cfg, err := managerconf.ReadHubConfig(home)
	if err != nil {
		return err
	}
	deploy := identity.Getenv("PERSONA_ASSISTANT_DEPLOY")
	if deploy == "" {
		deploy = "external"
	}
	var token, hub, fingerprint string
	if deploy == managerconf.DeployService {
		// A service of its own on the hub's machine (hub.json assistant.mode service): bound once with a one-time
		// code (`persona-manager join --builtin`), its hub, token and fingerprint in its manager.json; no stdin.
		b, err := managerconf.ReadBinding(home)
		if err != nil {
			return err
		}
		token, hub, fingerprint = b.Token, b.Hub, b.Fingerprint
		// The hub takes the token before anything else of it happens (its configuration and files moved, its own
		// database made or its data moved, its computers and extensions run): any refusal is a revoke.
		var client *http.Client
		if fingerprint != "" {
			client = pinnedHTTPClient(fingerprint)
		}
		if err := tokenTaken(ctx, hub, token, client, logger.Printf); err != nil {
			return err
		}
	} else {
		token = strings.TrimSpace(identity.Getenv("PERSONA_ASSISTANT_TOKEN"))
		if token == "" && stdin != nil {
			r := bufio.NewReader(stdin)
			line, _ := r.ReadString('\n')
			token = strings.TrimSpace(line)
			// Handed the token on stdin (by the hub that started it): it stops when stdin closes, the hub gone.
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			go func() {
				_, _ = io.Copy(io.Discard, r)
				logger.Printf("stdin closed (the hub that started it is gone): stopping")
				cancel()
			}()
		}
		if token == "" {
			return errors.New("no bus token: set PERSONA_ASSISTANT_TOKEN (personad hub assistant-token prints one)")
		}
		if hub, fingerprint, err = externalHub(deploy, cfg.Listen); err != nil {
			return err
		}
	}
	path, err := cfg.ManagerDatabasePath(home)
	if err != nil {
		return err
	}
	file := managerconf.DefaultFile(home)
	var drop []string
	if deploy != "child" && deploy != managerconf.DeployService { // elsewhere: the hello's sections are the hub's hub.json's (legacy_config)
		drop = managerconf.HubOnly
	}
	ext, err := moveConfig(home, file, drop, logger.Printf)
	if err != nil {
		return err
	}
	moveFiles(home, logger.Printf)
	o := builtinFiles(home)
	o.ID, o.Hub, o.Token, o.Deploy, o.Errors = assistantwire.AssistantID, hub, token, deploy, errs
	// Its own service stops once the hub refuses its token (bound again, or a hub that starts the built-in manager
	// itself again): nothing of it runs next to the one that has the token (manager.RunBuiltin waits for a new one).
	o.Fingerprint, o.StopWhenRevoked, o.TokenFirst = fingerprint, deploy == managerconf.DeployService, deploy == managerconf.DeployService
	o.RotateSecretKey = true
	o.Logf, o.ExtConfig, o.Ready = logger.Printf, ext, h.Ready
	o.DatabasePath = path
	return run(ctx, build, o)
}

// tokenTaken dials the hub's bus once with token and hangs up (no handshake: no connection of the manager's is taken
// over): bus.ErrRevoked when the hub refuses the token in any way, nil when it took it, and nil too when it did not
// answer (the hub away: the manager runs as usual, and its bus stops it on a refusal later).
func tokenTaken(ctx context.Context, hub, token string, client *http.Client, logf func(string, ...any)) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ws, err := bus.Dial(ctx, hub, token, client)
	switch {
	case err == nil:
		_ = ws.Close(websocket.StatusNormalClosure, "token check")
		return nil
	case errors.Is(err, bus.ErrRevoked), errors.Is(err, bus.ErrRejected):
		return fmt.Errorf("%w (%v)", bus.ErrRevoked, err)
	}
	logf("the hub did not answer (%v): starting; the bus connects when it can", err)
	return nil
}

// builtinFiles are where the built-in manager's things are in the data directory home: its manager.json and its keys
// in its own directory (managers/assistant, managerconf.OwnFile), the extensions in the data directory (until they are a part of their own).
func builtinFiles(home string) runOptions {
	return runOptions{Dir: home, ConfigFile: managerconf.DefaultFile(home),
		SecretKey:  managerconf.OwnFile(home, managerconf.SecretKey),
		TailcatKey: managerconf.OwnFile(home, managerconf.TailcatKey)}
}

// moveFiles copies the built-in manager's keys from the data directory into its own directory, once
// (managerconf.MoveFiles), and says what it did; one it could not copy is read where it was (managerconf.OwnFile).
func moveFiles(home string, logf func(string, ...any)) {
	copied, err := managerconf.MoveFiles(home)
	if len(copied) > 0 {
		logf("files: copied %s from %s into %s (once; the data directory keeps them for an older build)",
			strings.Join(copied, ", "), home, managerconf.DefaultDir(home))
	}
	if err != nil {
		logf("files: %s: %v (a key not copied is read where it was)", managerconf.DefaultDir(home), err)
	}
}

// moveConfig takes the manager's sections out of the hub.json in hubDir into its manager.json, once
// (managerconf.MoveExcept), says what it did, and reads the configuration the extensions, connectors and bots run with
// (extmgr.LoadConfig), which run hands on as it is. A failed move, or a configuration that does not read, is an error
// the manager does not start with: it would run without its sections, the user's gate rules (lark_gate,
// connector_gate) among them, and the node would fall back to its own, which let every read through. Whatever starts
// it again (the hub's backoff for the built-in manager, the service for one made in the app) has it say why again,
// until the file is fixed.
func moveConfig(hubDir, file string, drop []string, logf func(string, ...any)) (*extmgr.Config, error) {
	rep, err := managerconf.MoveExcept(hubDir, file, drop)
	if err != nil {
		return nil, fmt.Errorf("configuration: %w (%s)", err, notStarting)
	}
	if len(rep.Moved) > 0 {
		logf("configuration: moved %s from hub.json into %s (once; hub.json keeps its copy for an older build, "+
			"which nothing here reads; the sections as they were are in %s)", strings.Join(rep.Moved, ", "), file, rep.Backup)
	}
	if len(rep.Ignored) > 0 {
		logf("configuration: %s: hub.json's copy differs from %s's, which is the one read; hub.json's is not used "+
			"(kept in %s)", strings.Join(rep.Ignored, ", "), file, rep.Backup)
	}
	if len(rep.Stale) > 0 {
		logf("configuration: hub.json's %s changed after they moved to %s, which is the one read: make the change there",
			strings.Join(rep.Stale, ", "), file)
	}
	for _, u := range rep.Untrimmed {
		logf("configuration: could not cut a copy of hub.json down to the moved sections (it may still hold "+
			"hub.json's secrets): %s", u)
	}
	cfg, err := extmgr.LoadConfig(hubDir, file)
	if err != nil {
		return nil, fmt.Errorf("configuration: %w (%s)", err, notStarting)
	}
	if err := assistant.ValidateOwnConfig(file); err != nil { // the hello's sections (owner, Agents, kb, models: ownconfig.go)
		return nil, fmt.Errorf("configuration: %s: %w (%s)", file, err, notStarting)
	}
	return cfg, nil
}

// notStarting ends moveConfig's errors.
const notStarting = "the manager does not start without its configuration: fix it, and it starts the next time"

// runOptions are who a manager is and where its things are: the assistant the hub starts (RunAssistant), or a manager made
// in the app with a manager.json of its own (runManagerProcess).
type runOptions struct {
	ID, Hub, Token, Deploy string
	// Fingerprint pins the hub's TLS key (its public port's self-signed certificate); "" trusts the system's CAs.
	Fingerprint string
	// Dir is its data directory: the extensions; and, unless the fields below say otherwise, secret.key.
	Dir string
	// SecretKey and TailcatKey are its own files (builtinFiles for the built-in manager); "" are Dir's (TailcatKey: the
	// machine's, tunnel.HubKeyPath).
	SecretKey, TailcatKey string
	// ConfigFile is its manager.json, with its sections of the configuration (internal/managerconf).
	ConfigFile string
	// ExtConfig is the configuration of its extensions, connectors and bots as moveConfig read it (nil: read there).
	ExtConfig    *extmgr.Config
	DatabasePath string
	// RotateSecretKey: the built-in manager's, whose secret.key started as a copy of the hub's, rotates it to a key
	// of its own once it runs on its own database (keyrotate). A manager made in the app made its own.
	RotateSecretKey bool
	// StopWhenRevoked: once the hub refuses the token, stop (bus.ErrRevoked) rather than try it every minute.
	StopWhenRevoked bool
	// TokenFirst (the built-in manager's own service, whose RunAssistant checked the token before anything else): any refusal
	// of it on a reconnect, a plain 401 too, stops it (bus.ErrRevoked): a hub that refuses it starts a built-in manager
	// of its own (a version from before this mode), or bound another service.
	TokenFirst bool
	Logf       func(format string, args ...any)
	// Ready supplies the service's reload controls before it connects to the hub.
	Ready func(ServiceReload)
	// Errors is the process's log writer that reports its error lines (newErrorTee); nil: run makes one.
	Errors *errorTee
}

// run is a manager's process: its database, the computers, the extensions and the assistant itself on the hub's
// bus, until ctx ends (or the token is refused, with StopWhenRevoked: bus.ErrRevoked).
func run(ctx context.Context, build update.Build, o runOptions) error {
	if o.Errors == nil {
		o.Errors = newErrorTee(build)
	}
	stderr := o.Errors
	version := build.Version
	hub, token, deploy, home := o.Hub, o.Token, o.Deploy, o.Dir
	logf := o.Logf
	if o.SecretKey == "" {
		o.SecretKey = filepath.Join(home, managerconf.SecretKey)
	}
	var httpClient *http.Client
	if o.Fingerprint != "" {
		httpClient = pinnedHTTPClient(o.Fingerprint)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	releaseWriter, err := dbpath.LockWriter(o.DatabasePath)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer releaseWriter()
	database, err := managerstore.Open(ctx, o.DatabasePath)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer database.Close()
	// Its own secret.key (keyrotate), before anything of it reads a secret; the old key's watcher, if any, stops
	// before the database closes.
	keyDone := make(chan struct{})
	if o.RotateSecretKey {
		pending, err := keyrotate.Rotate(ctx, database.DB, home, o.SecretKey, logf)
		if err != nil {
			return err
		}
		if pending {
			go func() {
				defer close(keyDone)
				keyrotate.KeepDropping(ctx, database.DB, home, o.SecretKey, logf)
			}()
		} else {
			close(keyDone)
		}
	} else {
		close(keyDone)
	}
	defer func() {
		stop()
		<-keyDone
	}()
	// The user's computers are the manager's: it connects them itself (internal/devices).
	var bh *assistant.BusHub
	var svc *assistant.Service
	var ext *extmgr.Manager
	dialRelay := func(ctx context.Context, query string) (*websocket.Conn, error) {
		return bus.DialAt(ctx, hub, token, httpClient, devicewire.RelayPath, query)
	}
	connected := func() bool { return bh.Connected() }
	// ConfigFile: its usage section (the account-pool gateways and their keys) is the devices', read and written there.
	devs := devices.New(devices.Options{Store: database, ConfigFile: o.ConfigFile, TailcatKey: o.TailcatKey, ManagerID: o.ID,
		Logf:         log.New(stderr, "devices: ", log.LstdFlags).Printf,
		ProjectState: func(st devicewire.States) devicewire.States { return svc.ProjectNodeStates(st) },
		Answer: func(ctx context.Context, machine, method string, params json.RawMessage) (any, bool, error) {
			return bh.HandleNodeRequest(ctx, svc, machine, method, params)
		},
		Event:    func(machine, event string, params json.RawMessage) bool { return svc.NodeEvent(machine, event, params) },
		Detached: func(machine string) { svc.NodeDetached(machine) },
		UpdatesStopped: func(ctx context.Context, machine, name, why string) error {
			return svc.NodeUpdatesStopped(ctx, machine, name, why)
		},
		NodeUpgrade:            func(machine string, step hookwire.NodeUpgradePayload) { svc.NodeUpgraded(machine, step) },
		HiddenAgentDirsChanged: func(machine string) { svc.HiddenAgentDirsChanged(machine) },
		Location:               func() *time.Location { return svc.NodeLocation() },
		UpdateHandoffGrace:     func() time.Duration { return svc.NodeUpdateHandoffGrace() },
		PromptLanguage:         func() string { return svc.NodePromptLanguage() },
		// The extensions' part of a node's connection and its events (internal/extmgr).
		Own:                func(ctx context.Context, machine string) map[string]json.RawMessage { return ext.Own(ctx, machine) },
		OnConnected:        func(machine string) { ext.NodeConnected(machine) },
		OnEvent:            func(machine, event string, params json.RawMessage) bool { return ext.NodeEvent(machine, event, params) },
		HeldChanged:        func(machine string) { svc.NodeHeldChanged(machine) },
		InteractionPending: func(machine, session string) bool { return svc != nil && svc.NodeInteractionPending(machine, session) },
		AdmitAgentInput: func(ctx context.Context, machine, method string, params json.RawMessage) (func(context.Context) error, func(), error) {
			return svc.AdmitAgentInput(ctx, machine, method, params)
		},
		// A node's new connection gets the launchers added in Persona, with their keys (models_launchers_push.go).
		// Not one waiting to be confirmed: it gets them when it is (trustChanged, machine_trust.go).
		NodeCalls: func(ctx context.Context, machine string) []devicewire.NodeCall {
			return svc.NodeConnectCalls(ctx, machine)
		},
		DialRelay: dialRelay,
		Connected: connected,
		// Official prepaid balances (DeepSeek, Moonshot / Kimi): the manager holds their sealed keys.
		LauncherBalances: func(ctx context.Context) ([]proto.UsageAccount, bool) {
			if svc == nil {
				return nil, false
			}
			return svc.LauncherBalances(ctx)
		},
		// Gateway launcher quotas through installed usage or quota extensions. Wait for ext.Started() so startup does
		// not race with extmgr initialization or burn a 5-minute poll interval before extensions are running.
		LauncherQuotas: func(ctx context.Context, skipUsageExtensions map[string]bool) ([]devices.LauncherQuotaGroup, bool) {
			if svc == nil || ext == nil {
				return nil, false
			}
			select {
			case <-ext.Started():
			case <-ctx.Done():
				return nil, false
			}
			return readLauncherQuotas(ctx, svc, extUsageAdapter{
				matching: ext.MatchingUsageExtension,
				hasQuota: ext.HasQuotaExtension,
				query: func(ctx context.Context, id, launcher string) ([]byte, error) {
					return ext.UsageQuery(ctx, id, launcher)
				},
			}, skipUsageExtensions, time.Now())
		},
		// Usage sources of type extension (#12402): the extensions are made below; ext is read when a source is due.
		UsageExtension: func(ctx context.Context, id, launcher string) (json.RawMessage, error) {
			if ext == nil {
				return nil, errors.New("extensions are not running")
			}
			return ext.UsageQuery(ctx, id, launcher)
		},
		Hub: lazyHost{c: func() *bus.Client { return bh.Client() }}})
	// The extensions, connectors and bots (internal/extmgr): the data directory here, its own sections in manager.json
	// (as moveConfig read and checked them) and its own secret.key.
	ext = extmgr.New(extmgr.Options{Dir: home, ConfigFile: o.ConfigFile, Config: o.ExtConfig, SecretKey: o.SecretKey,
		Store: database, Build: build, ManagerID: o.ID, HubURL: hub, HubClient: httpClient, HubProofKey: extwire.ProofKey(token),
		Logf: log.New(stderr, "extensions: ", log.LstdFlags).Printf,
		Hub:  lazyHost{c: func() *bus.Client { return bh.Client() }, b: func() *assistant.BusHub { return bh }}, Devices: devs,
		Assistant: func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
			return bh.Answer(ctx, method, params)
		},
		AssistantEvent: func(event string, params json.RawMessage) { bh.TellLocal(event, params) },
		TranscriptionChanged: func() {
			if svc != nil {
				svc.TranscriptionReadinessChanged()
			}
		},
		ToolsChanged: func() {
			if svc != nil {
				svc.ExtensionToolsChanged()
			}
		},
		AssistantTools: func() []proto.Tool { return svc.Tools(context.Background()) },
		// The model providers' keys that are references, for their provider extensions' details (launcher_secrets.go).
		LauncherReferences: func(ctx context.Context) []extwire.LauncherReference { return svc.LauncherReferences(ctx) },
		AssistantMachine:   func() string { machine, _ := svc.ExtensionPlacement(); return machine },
		Ask:                func(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) { return svc.AskCard(ctx, ix) },
		AskPrepared: func(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
			return svc.AskPreparedCard(ctx, ix, op)
		},
		DialRelay: dialRelay,
		Connected: connected,
		Connection: func() any {
			if p := bh.Client().Peer(); p != nil {
				return p
			}
			return nil
		},
		Lang:     func() i18n.Lang { return svc.Language(context.Background()) },
		Timezone: func() string { _, timezone := svc.ExtensionPlacement(); return timezone },
		// The assistant's routes the app shows only when this manager serves them.
		Features: []string{assistantwire.FeatureSettingsWiring, assistantwire.FeatureWiringSourceMachines, assistantwire.FeatureWiringAndroidStatus}})
	o.Errors.ext.Store(ext)
	bh = assistant.NewBusHub(assistant.BusOptions{ID: o.ID, Hub: hub, Token: token, HTTPClient: httpClient, Version: version, Deploy: deploy,
		ConfigFile: o.ConfigFile, Outbox: database,
		Logf: logf, Devices: devs, Extensions: ext, StopWhenRevoked: o.StopWhenRevoked, StopWhenRejected: o.TokenFirst})
	// The model providers' keys are sealed with its own secret.key.
	assistantStore := repositorystore.New(database)
	svc = assistant.New(assistant.Options{Hub: bh, Store: func() assistant.Store { return assistantStore }, Logf: logf, Devices: devs,
		SecretKey: o.SecretKey,
		Trust:     devs, AgentDirs: devs, ID: o.ID, Build: version, RepositoryConfig: o.ConfigFile,
		RemoteImageCache: filepath.Join(home, "cache", "remote-images"),
		LauncherModels:   modelcatalog.NewCache(filepath.Join(home, "cache", "launcher-models"), time.Now, logf),
		Secrets:          ext, MachineControls: ext, Wiring: ext, AuthRelay: ext})
	svc.SetExtensions(ext) // the connectors', Cua's and ego's tools, in this process (fleet_tools.go)
	// When the north star's recording began (north_star.go).
	go svc.RecordNorthStarStart(ctx)
	idle := func(ctx context.Context) (func() bool, string) {
		commit, why := bh.Idle(ctx, svc, ext, devs.Resident)
		if commit == nil {
			return nil, why
		}
		if why := devs.ReloadBlocker(); why != "" {
			return nil, why
		}
		return commit, ""
	}
	reload := ServiceReload{Check: idle, PauseTools: func() func() { return bh.PauseTools(svc) }}
	if o.Ready != nil {
		o.Ready(reload)
	}
	var rejoin atomic.Bool
	if o.ID == assistantwire.AssistantID && (deploy == "child" || deploy == managerconf.DeployService) {
		closeControl, err := managerHandover(ctx, home, deploy, reload, func() { bh.ResumeAdmission(svc) }, func() {
			rejoin.Store(true)
			stop()
		})
		if err != nil {
			return err
		}
		defer closeControl()
	}
	logf("connecting to %s as %s", hub, o.ID)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = devs.Run(ctx) // after ctx: hands the machines over to the next manager, then lets them go
	}()
	extDone := make(chan struct{})
	go func() {
		defer close(extDone)
		_ = ext.Run(ctx) // after ctx: stops the extensions' programs (they are the manager's children)
	}()
	err = bh.Run(ctx, svc)
	stop() // a refused token ends Run before ctx: the computers and the extensions stop with it
	<-done
	<-extDone
	svc.DrainFleet()
	if rejoin.Load() && deploy == managerconf.DeployService {
		return errRejoin
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// lazyHost is the bus client, made after the devices that use it. Its apps' live updates (ws.broadcast) go through
// the outbox like the assistant's (outbox.go), when b gives one.
type lazyHost struct {
	c func() *bus.Client
	b func() *assistant.BusHub
}

func (l lazyHost) Call(ctx context.Context, method string, params, out any) error {
	return l.c().Call(ctx, method, params, out)
}

func (l lazyHost) Notify(event string, params any) error {
	if l.b != nil {
		return l.b().NotifyExtension(event, params)
	}
	return l.c().Notify(event, params)
}

// externalHub is the hub an assistant the hub didn't bind connects to, and its TLS pin. PERSONA_ASSISTANT_HUB is the
// hub (the one on this machine, from listen, without it). PERSONA_ASSISTANT_FINGERPRINT pins an https hub's public key,
// the fp `personad hub pair` prints: what an assistant elsewhere (assistant.external)
// needs to reach a hub with its own self-signed certificate, as a manager's manager.json has it (#1255). Without it
// the system's CAs are trusted. The hub's own child dials its local address and takes no pin.
func externalHub(deploy, listen string) (hub, fingerprint string, err error) {
	hub = strings.TrimSpace(identity.Getenv("PERSONA_ASSISTANT_HUB"))
	if hub == "" {
		hub = managerconf.LocalHubURL(listen)
	}
	if deploy == "child" {
		return hub, "", nil
	}
	fingerprint = strings.TrimSpace(identity.Getenv("PERSONA_ASSISTANT_FINGERPRINT"))
	if fingerprint == "" {
		return hub, "", nil
	}
	if sum, err := base64.RawURLEncoding.DecodeString(fingerprint); err != nil || len(sum) != sha256.Size {
		return "", "", errors.New("PERSONA_ASSISTANT_FINGERPRINT is not a hub fingerprint: 43 characters of base64url, " +
			"the fp personad hub pair prints")
	}
	if u, err := url.Parse(hub); err != nil || u.Scheme != "https" {
		return "", "", fmt.Errorf("PERSONA_ASSISTANT_FINGERPRINT pins an https hub, and PERSONA_ASSISTANT_HUB is %q", hub)
	}
	return hub, fingerprint, nil
}

// errorTee is the manager process's log writer: lines go to stderr, and its error lines become the manager's error
// reports while an extension takes them (ext is set once the manager exists).
type errorTee struct {
	*errreport.Tee
	ext *atomic.Pointer[extmgr.Manager]
}

func newErrorTee(build update.Build) *errorTee {
	ref := &atomic.Pointer[extmgr.Manager]{}
	return &errorTee{ext: ref, Tee: &errreport.Tee{W: os.Stderr, Build: managerErrorBuild(build),
		On:   func() bool { return ref.Load().ErrorReportsAsked() },
		Sink: func(r wire.ErrorReport) { ref.Load().ReportOwn(r) }}}
}

// managerErrorBuild is what the manager says of itself in its error reports.
func managerErrorBuild(b update.Build) errreport.Build {
	out := errreport.Build{Source: wire.ErrorSourceManager, Release: b.Version, Commit: b.Commit}
	if b.Number > 0 {
		out.Build = strconv.FormatInt(b.Number, 10)
	}
	return out
}

// runManagerProcess is `personad manager run`: the manager whose manager.json is in dir, until ctx ends. Its data
// directory is dir (PERSONA_HOME too, for what it starts). When the hub refuses its
// token (removed in the app, or installed again elsewhere) it says so once and returns bus.ErrRevoked, not trying
// again with it.
func runManagerProcess(ctx context.Context, build update.Build, dir string) error {
	logger := log.New(os.Stderr, "manager: ", log.LstdFlags)
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	c, err := managerconf.ReadManagerConfig(dir)
	if err != nil {
		return err
	}
	// Its sections of the configuration are in its manager.json, beside who it is; a hub.json of its directory (an
	// older build read the sections there) moves in once. One that does not read stops it before it opens its
	// database (its service starts it again, and it says why again).
	file := filepath.Join(dir, managerconf.ManagerFile)
	ext, err := moveConfig(dir, file, nil, logger.Printf)
	if err != nil {
		return err
	}
	path, err := c.LocalDatabasePath(dir)
	if err != nil {
		return err
	}
	// What it starts (extensions, tools) finds its data directory, not the hub's.
	_ = identity.Setenv("PERSONA_HOME", dir)
	deploy := identity.Getenv("PERSONA_ASSISTANT_DEPLOY")
	if deploy == "" {
		deploy = "external"
		if _, err := os.Stat("/.dockerenv"); err == nil {
			deploy = "docker"
		}
	}
	return run(ctx, build, runOptions{ID: c.ID, Hub: c.Hub, Token: c.Token, Fingerprint: c.Fingerprint, Deploy: deploy,
		Dir: dir, ConfigFile: file, ExtConfig: ext, DatabasePath: path, StopWhenRevoked: true, Logf: logger.Printf})
}

// pinnedHTTPClient dials the hub only when its TLS key is fp's.
func pinnedHTTPClient(fp string) *http.Client { return link.Pinned(fp) }
