package gates

import (
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// lark-cli (Feishu's official open-platform CLI) in the assistant's Bash passes the same gate as the command gates
// (lark_approval.go). lark-cli tells which commands write: every command's --help prints "Risk: read", "Risk: write"
// or "Risk: high-risk-write", the only source of a command's risk the gate has. Reads run at once; writes, and commands
// whose risk cannot be read, are confirmed on the phone with the whole command on the card. A command lark-cli does not
// have runs too: it changes nothing, and lark-cli itself tells the assistant so. Logging in and out, switching apps or
// profiles, and updating lark-cli are the user's to do: refused.

// Risk asks lark-cli for a command's risk level ("" when it cannot say, CLIMissing when lark-cli has no such
// command).
type Risk func(words []string) string

// CLIMissing is the risk of a command lark-cli says it does not have (LarkRiskOf): run, it only fails with
// "unknown subcommand", so the gate treats it as a read.
const CLIMissing = "missing"

// larkCLIReads says a lark-cli risk level changes nothing on Feishu: a read, or a command lark-cli does not have.
func larkCLIReads(risk string) bool { return risk == "read" || risk == CLIMissing }

var (
	// larkCLILocalDownloads save what a message carries (an image, a file) under the current directory and change
	// nothing on Lark, though lark-cli rates them "Risk: write" (lark-cli 1.0.91): /read downloads a group's images
	// and files with them (#11803). lark-cli overwrites an existing file and takes a dotfile name, and without --output
	// the name is the sender's (Content-Disposition), so one is a read only when --output names a plain file in
	// lark-im-resources/ (larkCLIDownloadOutput, the directory --download-resources uses), and only for an ordinary
	// write rating: a high-risk one is not.
	larkCLILocalDownloads = map[string]bool{"im/+messages-resources-download": true}
	larkCLIDownloadOutput = lazyre.New(`^lark-im-resources/[A-Za-z0-9_][A-Za-z0-9._-]{0,199}$`)
	// lark-cli's own commands that only print: help, method schemas, the skills it carries, who is logged in.
	larkCLIRead      = map[string]bool{"schema": true, "skills": true, "whoami": true, "doctor": true, "help": true, "completion": true}
	larkCLIAuthRead  = map[string]bool{"status": true, "check": true, "scopes": true, "list": true}
	larkCLIEventRead = map[string]bool{"list": true, "schema": true, "status": true}
	larkRiskRe       = lazyre.New(`(?m)^\s*Risk:\s*([a-z-]+)`)
	// LarkCLIRe: lark-cli as a command in a command's text.
	LarkCLIRe = lazyre.New("(^|[\\s;&|(\"'`])(\\S*/)?lark-cli(\\s|[\"']|$)")
	// LarkCLINamed: lark-cli as a word of its own anywhere in a command, a variable's value (`L=lark-cli; $L …`)
	// included: a command whose calls were not read is asked about whole (ClassifyLark), on a card that says it acts
	// on Lark (wholeCommandTitle).
	LarkCLINamed = lazyre.New(`(^|[^A-Za-z0-9_.-])lark-cli([^A-Za-z0-9_.-]|$)`)
)

func isLarkCLI(name string) bool { return name == "lark-cli" || filepath.Base(name) == "lark-cli" }

// ProfileEnvName is the variable lark-cli takes its profile from when no --profile is given (lark-cli 1.0.98): the
// node sets it to lark.cli.profile in the assistant's environment (assistantLarkEnvNamed, #9123).
const ProfileEnvName = "LARKSUITE_CLI_PROFILE"

// larkProfileEnv: a command names lark-cli's profile variable (to set it, unset it or pass it on), which like
// --profile is the manager's to choose.
var larkProfileEnv = lazyre.New(`(^|[^A-Za-z0-9_])LARKSUITE_CLI_PROFILE([^A-Za-z0-9_]|$)`)

// larkProfileRead: reading the variable, which cannot change it, so a diagnostic passes: `$LARKSUITE_CLI_PROFILE`,
// `${LARKSUITE_CLI_PROFILE}` and `printenv LARKSUITE_CLI_PROFILE`. An expansion with an operator
// (`${LARKSUITE_CLI_PROFILE:=x}`) or any other mention still counts as naming it.
var larkProfileRead = lazyre.New(`\$LARKSUITE_CLI_PROFILE|\$\{LARKSUITE_CLI_PROFILE\}|(^|[\s;&|(])printenv\s+LARKSUITE_CLI_PROFILE`)

// parseLarkCLI reads `lark-cli <words…> [flags]`: the words name the command (`im +messages-send`, `api POST
// /open-apis/…`), the flags are its input. ok is false when the gate cannot tell what the command is.
func parseLarkCLI(args []string, risk Risk) (c Call, deny string, ok bool) {
	c = Call{Gate: -1, CLI: true, Method: "CLI", Args: args}
	var words, flags []string
	for _, f := range args {
		if f == "--profile" || strings.HasPrefix(f, "--profile=") {
			return c, "The lark-cli profile is set by the manager (lark.cli.profile in manager.json); do not pass --profile yourself.", false
		}
	}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		name, _, inline := strings.Cut(args[i], "=")
		if !strings.Contains(" --as --format -q --jq -o --output ", " "+name+" ") {
			break
		}
		flags = append(flags, args[i])
		i++
		if !inline {
			if i == len(args) {
				return c, "", false
			}
			flags = append(flags, args[i])
			i++
		}
	}
	for ; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, args[i:]...)
			break
		}
		words = append(words, a)
	}
	if strings.Contains(strings.Join(words, " "), "$") {
		return c, "", false // a variable names the command: its risk is unknown
	}
	c.Path = "/" + strings.Join(words, "/")
	switch {
	case len(words) == 0:
		if flagOn(flags, "-h", "--help", "-v", "--version") {
			c.Risk = "read"
			return c, "", true
		}
		return c, "", false
	case flagOn(flags, "-h", "--help"):
		c.Risk = "read"
	case words[0] == "auth":
		if len(words) > 1 && larkCLIAuthRead[words[1]] {
			c.Risk = "read"
			return c, "", true
		}
		return c, "The user does lark-cli login, logout and authorization themselves on the machine the hub runs on (lark-cli auth login); do not run them for them.", false
	case words[0] == "config" || words[0] == "profile" || words[0] == "update":
		return c, "Do not change lark-cli's config, profile or version: the user does that themselves.", false
	case flagOn(flags, "--dry-run"):
		c.Risk = "read" // prints the request, runs nothing
	case larkCLIRead[words[0]]:
		c.Risk = "read"
	case words[0] == "event" && len(words) > 1 && larkCLIEventRead[words[1]]:
		c.Risk = "read"
	case words[0] == "api":
		if len(words) < 3 {
			return c, "", false
		}
		c.Method = strings.ToUpper(words[1])
		endpoint, err := url.ParseRequestURI(words[2])
		if err != nil || !httpMethod.MatchString(c.Method) || !strings.HasPrefix(words[2], "/") || endpoint.Host != "" {
			return c, "", false
		}
		c.Path = path.Clean(endpoint.Path)
		c.Query, c.Body = endpoint.RawQuery, FlagValue(flags, "--data")
		if params := FlagValue(flags, "--params"); params != "" {
			c.Query = params
		}
	default:
		if risk != nil {
			c.Risk = risk(words)
		}
		if (c.Risk == "" || c.Risk == "write") && larkCLILocalDownloads[strings.Join(words, "/")] && LarkCLISafeDownload(flags) {
			c.Risk = "read"
		}
	}
	return c, "", true
}

// larkCLIDownloadFlags are the flags of `im +messages-resources-download` (lark-cli 1.0.91 --help), true for those
// that take a value. The command has no -o: lark-cli rejects it today, but a later version may add one, so a word the
// list does not name keeps the download a write.
var larkCLIDownloadFlags = map[string]bool{
	"--as": true, "--file-key": true, "--format": true, "-q": true, "--jq": true, "--message-id": true, "--output": true,
	"--type": true, "--dry-run": false, "--json": false,
}

// LarkCLISafeDownload: the download can only write a plain file in lark-im-resources/, nowhere else and no dotfile.
// It has to be proved from the words alone, read in order: every one is a flag the command is known to have (no -o in
// any spelling, no shorthand cluster, no "--", no stray argument), there is an --output, and every --output (not
// only the last, which pflag keeps) names such a file.
func LarkCLISafeDownload(flags []string) bool {
	outputs := 0
	for i := 0; i < len(flags); i++ {
		key, val, inline := strings.Cut(flags[i], "=")
		takesValue, known := larkCLIDownloadFlags[key]
		if !known {
			return false
		}
		if !takesValue {
			continue
		}
		if !inline {
			if i+1 == len(flags) {
				return false
			}
			i++
			val = flags[i]
		}
		if key == "--output" {
			if val == "" || strings.Contains(val, "..") || !larkCLIDownloadOutput.MatchString(val) {
				return false
			}
			outputs++
		}
	}
	return outputs > 0
}

// cliRead: a lark-cli call that only reads (its own risk level, or a GET through `lark-cli api`).
func (c Call) cliRead() bool {
	if c.Method == "CLI" {
		return larkCLIReads(c.Risk)
	}
	return c.Method == "GET" || c.Method == "HEAD"
}

// LarkRiskNote marks the card when lark-cli calls a command high-risk, or could not say how risky it is.
func LarkRiskNote(c Call) string {
	switch {
	case c.Method != "CLI":
		return ""
	case c.Risk == "high-risk-write":
		return "（lark-cli 标为高风险）"
	case c.Risk == "":
		return "（lark-cli 没给出风险等级）"
	}
	return ""
}

// LarkCLIActor is who a lark-cli write acts as, for the card: the app's bot with --as bot, the user otherwise (the
// app usually has no send_as_user scope, so the assistant sends messages as the bot).
func LarkCLIActor(args []string) string {
	if FlagValue(args, "--as") == "bot" {
		return "以机器人身份"
	}
	return "以你的身份"
}

// ShellJoin is the arguments as the user would type them, for the card: quoted only where a shell needs it.
func ShellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`|&;<>()*?[]{}#~!") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// flagOn says a switch (--help, --dry-run…) is on. lark-cli's flags are pflag's: "--dry-run=false" turns it off,
// and a flag written without "=" may take the next word as its value ("--text --dry-run" sends the text
// "--dry-run"), so a bare switch counts only when the word before it is not a flag that may be waiting for one.
func flagOn(flags []string, names ...string) bool {
	on := false
	for i := 0; i < len(flags); i++ {
		f := flags[i]
		if f == "--" {
			break
		}
		if !strings.HasPrefix(f, "-") {
			continue
		}
		key, val, inline := strings.Cut(f, "=")
		matched := false
		for _, name := range names {
			if key == name {
				matched = true
				break
			}
		}
		if matched {
			on = true
			if inline {
				value, err := strconv.ParseBool(val)
				on = err == nil && value
			}
			continue
		}
		if !inline && !larkCLIBoolFlags[key] {
			if i+1 < len(flags) && strings.HasPrefix(flags[i+1], "-") {
				return false
			}
			i++ // a value flag consumes even a dash-prefixed argument
		}
	}
	return on
}

var larkCLIBoolFlags = map[string]bool{
	"--help": true, "-h": true, "--version": true, "-v": true, "--dry-run": true,
	"--reply-in-thread": true,
}

// FlagValue follows pflag's last-value semantics, including --name=value. A value flag consumes
// its next argument even when that argument starts with a dash; -- ends flag parsing.
func FlagValue(flags []string, name string) string {
	value := ""
	for i := 0; i < len(flags); i++ {
		f := flags[i]
		if f == "--" {
			break
		}
		if !strings.HasPrefix(f, "-") {
			continue
		}
		key, val, inline := strings.Cut(f, "=")
		if !inline {
			if larkCLIBoolFlags[key] {
				continue
			}
			// An unknown flag may be boolean or consume the next flag as text. Neither
			// interpretation may retain an earlier bot identity as a bypass exemption.
			if key != name && (i+1 >= len(flags) || strings.HasPrefix(flags[i+1], "-")) {
				return ""
			}
			if i+1 >= len(flags) {
				if key == name {
					value = ""
				}
				break
			}
			i++
			val = flags[i]
		}
		if key == name {
			value = val
		}
	}
	return value
}

// LarkRiskOf reads lark-cli's `<words…> --help`: the level its Risk: line gives; CLIMissing when the help is the
// group's above the command instead, which is what lark-cli prints for a command it does not have (lark-cli 1.0.98:
// `lark-cli im messages get --help` prints `im messages`, whose methods do not include get); "" otherwise. It is the
// group's when every Usage line names exactly lark-cli and the words without the last, the help lists the group's
// Available Commands, and the last word is not one of them. A command that exists but has no Risk: line stays "".
func LarkRiskOf(out []byte, words []string) string {
	if m := larkRiskRe.FindSubmatch(out); m != nil {
		return string(m[1])
	}
	if len(words) == 0 {
		return ""
	}
	parent := strings.Join(append([]string{"lark-cli"}, words[:len(words)-1]...), " ")
	usage := larkHelpSection(out, "Usage:")
	if len(usage) == 0 {
		return ""
	}
	for _, line := range usage {
		// cobra's two forms: the group's own use line and its `<path> [command]` line.
		if strings.TrimSuffix(strings.TrimSuffix(strings.Join(strings.Fields(line), " "), " [command]"), " [flags]") != parent {
			return ""
		}
	}
	commands := larkHelpSection(out, "Available Commands:")
	if len(commands) == 0 {
		return ""
	}
	for _, line := range commands {
		if strings.Fields(line)[0] == words[len(words)-1] {
			return ""
		}
	}
	return CLIMissing
}

// larkHelpSection is the indented lines under a heading of cobra's help (`Usage:`, `Available Commands:`), up to the
// first blank or unindented line; nil without the heading.
func larkHelpSection(out []byte, heading string) []string {
	var lines []string
	in := false
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, " \r")
		switch {
		case !in:
			in = line == heading
		case line == "" || !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t"):
			return lines
		default:
			lines = append(lines, line)
		}
	}
	return lines
}

// larkCLIBin is lark-cli's absolute path: lark.cli.bin as given, else looked up in a login shell (an npm install
// usually lives in a version manager's directory that only the user's shell puts on PATH); "" when it is not there.
