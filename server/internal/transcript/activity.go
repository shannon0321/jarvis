package transcript

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// ToolCall is the latest tool call of a transcript that no assistant text or new prompt came after (Meta.LastTool):
// what an agent that only runs tools (reads code, runs tests, waits for CI) is doing, while its last text stays put.
type ToolCall struct {
	Name  string
	Input json.RawMessage
	At    time.Time
}

// trackActivity keeps Meta.LastTool for one parsed item: a tool call is the activity until the agent writes text
// (its words come first again) or a new turn starts.
func (m *Meta) trackActivity(it proto.Item) {
	switch {
	case it.Role == "assistant" && it.Kind == proto.KindToolUse:
		if it.ToolName == "" {
			return
		}
		at := it.TS
		if at.IsZero() && m.LastTool != nil {
			at = m.LastTool.At
		}
		m.LastTool = &ToolCall{Name: it.ToolName, Input: it.ToolInput, At: at}
	case it.Role == "assistant" && it.Kind == proto.KindText:
		m.LastTool = nil
	case it.Role == "user" && it.Kind == proto.KindText && !it.Queued:
		m.LastTool = nil
	}
}

// activityLen: an activity is one short line on a task card.
const activityLen = 40

// Activity says in a few words what a tool call is doing: "running tests", "reading tasks.go", "waiting for CI". Shown on the task cards
// and agent rows while an agent only runs tools.
func Activity(name string, input json.RawMessage) string {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	str := func(k string) string { v, _ := in[k].(string); return strings.TrimSpace(v) }
	base := func(k string) string {
		if p := str(k); p != "" {
			return path.Base(p)
		}
		return ""
	}
	var s string
	switch name {
	case "Bash", "shell", "exec_command":
		s = commandActivity(str("command"), str("description"))
	case "Read":
		s = join("在读", base("file_path"))
	case "Edit", "MultiEdit":
		s = join("在改", base("file_path"))
	case "Write":
		s = join("在写", base("file_path"))
	case "NotebookEdit":
		s = join("在改", base("notebook_path"))
	case "Grep":
		s = join("在搜", str("pattern"))
	case "Glob":
		s = join("在找文件", str("pattern"))
	case "LS":
		s = join("在看目录", base("path"))
	case "WebFetch":
		s = "在看网页"
		if u, err := url.Parse(str("url")); err == nil && u.Host != "" {
			s = join(s, u.Host)
		}
	case "WebSearch":
		s = join("在搜网页", str("query"))
	case "Task", "Agent":
		s = join("在派子任务", str("description"))
	case "subagent": // Codex's subagent activity (codex.go)
		switch str("event") {
		case "interacted":
			s = join("在联系子任务", str("name"))
		case "completed":
			s = join("子任务完成", str("name"))
		default:
			s = join("在派子任务", str("name"))
		}
	case "TodoWrite", "TaskCreate", "TaskUpdate", "TaskList", "TaskGet":
		s = "在更新计划"
	case "Skill":
		s = join("在用技能", str("skill"))
	case "AskUserQuestion":
		s = "在问你问题"
	case "ExitPlanMode":
		s = "在等你批准计划"
	case "ScheduleWakeup", "Monitor", "Sleep", "sleep", "wait_agent":
		s = "在等待"
	case "BashOutput", "TaskOutput":
		s = "在等后台任务"
	case "KillShell", "KillBash", "TaskStop":
		s = "在停后台任务"
	case "ToolSearch":
		s = "在找工具"
	case "LSP":
		s = "在查代码"
	default:
		tool := name
		if strings.HasPrefix(tool, "mcp__") {
			if i := strings.LastIndex(tool, "__"); i > 4 {
				tool = tool[i+2:]
			}
		}
		s = join("在调用", tool)
	}
	return clipActivity(s)
}

// commandWork is what Activity says of a shell command by the kind of work it does (turnmodel.CommandKind): the wire's
// words, which the manager words in the user's language (ActivityKey).
var commandWork = map[string]string{
	"ci": "在等 CI", "pr_create": "在提 PR", "pr_merge": "在合并 PR", "release": "在发版", "deploy": "在部署", "test": "在跑测试",
	"lint": "在检查代码", "build": "在编译", "install": "在装依赖", "push": "在推送代码", "commit": "在提交代码", "sync": "在同步代码",
	"diff": "在看改动", "waiting": "在等待", "simulator": "在用模拟器", "search_code": "在搜代码", "read_files": "在读文件",
}

// commandActivity is what a shell command is doing: a kind of work when it is a known one (turnmodel.CommandKind), else
// the description the agent gave it, or the command itself.
func commandActivity(cmd, desc string) string {
	if says := commandWork[turnmodel.CommandKind(cmd)]; says != "" {
		return says
	}
	if desc != "" {
		return join("在跑", actLine(desc))
	}
	if c := actLine(cmd); c != "" {
		return join("在跑", c)
	}
	return "在跑命令"
}

// CommandClass names the kind of work a shell command is doing ("test", "build", "lint", "sync", ...,
// proto.LifecycleActivityClasses), or "" when it runs nothing of a known kind. It returns no part of cmd: callers that
// must not keep a command line store only this name.
func CommandClass(cmd string) string {
	return turnmodel.CommandKind(cmd)
}

func join(verb, what string) string {
	if what = actLine(what); what == "" {
		return verb
	}
	return verb + " " + what
}

// actLine is the first non-blank line of s, its spaces collapsed.
func actLine(s string) string {
	return strings.Join(strings.Fields(oneLine(s, 200)), " ")
}

func clipActivity(s string) string {
	r := []rune(s)
	if len(r) > activityLen {
		return string(r[:activityLen-1]) + "…"
	}
	return s
}

// activityPhrases are Activity's fixed lines besides the kinds of command work (commandWork), activityVerbs its verbs
// ("reading tasks.go", or alone), by the key of their words in the hub's transcript texts (i18n
// hub-transcript_text.<key>; a verb with what it acts on: <key>_what).
var (
	activityPhrases = map[string]string{
		"在更新计划": "act_plan", "在问你问题": "act_asking", "在等你批准计划": "act_plan_approval",
		"在等后台任务": "act_waiting_task", "在停后台任务": "act_stopping_task", "在找工具": "act_finding_tools", "在查代码": "act_lsp",
		"在跑命令": "act_command",
	}
	activityVerbs = map[string]string{
		"在读": "act_read", "在改": "act_edit", "在写": "act_write", "在搜": "act_grep", "在找文件": "act_glob", "在看目录": "act_ls",
		"在看网页": "act_fetch", "在搜网页": "act_web_search", "在派子任务": "act_subtask", "在联系子任务": "act_subtask_message",
		"子任务完成": "act_subtask_done", "在用技能": "act_skill", "在调用": "act_tool",
		"在跑": "act_run",
	}
)

// ActivityKey is the key of an activity line's words in the hub's transcript texts (i18n hub-transcript_text.<key>):
// one of its fixed lines, or a verb alone (verb: with what it acts on, <key>_what). "" for one it does not know (an
// older or newer node's wording).
func ActivityKey(s string) (key string, verb bool) {
	if key, ok := activityPhrases[s]; ok {
		return key, false
	}
	for kind, says := range commandWork {
		if says == s {
			return "act_" + kind, false
		}
	}
	key, ok := activityVerbs[s]
	return key, ok
}
