package gates

import (
	"path/filepath"
	"strings"
)

// The shell words the gates read: wrappers that run the command after them, shells that run a script given with -c,
// and variable assignments. The effect gate (effect.go), the CUA gate (cua_gate.go) and the Lark gate's write check
// (gateWrite) and scan (larkgate_classify.go) share them.

// Each wrapper describes options without a value, options with a value, and
// required positional arguments before the executable. Unknown options stop parsing.
type commandWrapper struct {
	flags, values string
	positional    int
	assignments   bool
}

var CommandWrappers = map[string]commandWrapper{
	"env":     {flags: "- -i --ignore-environment -0 --null -v --debug", values: "-u --unset -C --chdir --argv0", assignments: true},
	"sudo":    {flags: "-A -b -E -H -K -k -n -P -S --askpass --background --preserve-env --set-home --reset-timestamp --non-interactive --stdin", values: "-u --user -g --group -h --host -p --prompt -C --close-from -D --chdir -R --chroot -T --command-timeout -r --role -t --type --other-user", assignments: true},
	"nice":    {values: "-n --adjustment"},
	"timeout": {flags: "--preserve-status --foreground -v --verbose", values: "-s --signal -k --kill-after", positional: 1},
	"nohup":   {},
	"command": {flags: "-p"},
	"builtin": {},
	"exec":    {flags: "-c -l", values: "-a"},
	"xargs":   {flags: "-0 --null -r --no-run-if-empty -t --verbose -p --interactive -x --exit", values: "-I --replace -d --delimiter -E --eof -L --max-lines -n --max-args -P --max-procs -s --max-chars --process-slot-var"},
	"stdbuf":  {values: "-i --input -o --output -e --error"},
	"time":    {flags: "-p --portability -v --verbose -a --append -q --quiet", values: "-f --format -o --output"},
	"setsid":  {flags: "-c --ctty -f --fork -w --wait"},
	"busybox": {},
	// macOS's own, and the names Homebrew gives the GNU ones.
	"caffeinate": {flags: "-d -i -m -s -u", values: "-t -w"},
	"arch":       {flags: "-32 -64 -c -arm64 -arm64e -i386 -x86_64 -x86_64h", values: "-arch -d -e"},
	"taskpolicy": {flags: "-a -b -s", values: "-c -d -g -l -t"},
	"gnice":      {values: "-n --adjustment"},
	"gtimeout":   {flags: "--preserve-status --foreground -v --verbose", values: "-s --signal -k --kill-after", positional: 1},
}

func wrapperOption(spec commandWrapper, word string) (takes, known bool) {
	return wrapperHasOption(spec.values, word), wrapperHasOption(spec.values+" "+spec.flags, word)
}

func wrapperHasOption(list, word string) bool {
	for _, item := range strings.Fields(list) {
		if item == word {
			return true
		}
	}
	return false
}

// UnwrapCommand returns a suffix of words, retaining its indexes for syntax metadata.
func UnwrapCommand(words []string) ([]string, bool) {
	for len(words) > 0 {
		name := filepath.Base(words[0])
		spec, wrapper := CommandWrappers[name]
		if !wrapper {
			return words, true
		}
		words = words[1:]
		// command's lookup mode prints names rather than invoking them.
		if name == "command" && len(words) > 0 && (words[0] == "-v" || words[0] == "-V") {
			return nil, true
		}
		for len(words) > 0 {
			w := words[0]
			if w == "--" {
				words = words[1:]
				break
			}
			if spec.assignments && IsAssignment(w) {
				words = words[1:]
				continue
			}
			if w == "-" && wrapperHasOption(spec.flags, w) {
				words = words[1:]
				continue
			}
			if !strings.HasPrefix(w, "-") || w == "-" {
				break
			}
			// nice also accepts an adjustment as -NUMBER.
			if (name == "nice" || name == "gnice") && len(w) > 1 && strings.Trim(w[1:], "0123456789") == "" {
				words = words[1:]
				continue
			}
			option, _, inline := strings.Cut(w, "=")
			takes, known := wrapperOption(spec, option)
			if strings.HasPrefix(w, "--") {
				if !known || inline && !takes {
					return words, false
				}
			} else if !known || inline { // arch's options are whole words (-arm64)
				// Short options can be combined; a value consumes the rest of the word.
				known, takes, inline = true, false, false
				for j := 1; j < len(w); j++ {
					var found bool
					takes, found = wrapperOption(spec, "-"+w[j:j+1])
					if !found {
						known = false
						break
					}
					if takes {
						inline = j+1 < len(w)
						break
					}
				}
				if !known {
					return words, false
				}
			}
			words = words[1:]
			if takes && !inline {
				if len(words) == 0 {
					return words, false
				}
				words = words[1:]
			}
		}
		if spec.assignments {
			for len(words) > 0 && IsAssignment(words[0]) {
				words = words[1:]
			}
		}
		if len(words) < spec.positional {
			return words, false
		}
		words = words[spec.positional:]
	}
	return words, true
}

// Direct invocations and applets exposed by busybox use the same shell table.
var CommandShells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
	"ash": true, "hush": true, "mksh": true, "pdksh": true, "posh": true, "yash": true,
	"oksh": true, "loksh": true, "csh": true, "tcsh": true, "rbash": true, "rksh": true,
}

// A shell consumes the word after the option containing c, including -lc and -cl.
// Match basenames with optional numeric versions, such as ksh93 and bash5.2.
func ShellScriptIndex(words []string) int {
	if len(words) == 0 || !CommandShells[strings.TrimRight(filepath.Base(words[0]), "0123456789.")] {
		return -1
	}
	for i := 1; i < len(words); i++ {
		option := words[i]
		if !strings.HasPrefix(option, "-") && !strings.HasPrefix(option, "+") || option == "--" {
			return -1
		}
		if wrapperHasOption("-o -O +o +O --rcfile --init-file", option) {
			i++
			continue
		}
		if option == "--command" || strings.HasPrefix(option, "-") && !strings.HasPrefix(option, "--") && strings.Contains(option[1:], "c") {
			if i+1 < len(words) {
				return i + 1
			}
			return -1
		}
	}
	return -1
}

// IsAssignment: w sets a shell variable (NAME=value).
func IsAssignment(w string) bool {
	k, _, ok := strings.Cut(w, "=")
	if !ok || k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if c == '_' || 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || i > 0 && '0' <= c && c <= '9' {
			continue
		}
		return false
	}
	return true
}
