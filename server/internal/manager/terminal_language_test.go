package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/update"
)

type managerTerminalCase struct {
	name     string
	setting  string
	language string
}

func managerTerminalCases() []managerTerminalCase {
	return []managerTerminalCase{
		{name: "en", setting: "en", language: "en"},
		{name: "zh-Hans", setting: "zh-Hans", language: "zh-Hans"},
		{name: "unknown falls back to en", setting: "ko", language: "en"},
	}
}

func setManagerTerminal(t *testing.T, setting string) {
	t.Helper()
	for _, name := range i18n.TerminalEnv {
		t.Setenv(name, "")
	}
	t.Setenv("PERSONA_LANG", setting)
}

func TestManagerJoinSpeaksTheTerminalLanguage(t *testing.T) {
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			setManagerTerminal(t, tc.setting)
			var acceptLanguage, requestBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != bus.JoinPath {
					http.NotFound(w, r)
					return
				}
				acceptLanguage = r.Header.Get("Accept-Language")
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				requestBody = string(body)
				_ = json.NewEncoder(w).Encode(map[string]string{"id": "m-0a1b2c", "name": "Work", "token": "jb_secret", "hub_id": "h1"})
			}))
			defer srv.Close()
			dir := filepath.Join(t.TempDir(), "manager")
			database := filepath.Join(dir, "manager.sqlite")
			var out bytes.Buffer
			err := Main(context.Background(), update.Build{}, []string{"join", srv.URL, "mi_good", "--dir", dir, "--database-path", database}, &out)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), managerJoinGolden(tc.language, dir, database); got != want {
				t.Fatalf("join output:\n%q\nwant:\n%q", got, want)
			}
			if acceptLanguage != tc.language {
				t.Fatalf("Accept-Language %q, want %q", acceptLanguage, tc.language)
			}
			if requestBody != `{"code":"mi_good"}` {
				t.Fatalf("request body %q", requestBody)
			}
			if strings.Contains(out.String(), "jb_secret") {
				t.Fatal("the joined token was printed")
			}
			c, err := assistant.ReadManagerConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if c.ID != "m-0a1b2c" || c.Name != "Work" || c.Token != "jb_secret" || c.Hub != srv.URL || c.HubID != "h1" || c.DatabasePath != database {
				t.Fatalf("manager.json changed: %+v", c)
			}
		})
	}
}

func TestManagerBuiltinJoinSendsTheTerminalLanguage(t *testing.T) {
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			setManagerTerminal(t, tc.setting)
			var acceptLanguage, requestBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				acceptLanguage = r.Header.Get("Accept-Language")
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				requestBody = string(body)
				_ = json.NewEncoder(w).Encode(map[string]string{"id": assistantwire.AssistantID, "name": "Assistant", "token": "jb_builtin", "hub_id": "h1"})
			}))
			defer srv.Close()
			home := t.TempDir()
			binding, err := JoinBuiltin(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good"}, home)
			if err != nil {
				t.Fatal(err)
			}
			if acceptLanguage != tc.language {
				t.Fatalf("Accept-Language %q, want %q", acceptLanguage, tc.language)
			}
			if requestBody != `{"builtin":true,"code":"mi_good"}` {
				t.Fatalf("request body %q", requestBody)
			}
			if binding.Hub != srv.URL || binding.HubID != "h1" || binding.Token != "jb_builtin" {
				t.Fatalf("binding changed: %+v", binding)
			}
			stored, err := managerconf.ReadBinding(home)
			if err != nil || stored != binding {
				t.Fatalf("stored binding %+v, %v; want %+v", stored, err, binding)
			}
		})
	}
}

func managerJoinGolden(language, dir, database string) string {
	switch language {
	case "zh-Hans":
		return fmt.Sprintf("加入了 hub：这台是管理者「Work」（m-0a1b2c）。\n  目录：%s\n  数据库：%s\n下一步：personad manager install --dir %s（装成常驻服务），或者在前台 personad manager run --dir %s\n", dir, database, dir, dir)
	default:
		return fmt.Sprintf("Joined the hub: this computer is manager \"Work\" (m-0a1b2c).\n  Directory: %s\n  Database: %s\nNext: personad manager install --dir %s (install the service), or run personad manager run --dir %s in the foreground\n", dir, database, dir, dir)
	}
}

func TestManagerJoinErrorsSpeakTheTerminalLanguage(t *testing.T) {
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []string{"refused", "tls_required", "conflict"} {
				t.Run(kind, func(t *testing.T) {
					isolate(t)
					setManagerTerminal(t, tc.setting)
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if kind == "refused" {
							w.WriteHeader(http.StatusUnauthorized)
							return
						}
						if kind == "conflict" {
							w.WriteHeader(http.StatusConflict)
							_, _ = w.Write([]byte(`{"error":"wrong code kind"}`))
							return
						}
						w.WriteHeader(http.StatusForbidden)
						_, _ = w.Write([]byte(`{"code":"tls_required","error":"TLS required"}`))
					}))
					defer srv.Close()
					var out bytes.Buffer
					err := Main(context.Background(), update.Build{}, []string{"join", srv.URL, "mi_good", "--database-path", filepath.Join(t.TempDir(), "manager.sqlite")}, &out)
					var ce ConfigError
					if !errors.As(err, &ce) {
						t.Fatalf("error %v (%T), want ConfigError", err, err)
					}
					if got, want := err.Error(), managerJoinErrorGolden(tc.language, kind); got != want {
						t.Fatalf("error %q, want %q", got, want)
					}
					if out.Len() != 0 {
						t.Fatalf("stdout %q, want nothing", out.String())
					}
				})
			}
		})
	}
}

func managerJoinErrorGolden(language, kind string) string {
	if kind == "conflict" {
		return "the hub did not trade the code, which is still good (HTTP 409): wrong code kind"
	}
	if kind == "tls_required" {
		switch language {
		case "zh-Hans":
			return "hub 不接受经公网明文换码，这个安装码也作废了：在 App 里重新拿一个，用 hub 的 https 地址（TLS 端口）"
		default:
			return "The hub does not allow plaintext code exchange over the public internet, and this install code is now void. Get a new code in the app and use the hub's https address (TLS port)"
		}
	}
	switch language {
	case "zh-Hans":
		return "hub 不认这个安装码：它不对、过期了（10 分钟）或者已经用过；在 App 里给这个助手重新拿一个"
	default:
		return "The hub rejected this install code: it is invalid, expired (10 minutes), or already used. Get a new code for this assistant in the app"
	}
}

func TestManagerServiceCommandsSpeakTheTerminalLanguage(t *testing.T) {
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			home := isolate(t)
			setManagerTerminal(t, tc.setting)
			const id = "m-0a1b2c"
			dir := filepath.Join(home, ".persona", "managers", id)
			if err := assistant.WriteManagerConfig(dir, assistant.ManagerConfig{ID: id, Name: "Work", Hub: "http://[fd00::20]:18660", Token: "t"}); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			e := newEnv(&out)
			e.goos, e.home, e.user = "linux", home, ""
			e.exe = func() (string, error) { return "/opt/personad", nil }
			e.look = func(name string) (string, error) { return "/usr/bin/" + name, nil }
			e.getenv = func(string) string { return "" }
			e.run = func(context.Context, string, ...string) (string, error) { return "active\n", nil }

			if err := cmdInstall(context.Background(), e, nil); err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), managerInstallGolden(tc.language, dir); got != want {
				t.Fatalf("install output %q, want %q", got, want)
			}
			unitPath := e.unitPath(id)
			unit, err := os.ReadFile(unitPath)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := string(unit), serviceUnit(id, "/opt/personad", dir); got != want {
				t.Fatalf("service file changed:\n%s\nwant:\n%s", got, want)
			}

			out.Reset()
			if err := cmdStatus(context.Background(), e, []string{"--dir", dir}); err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), managerStatusGolden(tc.language, dir); got != want {
				t.Fatalf("status output %q, want %q", got, want)
			}

			out.Reset()
			if err := cmdUninstall(context.Background(), e, []string{"--dir", dir}); err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), managerUninstallGolden(tc.language, dir); got != want {
				t.Fatalf("uninstall output %q, want %q", got, want)
			}
			if _, err := os.Stat(unitPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("service file remains: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "db", "manager.sqlite")); err != nil {
				t.Fatalf("uninstall removed the database: %v", err)
			}
		})
	}
}

func managerInstallGolden(language, dir string) string {
	switch language {
	case "zh-Hans":
		return fmt.Sprintf("数据库：%s\n装好了：管理者「Work」（m-0a1b2c）是 systemd 用户服务 persona-manager-m-0a1b2c.service，已经启动。\n  日志：journalctl --user -u persona-manager-m-0a1b2c.service -f\n", filepath.Join(dir, "db", "manager.sqlite"))
	default:
		return fmt.Sprintf("Database: %s\nInstalled: manager \"Work\" (m-0a1b2c) is running as systemd user service persona-manager-m-0a1b2c.service.\n  Log: journalctl --user -u persona-manager-m-0a1b2c.service -f\n", filepath.Join(dir, "db", "manager.sqlite"))
	}
}

func managerStatusGolden(language, dir string) string {
	switch language {
	case "zh-Hans":
		return fmt.Sprintf("管理者「Work」（m-0a1b2c）\n  目录：%s\n  hub：http://[fd00::20]:18660\n  数据库：%s\n  服务：persona-manager-m-0a1b2c.service active\n", dir, filepath.Join(dir, "db", "manager.sqlite"))
	default:
		return fmt.Sprintf("Manager \"Work\" (m-0a1b2c)\n  Directory: %s\n  Hub: http://[fd00::20]:18660\n  Database: %s\n  Service: persona-manager-m-0a1b2c.service active\n", dir, filepath.Join(dir, "db", "manager.sqlite"))
	}
}

func managerUninstallGolden(language, dir string) string {
	switch language {
	case "zh-Hans":
		return fmt.Sprintf("停掉并去掉了管理者 m-0a1b2c 的服务。\n目录 %s 留着；在 App 里删掉这个助手，hub 才不再认它的 token。\n", dir)
	default:
		return fmt.Sprintf("Stopped and removed manager m-0a1b2c's service.\nDirectory %s was kept. Delete this assistant in the app so the hub stops accepting its token.\n", dir)
	}
}

func TestManagerHelpersSpeakTheTerminalLanguage(t *testing.T) {
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			setManagerTerminal(t, tc.setting)
			if _, err := onlyManager(i18n.Terminal()); err == nil || err.Error() != managerOnlyNoneGolden(tc.language, managersRoot()) {
				t.Fatalf("no-manager error %v", err)
			}
			for _, id := range []string{"a", "b"} {
				if err := assistant.WriteManagerConfig(filepath.Join(managersRoot(), id), assistant.ManagerConfig{ID: id, Hub: "http://[fd00::20]:18660", Token: "t"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := onlyManager(i18n.Terminal()); err == nil || err.Error() != managerOnlyManyGolden(tc.language) {
				t.Fatalf("multiple-manager error %v", err)
			}

			e := newEnv(io.Discard)
			e.look = func(string) (string, error) { return "", os.ErrNotExist }
			if got, want := e.noSystemd(context.Background()), managerSystemdGolden(tc.language, "missing", ""); got != want {
				t.Fatalf("missing systemctl %q, want %q", got, want)
			}
			e.look = func(name string) (string, error) { return "/usr/bin/" + name, nil }
			e.run = func(context.Context, string, ...string) (string, error) { return "", errors.New("exit status 1") }
			if got, want := e.noSystemd(context.Background()), managerSystemdGolden(tc.language, "unreachable", ""); got != want {
				t.Fatalf("unreachable systemd %q, want %q", got, want)
			}
			e.run = func(context.Context, string, ...string) (string, error) {
				return "connection refused", errors.New("exit status 1")
			}
			if got, want := e.noSystemd(context.Background()), managerSystemdGolden(tc.language, "detail", "connection refused"); got != want {
				t.Fatalf("systemd detail %q, want %q", got, want)
			}
		})
	}
}

func managerOnlyNoneGolden(language, dir string) string {
	switch language {
	case "zh-Hans":
		return dir + " 下没有管理者：先 personad manager join，或者用 --dir 指定目录"
	default:
		return "No managers under " + dir + ": run personad manager join first, or specify a directory with --dir"
	}
}

func managerOnlyManyGolden(language string) string {
	a := filepath.Join(managersRoot(), "a")
	b := filepath.Join(managersRoot(), "b")
	switch language {
	case "zh-Hans":
		return fmt.Sprintf("这台有 2 个管理者（%s、%s）：用 --dir 指定是哪个", a, b)
	default:
		return fmt.Sprintf("This computer has 2 managers (%s, %s); specify one with --dir", a, b)
	}
}

func managerSystemdGolden(language, kind, detail string) string {
	switch language {
	case "zh-Hans":
		switch kind {
		case "missing":
			return "没有 systemctl"
		case "detail":
			return "连不上你的 systemd 用户实例：" + detail
		default:
			return "连不上你的 systemd 用户实例"
		}
	default:
		switch kind {
		case "missing":
			return "systemctl is not installed"
		case "detail":
			return "cannot reach your systemd user instance: " + detail
		default:
			return "cannot reach your systemd user instance"
		}
	}
}

type managerRoundTripFunc func(*http.Request) (*http.Response, error)

func (f managerRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestManagerJoinKeepsTheNetworkErrorCause(t *testing.T) {
	isolate(t)
	setManagerTerminal(t, "en")
	sentinel := errors.New("sentinel network failure")
	client := &http.Client{Transport: managerRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, sentinel
	})}
	_, _, err := Join(context.Background(), JoinOptions{Hub: "http://localhost:18660", Code: "mi_good",
		DatabasePath: filepath.Join(t.TempDir(), "manager.sqlite"), HTTPClient: client})
	if !errors.Is(err, sentinel) {
		t.Fatalf("network cause was lost: %v", err)
	}
	if got, want := err.Error(), "Cannot reach hub http://localhost:18660: Post \"http://localhost:18660/api/v1/bus/join\": sentinel network failure"; got != want {
		t.Fatalf("error %q, want %q", got, want)
	}
}

func TestManagerCapabilitiesJSONIsLanguageIndependent(t *testing.T) {
	const want = "{\"capabilities\":[\"config.own\",\"agent_session_archives\",\"machines.own\"]}\n"
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			setManagerTerminal(t, tc.setting)
			var out bytes.Buffer
			if err := Main(context.Background(), update.Build{}, []string{"capabilities", "--json"}, &out); err != nil {
				t.Fatal(err)
			}
			if out.String() != want {
				t.Fatalf("capabilities JSON %q, want exact bytes %q", out.String(), want)
			}
		})
	}
}

func TestManagerUsageSpeaksTheTerminalLanguage(t *testing.T) {
	for _, tc := range managerTerminalCases() {
		t.Run(tc.name, func(t *testing.T) {
			setManagerTerminal(t, tc.setting)
			var out bytes.Buffer
			if err := Main(context.Background(), update.Build{}, []string{"help"}, &out); err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), managerUsageGolden(tc.language); got != want {
				t.Fatalf("usage:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func managerUsageGolden(language string) string {
	switch language {
	case "zh-Hans":
		return `usage:
  personad manager join <hub 地址> <安装码> [--dir 目录] [--database-path PATH] [--fingerprint 指纹] [--install]
                       用 App 里「新建助手」给的安装码换这个助手的 token，写进目录里的 manager.json
                       （默认 ~/.persona/managers/<id>）；SQLite 数据库默认在该目录的 db/manager.sqlite
  personad manager join --builtin <hub address> [<code>] [--fingerprint <fingerprint>] [--install]
                       bind the built-in manager's own service to the hub with a code from persona-hub manager-code
                       (given, or in PERSONA_MANAGER_CODE, which other users of the machine cannot read; the binding
                       goes into ~/.persona/managers/assistant/manager.json); --install: then install its service
  personad manager run [--dir 目录] [--join <hub 地址> <安装码>]
                       运行这个管理者（--join：目录里还没有 manager.json 时先换码，容器用）
  personad manager install [--dir 目录]     初始化 SQLite 并装成常驻服务（Linux：systemd 用户服务；Mac：launchd）
  personad manager uninstall [--dir 目录]
                       停止并移除常驻服务，保留数据库和其他文件
  personad manager capabilities [--json]   只读列出这个程序支持的管理者能力
  personad manager status [--dir 目录]      这台电脑上的管理者和它们的服务
  personad manager install --builtin [--join <hub address>] | --check
                       install the built-in manager's own service (Linux: systemd user unit persona-manager-assistant;
                       Mac: launchd); --join: bind it first with the code in PERSONA_MANAGER_CODE, unless its binding
                       works (persona-hub setup does this); --check: only say whether it can be installed here
  personad manager uninstall --builtin    stop and remove that service; its binding and data stay
  personad manager status --builtin       the built-in manager's binding and service
`
	default:
		return `usage:
  personad manager join <hub address> <install code> [--dir directory] [--database-path PATH] [--fingerprint fingerprint] [--install]
                       trade the install code from New assistant in the app for this assistant's token and write manager.json
                       (default ~/.persona/managers/<id>); SQLite defaults to db/manager.sqlite in that directory
  personad manager join --builtin <hub address> [<code>] [--fingerprint <fingerprint>] [--install]
                       bind the built-in manager's own service to the hub with a code from persona-hub manager-code
                       (given, or in PERSONA_MANAGER_CODE, which other users of the machine cannot read; the binding
                       goes into ~/.persona/managers/assistant/manager.json); --install: then install its service
  personad manager run [--dir directory] [--join <hub address> <install code>]
                       run this manager (--join: trade the code first when manager.json is absent; for containers)
  personad manager install [--dir directory]     initialize SQLite and install a persistent service (Linux: systemd user service; Mac: launchd)
  personad manager uninstall [--dir directory]
                       stop and remove the service, preserving the database and other files
  personad manager capabilities [--json]   list this program's manager capabilities without changing anything
  personad manager status [--dir directory]      managers on this computer and their services
  personad manager install --builtin [--join <hub address>] | --check
                       install the built-in manager's own service (Linux: systemd user unit persona-manager-assistant;
                       Mac: launchd); --join: bind it first with the code in PERSONA_MANAGER_CODE, unless its binding
                       works (persona-hub setup does this); --check: only say whether it can be installed here
  personad manager uninstall --builtin    stop and remove that service; its binding and data stay
  personad manager status --builtin       the built-in manager's binding and service
`
	}
}
