package gates

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"mvdan.cc/sh/v3/syntax"
)

// larkFilters only print or format what they are given, or (cd) change nothing the gate reads.
var larkFilters = map[string]bool{"jq": true, "head": true, "tail": true, "grep": true, "egrep": true, "wc": true, "sort": true, "uniq": true, "cut": true, "tr": true, "column": true,
	// and commands that only print
	"echo": true, "printf": true, "true": true, "date": true, "seq": true, "which": true, "type": true, "cd": true}

// larkUnquoted takes out the quotes and backslashes a shell removes from a name (l”ark-cli, l\ark-cli, "lark"-cli).
var larkUnquoted = strings.NewReplacer("'", "", `"`, "", `\`, "")

// larkScanDepth bounds how far ClassifyLark follows the scripts a command hands to a shell (-c) or to eval.
const larkScanDepth = 8

// ClassifyLark reads a Bash command for CheckLark. It reads calls off a plain command only: a flat list (`;`, `&&`,
// `||`, newlines) of pipelines, or one handed whole to `sh|bash|zsh [-l] -c` (as Codex sends every command), whose every
// word is literal after quote removal (no expansion, substitution, glob, brace or tilde, no heredoc), with no background
// job and no redirect but to /dev/null, /tmp or another descriptor (SafeRedirect). Each pipeline starts with a gated
// call (`[timeout N] <gate> METHOD PATH [BODY] [curl flags]`, only the gate's AllowedEnv set before it), a lark-cli call
// (`[timeout N] lark-cli …`) or an output-only command (larkFilters), and pipes only into output filters.
//
// No call is read off any other command. It is Unknown, and CheckLark asks about it whole, when it names lark-cli or a
// gate anywhere (in any word after quote removal, in the scripts it hands to a shell or eval, or in its text), or an
// expansion supplies a command name; otherwise the usual permission flow decides. A script file that runs lark-cli
// without the command naming it is outside this gate: we do not read scripts. cwd resolves @file bodies and query
// inputs; risk is lark-cli's own risk level for a command (nil: unknown).
func ClassifyLark(cmd string, gates []proto.CommandGate, cwd string, risk Risk) Verdict {
	if deny := larkTextDeny(cmd, gates); deny != "" {
		return Verdict{Deny: deny}
	}
	tree, err := syntax.NewParser().Parse(strings.NewReader(cmd), "")
	s := larkScan{cwd: cwd}
	s.file(tree, gates, 0)
	if s.deny != "" {
		return Verdict{Deny: s.deny}
	}
	if err == nil {
		if v, ok := larkPlain(tree.Stmts, gates, cwd, risk); ok {
			return v
		}
	}
	// Text the parser reads as data (a heredoc's body, a quoted script piped to a shell or handed to an interpreter)
	// still runs wherever a program executes it: a gate or lark-cli it names counts, as written and with the quotes and
	// backslashes a shell removes taken out.
	unquoted := larkUnquoted.Replace(cmd)
	s.named(larkGatesInText(gates, cmd))
	s.named(larkGatesInText(gates, unquoted))
	cli := s.cli || LarkCLINamed.MatchString(cmd) || LarkCLINamed.MatchString(unquoted)
	return Verdict{Other: true, Unknown: cli || len(s.gates) > 0 || s.dynamic || s.deep, CliWrite: cli, Unread: s.gates, Seen: s.seen}
}

// larkTextDeny refuses a command whose text reaches credentials, however it is written.
func larkTextDeny(cmd string, gates []proto.CommandGate) string {
	for _, g := range gates {
		for _, name := range g.Secret {
			if name != "" && strings.Contains(cmd, name) {
				return "Do not read, print or use " + name + " directly: always use " + g.Command + " for " + g.Title + ", it carries its own credentials."
			}
		}
	}
	if strings.Contains(cmd, "/proc/") && strings.Contains(cmd, "environ") {
		return "Do not read the process environment (/proc/*/environ): it holds credentials."
	}
	if larkProfileEnv.MatchString(larkProfileRead.ReplaceAllString(cmd, "")) && LarkCLIRe.MatchString(cmd) {
		return "The lark-cli profile is set by the manager (lark.cli.profile in manager.json); do not set or clear LARKSUITE_CLI_PROFILE yourself."
	}
	if strings.Contains(cmd, ".lark-cli/") || strings.HasSuffix(cmd, ".lark-cli") {
		return "Do not read or change lark-cli's config and credentials (~/.lark-cli): use the lark-cli command for Feishu, it carries its own login."
	}
	return ""
}

// larkScan is what a command shows wherever it may run something, followed into the literal scripts it hands to a
// shell (-c) or to eval: lark-cli or a gate named by any word, an expansion supplying a command name, the calls
// refused however they are written (curl at a gate's API, lark-cli's own refusals, a gated call's leaking flags), and
// the calls written out in full, for the configured rules that deny them.
type larkScan struct {
	cwd     string
	deny    string
	cli     bool   // a word is lark-cli, by name or path
	gates   []int  // gates a word names
	dynamic bool   // an expansion supplies a command name, or the code eval, source or a shell runs
	deep    bool   // scripts nested deeper than larkScanDepth
	seen    []Call // gated and lark-cli calls with literal words
}

func (s *larkScan) file(f *syntax.File, gates []proto.CommandGate, depth int) {
	if depth > larkScanDepth {
		s.deep = true
		return
	}
	syntax.Walk(f, func(node syntax.Node) bool {
		if s.deny != "" {
			return false // Walk goes on to siblings: a refusal stands
		}
		switch n := node.(type) {
		case *syntax.Word:
			value, _, _ := larkWord(n)
			s.cli = s.cli || isLarkCLI(value)
			if i := gateOf(gates, value); i >= 0 {
				s.named([]int{i})
			}
		case *syntax.CallExpr:
			s.call(n, gates, depth)
		}
		return true
	})
}

func (s *larkScan) call(call *syntax.CallExpr, gates []proto.CommandGate, depth int) {
	values, expands := make([]string, len(call.Args)), make([]bool, len(call.Args))
	for i, w := range call.Args {
		values[i], _, expands[i] = larkWord(w)
	}
	words, parsed := UnwrapCommand(values)
	at := len(values) - len(words)
	if !parsed {
		// A wrapper option the gate does not know (env -S) may pack a command into one word.
		s.dynamic = s.dynamic || slices.Contains(expands[at:], true)
		s.named(larkGatesInText(gates, strings.Join(words, " ")))
		return
	}
	if len(words) == 0 {
		return
	}
	argsExpand := slices.Contains(expands[at+1:], true)
	s.dynamic = s.dynamic || expands[at] && words[0] != "["
	switch base := filepath.Base(words[0]); {
	case base == "curl" || base == "wget" || base == "http" || base == "xh":
		if g, ok := gateAimed(gates, strings.Join(words, " ")); ok {
			s.deny = "Do not curl the " + g.Title + " API directly: use " + g.Command + "; writes are confirmed on the phone first."
		}
	case isLarkCLI(words[0]):
		c, deny, ok := parseLarkCLI(words[1:], nil)
		s.deny = deny
		if ok && !argsExpand {
			s.seen = append(s.seen, c)
		}
	case (base == "eval" || base == "source" || base == ".") && argsExpand:
		s.dynamic = true
	case base == "eval":
		s.script(strings.Join(words[1:], " "), gates, depth)
	default:
		if g, args := gateCall(gates, words); g >= 0 {
			for _, a := range args {
				if gateLeakFlags[a] && s.deny == "" {
					s.deny = gateLeakDeny(gates[g], a)
				}
			}
			if !argsExpand {
				if c, _, ok := ParseGateCall(gates[g], args, s.cwd); ok {
					c.Gate = g
					s.seen = append(s.seen, c)
				}
			}
		}
		if i := ShellScriptIndex(words); i >= 0 && expands[at+i] {
			s.dynamic = true
		} else if i >= 0 {
			s.script(words[i], gates, depth)
		}
	}
}

func (s *larkScan) named(gates []int) {
	for _, i := range gates {
		if !slices.Contains(s.gates, i) {
			s.gates = append(s.gates, i)
		}
	}
}

func (s *larkScan) script(code string, gates []proto.CommandGate, depth int) {
	f, _ := syntax.NewParser().Parse(strings.NewReader(code), "") // a shell runs what parses before an error
	s.file(f, gates, depth+1)
}

// larkPlain reads stmts as the plain command ClassifyLark reads calls off; ok is false when they are anything else.
func larkPlain(stmts []*syntax.Stmt, gates []proto.CommandGate, cwd string, risk Risk) (Verdict, bool) {
	if script, ok := larkShellScript(stmts); ok {
		f, err := syntax.NewParser().Parse(strings.NewReader(script), "")
		if err != nil {
			return Verdict{}, false
		}
		stmts = f.Stmts
	}
	var pipes [][]*syntax.Stmt
	if !larkPipelines(stmts, &pipes) {
		return Verdict{}, false
	}
	var v Verdict
	// lone: one gated call, at most under timeout, piped only into filters, with no assignment or redirect: nothing in
	// the command runs before it or changes its directory.
	lone, relFile := len(pipes) == 1, false
	for _, pipe := range pipes {
		for i, st := range pipe {
			call := st.Cmd.(*syntax.CallExpr)
			words, bare, ok := larkLiteralWords(call.Args)
			if !ok || len(words) == 0 {
				return Verdict{}, false
			}
			for _, r := range st.Redirs {
				if !larkSafeRedirect(r) {
					return Verdict{}, false
				}
			}
			lone = lone && len(st.Redirs) == 0 && len(call.Assigns) == 0
			if i > 0 {
				if len(call.Assigns) > 0 || !larkFilters[words[0]] || words[0] == "cd" || !larkFilterStays(words) {
					return Verdict{}, false
				}
				continue
			}
			if len(words) > 2 && words[0] == "timeout" && TimeoutArg.MatchString(words[1]) {
				words, bare = words[2:], bare[2:]
			}
			gate, args := gateCall(gates, words)
			switch {
			case words[0] == "lark-cli" && bare[0] && len(call.Assigns) == 0:
				c, deny, ok := parseLarkCLI(words[1:], risk)
				if deny != "" {
					return Verdict{Deny: deny}, true
				}
				if !ok {
					return Verdict{}, false
				}
				v.Calls = append(v.Calls, c)
				v.CliWrite = v.CliWrite || !c.cliRead()
			case gate >= 0 && !slices.Contains(bare[:len(words)-len(args)], false) && larkGateEnv(gates[gate], call.Assigns):
				c, deny, ok := ParseGateCall(gates[gate], args, cwd)
				if deny != "" {
					return Verdict{Deny: deny}, true
				}
				if !ok {
					return Verdict{}, false
				}
				c.Gate = gate
				relFile = relFile || c.RelFile
				v.Calls = append(v.Calls, c)
			case larkFilters[words[0]] && len(call.Assigns) == 0 && larkFilterStays(words):
			default:
				return Verdict{}, false
			}
		}
	}
	// A relative @file body or query input is read from cwd at check time. Whatever else the command runs may run
	// the call elsewhere or change the file first, so its contents are known only for a lone call (#8404).
	if relFile && !lone {
		return Verdict{}, false
	}
	v.Other = len(v.Calls) == 0
	return v, true
}

// larkFileFilters are the filters that read the files their operands name.
var larkFileFilters = map[string]bool{"jq": true, "head": true, "tail": true, "grep": true, "egrep": true, "wc": true, "sort": true, "uniq": true, "cut": true, "column": true}

// larkFilterStays: a filter's words keep it one that only formats what it is given, so the whole command can go without
// the usual permission flow: it reads no environment (jq's env, $ENV) and no program file (jq -f), writes no file
// (sort -o, uniq's output operand), and reads no file outside the conversation's directory, /tmp and /dev (an absolute
// path or "..").
func larkFilterStays(words []string) bool {
	operands := 0
	for _, w := range words[1:] {
		if larkFileFilters[words[0]] {
			switch {
			case w == "..", strings.HasPrefix(w, "../"), strings.Contains(w, "/../"), strings.HasSuffix(w, "/.."):
				return false
			case strings.HasPrefix(w, "/") && w != "/tmp" && !strings.HasPrefix(w, "/tmp/") && !strings.HasPrefix(w, "/dev/"):
				return false
			}
		}
		switch words[0] {
		case "jq":
			if strings.Contains(strings.ToLower(w), "env") || w == "-f" || strings.HasPrefix(w, "--from-file") {
				return false
			}
		case "sort":
			if strings.HasPrefix(w, "--output") || strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, "o") {
				return false
			}
		case "date":
			if strings.HasPrefix(w, "--file") || strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.ContainsAny(w, "fs") {
				return false
			}
		}
		if w == "-" || !strings.HasPrefix(w, "-") {
			operands++
		}
	}
	return words[0] != "uniq" || operands <= 1
}

// larkShellScript is the script of a command that only hands one to a shell, `sh|bash|zsh [-l] -c|-lc SCRIPT`.
func larkShellScript(stmts []*syntax.Stmt) (string, bool) {
	if len(stmts) != 1 || !larkPlainStmt(stmts[0]) || len(stmts[0].Redirs) > 0 {
		return "", false
	}
	call, ok := stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 {
		return "", false
	}
	words, _, ok := larkLiteralWords(call.Args)
	if !ok || len(words) < 3 {
		return "", false
	}
	switch filepath.Base(words[0]) {
	case "sh", "bash", "zsh":
	default:
		return "", false
	}
	switch {
	case len(words) == 3 && (words[1] == "-c" || words[1] == "-lc"):
		return words[2], true
	case len(words) == 4 && words[1] == "-l" && words[2] == "-c":
		return words[3], true
	}
	return "", false
}

// larkPipelines appends to out the pipelines of a flat list of statements (`;`, `&&`, `||`, newlines), each its simple
// commands in order; false when stmts are anything else.
func larkPipelines(stmts []*syntax.Stmt, out *[][]*syntax.Stmt) bool {
	for _, st := range stmts {
		if !larkPlainStmt(st) {
			return false
		}
		if b, ok := st.Cmd.(*syntax.BinaryCmd); ok && (b.Op == syntax.AndStmt || b.Op == syntax.OrStmt) {
			if len(st.Redirs) > 0 || !larkPipelines([]*syntax.Stmt{b.X, b.Y}, out) {
				return false
			}
			continue
		}
		var pipe []*syntax.Stmt
		if !larkPipe(st, &pipe) {
			return false
		}
		*out = append(*out, pipe)
	}
	return true
}

func larkPipe(st *syntax.Stmt, out *[]*syntax.Stmt) bool {
	if !larkPlainStmt(st) {
		return false
	}
	switch c := st.Cmd.(type) {
	case *syntax.CallExpr:
		*out = append(*out, st)
		return true
	case *syntax.BinaryCmd:
		return (c.Op == syntax.Pipe || c.Op == syntax.PipeAll) && len(st.Redirs) == 0 && larkPipe(c.X, out) && larkPipe(c.Y, out)
	}
	return false
}

func larkPlainStmt(st *syntax.Stmt) bool { return !st.Negated && !st.Background && !st.Coprocess }

// larkLiteralWords are words' values when every one is literal (larkWord), and which are bare: one unquoted,
// unescaped literal, the only way a command's name reaches the program a gate knows.
func larkLiteralWords(words []*syntax.Word) (values []string, bare []bool, ok bool) {
	values, bare = make([]string, len(words)), make([]bool, len(words))
	for i, w := range words {
		var literal bool
		if values[i], literal, _ = larkWord(w); !literal {
			return nil, nil, false
		}
		lit, single := w.Parts[0].(*syntax.Lit)
		bare[i] = single && len(w.Parts) == 1 && !strings.Contains(lit.Value, `\`)
	}
	return values, bare, true
}

// larkGateEnv: every assignment before a gated call sets one of its AllowedEnv to a literal value.
func larkGateEnv(g proto.CommandGate, assigns []*syntax.Assign) bool {
	for _, a := range assigns {
		if a.Append || a.Naked || a.Index != nil || a.Array != nil || !slices.Contains(g.AllowedEnv, a.Name.Value) {
			return false
		}
		if a.Value != nil {
			if _, literal, _ := larkWord(a.Value); !literal {
				return false
			}
		}
	}
	return true
}

// larkSafeRedirect: a redirect to /dev/null, under /tmp or to another descriptor, written literally (SafeRedirect).
func larkSafeRedirect(r *syntax.Redirect) bool {
	if r.Hdoc != nil || r.Word == nil {
		return false
	}
	target, literal, _ := larkWord(r.Word)
	if !literal {
		return false
	}
	n := ""
	if r.N != nil {
		n = r.N.Value
	}
	return SafeRedirect(n + r.Op.String() + target)
}

// larkWord is a word after quote removal, "$" standing for each expansion in it. literal: the shell passes it on as it
// reads (no expansion, glob, brace, tilde, $'…' or $"…"); expands: an expansion, glob, brace, escape in $'…' or a
// translation in $"…" can make it something else when it runs.
func larkWord(w *syntax.Word) (value string, literal, expands bool) {
	var b strings.Builder
	literal = true
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "*?[{") {
				literal, expands = false, true
			}
			literal = literal && !strings.Contains(p.Value, "~")
			b.WriteString(larkUnescape(p.Value, false))
		case *syntax.SglQuoted:
			literal = literal && !p.Dollar
			expands = expands || p.Dollar && strings.Contains(p.Value, `\`)
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			literal = literal && !p.Dollar
			expands = expands || p.Dollar
			for _, q := range p.Parts {
				if lit, ok := q.(*syntax.Lit); ok {
					b.WriteString(larkUnescape(lit.Value, true))
				} else {
					literal, expands = false, true
					b.WriteByte('$')
				}
			}
		default:
			literal, expands = false, true
			b.WriteByte('$')
		}
	}
	return b.String(), literal, expands
}

// larkUnescape removes the backslashes the shell removes: before any character unquoted, before $ ` " \ in double
// quotes, and with the newline of a line continuation.
func larkUnescape(s string, quoted bool) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next == '\n' {
				i++
				continue
			}
			if !quoted || strings.IndexByte("$`\"\\", next) >= 0 {
				b.WriteByte(next)
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var redirectFD = lazyre.New(`^[0-9]*[<>]&[0-9]+$`)

// SafeRedirect: every redirection in r goes to /dev/null, under /tmp or to another descriptor. ClassifyLark reads calls
// only off commands redirected so; readsOnlyMemory also rejects /tmp.
func SafeRedirect(r string) bool {
	for _, t := range strings.Fields(r) {
		if strings.ContainsAny(t, "$`*?[]{}~\"'\\") {
			return false
		}
		if strings.HasSuffix(t, ">") || strings.HasSuffix(t, "<") {
			return false
		}
		if redirectFD.MatchString(t) {
			continue
		}
		t = strings.TrimLeft(t, "0123456789&>")
		t = filepath.Clean(t)
		if t == "/dev/null" || strings.HasPrefix(t, "/tmp/") {
			continue
		}
		return false
	}
	return true
}

// gateOf is the gate whose command or script name is, -1 for none.
func gateOf(gates []proto.CommandGate, name string) int {
	for i, g := range gates {
		if g.Command != "" && name == g.Command || g.Script != "" && (name == g.Script || strings.HasSuffix(name, "/"+g.Script)) {
			return i
		}
	}
	return -1
}

// gateCall is the gate a command's words call and the words after its name (`<gate> …` or `bash|sh <gate script> …`),
// -1 for none.
func gateCall(gates []proto.CommandGate, words []string) (int, []string) {
	if len(words) > 1 && (words[0] == "bash" || words[0] == "sh") {
		if i := gateOf(gates, words[1]); i >= 0 {
			return i, words[2:]
		}
	}
	if len(words) > 0 {
		if i := gateOf(gates, words[0]); i >= 0 {
			return i, words[1:]
		}
	}
	return -1, nil
}

// larkGatesInText are the gates named among the fields of text the shell parser could not read, or packed into one
// word (`env -S "ex POST …"`).
func larkGatesInText(gates []proto.CommandGate, text string) []int {
	var named []int
	for _, field := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\n='\"`;&|()<>", r) }) {
		if i := gateOf(gates, field); i >= 0 && !slices.Contains(named, i) {
			named = append(named, i)
		}
	}
	return named
}

// gateAimed: text reaches a gate's API (its base's host, or its path prefix).
func gateAimed(gates []proto.CommandGate, text string) (proto.CommandGate, bool) {
	for _, g := range gates {
		if h := larkHost(g.Env[g.BaseEnv]); h != "" && strings.Contains(text, h) || g.PathPrefix != "" && strings.Contains(text, g.PathPrefix) {
			return g, true
		}
	}
	return proto.CommandGate{}, false
}

func larkHost(base string) string {
	h := base
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	h, _, _ = strings.Cut(h, "/")
	return h
}
