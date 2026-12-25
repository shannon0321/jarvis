package turnmodel

import (
	"encoding/json"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// IsObservationTool recognizes polling commands and simple read-only shell actions.
func IsObservationTool(name string, input json.RawMessage) bool {
	if IsPollingTool(name, input) {
		return true
	}
	switch name {
	case "bash", "functions.bash", "shell", "exec_command", "functions.exec_command":
		var args struct{ Command, Cmd string }
		if json.Unmarshal(input, &args) != nil {
			return false
		}
		command := args.Command
		if command == "" {
			command = args.Cmd
		}
		calls, ok := shellCalls(command)
		return ok && len(calls) == 1 && !calls[0].looped && readOnlyCommand(calls[0].words)
	default:
		return false
	}
}

func readOnlyCommand(words []string) bool {
	switch words[0] {
	case "ls", "stat", "ps", "head", "tail", "wc", "sha256sum":
		return true
	case "git":
		if len(words) > 1 {
			switch words[1] {
			case "status", "rev-parse", "log", "show":
				return true
			}
		}
	}
	return false
}

// IsPollingTool recognizes native tools whose action waits for an observation.
func IsPollingTool(name string, input json.RawMessage) bool {
	n := strings.ToLower(name)
	if i := strings.LastIndex(n, "__"); i >= 0 {
		n = n[i+2:]
	}
	switch n {
	case "sleep", "wait", "monitor", "schedulewakeup", "bashoutput", "taskoutput", "get_ci_status", "get_check_runs", "get_check_suites", "get_pipeline_status":
		return true
	case "write_stdin", "functions.write_stdin":
		var in struct {
			SessionID json.RawMessage `json:"session_id"`
			Chars     string          `json:"chars"`
		}
		return json.Unmarshal(input, &in) == nil && len(in.SessionID) > 0 && string(in.SessionID) != "null" && in.Chars == ""
	case "read":
		var in struct {
			FilePath string `json:"file_path"`
			Offset   int    `json:"offset"`
			Limit    int    `json:"limit"`
		}
		if json.Unmarshal(input, &in) != nil || in.Offset <= 0 || in.Limit <= 0 {
			return false
		}
		path := strings.ToLower(in.FilePath)
		return strings.HasSuffix(path, ".log") || strings.Contains(path, ".log.") || strings.HasSuffix(path, "/syslog")
	case "bash", "functions.bash", "shell", "exec_command":
	default:
		return false
	}
	var in struct{ Command, Cmd string }
	var command string
	if json.Unmarshal(input, &in) == nil {
		command = in.Command
		if command == "" {
			command = in.Cmd
		}
	} else {
		_ = json.Unmarshal(input, &command)
	}
	return pollingCommand(strings.ToLower(command))
}

// pollingPrograms holds the programs a polling command runs; a command naming none of them is not parsed.
var pollingPrograms = []string{"sleep", "wait", "tail", "journalctl", "docker", "kubectl", "gh"}

// Only exempt a compound command when every command it runs is recognizably observation or waiting. Shell expansion
// and redirection make that impossible to tell without evaluating the command, so shellCalls refuses those and the
// call stays eligible for triage.
func pollingCommand(command string) bool {
	if !slices.ContainsFunc(pollingPrograms, func(p string) bool { return strings.Contains(command, p) }) {
		return false
	}
	calls, ok := shellCalls(command)
	if !ok || len(calls) == 0 {
		return false
	}
	for _, c := range calls {
		if !observes(c.words) {
			return false
		}
	}
	return true
}

// observes: the simple command words (lower-cased) waits, follows a log, or reads CI state without changing it.
func observes(words []string) bool {
	args := strings.Join(words[1:], " ")
	switch program := words[0]; program {
	case "sleep", "wait", "journalctl":
		return true
	case "sudo":
		return len(words) > 1 && words[1] == "tail" && followsLog(args)
	case "tail":
		return followsLog(args)
	case "docker", "kubectl":
		return len(words) > 1 && words[1] == "logs"
	case "gh":
		if len(words) < 2 {
			return false
		}
		switch sub := words[1:]; {
		case len(sub) > 1 && sub[0] == "pr" && sub[1] == "checks":
			return true
		case len(sub) > 1 && sub[0] == "run" && (sub[1] == "watch" || sub[1] == "view" || sub[1] == "list"):
			return true
		case len(sub) > 1 && sub[0] == "pr" && sub[1] == "view":
			return strings.Contains(args, "statuscheckrollup")
		case sub[0] == "api":
			return !apiWrites(sub[1:]) &&
				(strings.Contains(args, "check-runs") || strings.Contains(args, "check-suites") || strings.Contains(args, "/actions/runs"))
		}
	}
	return false
}

// followsLog: a tail's arguments name a log file.
func followsLog(args string) bool {
	return strings.Contains(args, ".log") || strings.Contains(args, "/log/") || strings.Contains(args, "/logs/") || strings.Contains(args, "syslog")
}

// apiWrites: gh api's (lower-cased) arguments make it a write: a method other than GET, or a field or an input body,
// which turns the request into a POST.
func apiWrites(args []string) bool {
	writeMethod := func(m string) bool { return m == "post" || m == "put" || m == "patch" || m == "delete" }
	for i, a := range args {
		next := ""
		if i+1 < len(args) {
			next = args[i+1]
		}
		switch {
		case a == "-x" || a == "--method":
			if writeMethod(next) {
				return true
			}
		case strings.HasPrefix(a, "-x"):
			if writeMethod(a[2:]) {
				return true
			}
		case strings.HasPrefix(a, "--method="):
			if writeMethod(strings.TrimPrefix(a, "--method=")) {
				return true
			}
		case strings.HasPrefix(a, "-f"), a == "--field", a == "--raw-field", a == "--input",
			strings.HasPrefix(a, "--field="), strings.HasPrefix(a, "--raw-field="), strings.HasPrefix(a, "--input="):
			return true
		}
	}
	return false
}

// shellCall is a simple command a shell line runs: its literal words, and whether a `while true` loop runs it.
type shellCall struct {
	words  []string
	looped bool
}

// shellCalls are the simple commands command runs, in order, when it is only a list of them (joined by ;, &, &&, ||, |
// or new lines, or run by a `while true; do …; done` loop) and every word is literal. ok is false for anything else:
// an expansion, a substitution, a redirection, an assignment, a negation, a subshell, a group or another compound
// command, whose effect cannot be told without running it.
func shellCalls(command string) ([]shellCall, bool) {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return nil, false
	}
	var calls []shellCall
	var stmts func(list []*syntax.Stmt, looped bool) bool
	stmts = func(list []*syntax.Stmt, looped bool) bool {
		for _, st := range list {
			if st.Negated || st.Coprocess || len(st.Redirs) > 0 {
				return false
			}
			switch cmd := st.Cmd.(type) {
			case *syntax.CallExpr:
				words, ok := literalWords(cmd)
				if !ok {
					return false
				}
				calls = append(calls, shellCall{words: words, looped: looped})
			case *syntax.BinaryCmd:
				if !stmts([]*syntax.Stmt{cmd.X, cmd.Y}, looped) {
					return false
				}
			case *syntax.WhileClause:
				if cmd.Until || len(cmd.Cond) != 1 || !trueCommand(cmd.Cond[0]) || !stmts(cmd.Do, true) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	if !stmts(file.Stmts, false) {
		return nil, false
	}
	return calls, true
}

// trueCommand: st is the plain command `true`, a `while` loop's endless condition.
func trueCommand(st *syntax.Stmt) bool {
	call, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || st.Negated || len(st.Redirs) > 0 {
		return false
	}
	words, ok := literalWords(call)
	return ok && len(words) == 1 && words[0] == "true"
}

// literalWords are a simple command's words as the shell passes them, when each is literal: plain text and quoted text
// without an expansion, an escape or a line break. false for an assignment or any other word.
func literalWords(call *syntax.CallExpr) ([]string, bool) {
	if len(call.Assigns) > 0 || len(call.Args) == 0 {
		return nil, false
	}
	words := make([]string, 0, len(call.Args))
	for _, w := range call.Args {
		var b strings.Builder
		for _, part := range w.Parts {
			switch p := part.(type) {
			case *syntax.Lit:
				b.WriteString(p.Value)
			case *syntax.SglQuoted:
				if p.Dollar {
					return nil, false
				}
				b.WriteString(p.Value)
			case *syntax.DblQuoted:
				for _, inner := range p.Parts {
					lit, ok := inner.(*syntax.Lit)
					if p.Dollar || !ok {
						return nil, false
					}
					b.WriteString(lit.Value)
				}
			default:
				return nil, false
			}
		}
		word := b.String()
		if strings.ContainsAny(word, "\\\n") {
			return nil, false
		}
		words = append(words, word)
	}
	return words, true
}
