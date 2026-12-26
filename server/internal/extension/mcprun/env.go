package mcprun

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var envName = lazyre.New(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Runner starts an isolated stdio source. MemoryOnly gives Node sources only
// anonymous or memory-backed scratch space.
type Runner struct{ MemoryOnly bool }

func ValidEnv(k string) bool {
	up := strings.ToUpper(k)
	return envName.MatchString(k) && !compat.ReservedEnv(up) &&
		!strings.HasPrefix(up, "LD_") && !strings.HasPrefix(up, "DYLD_") && !strings.HasSuffix(up, "_PROXY") &&
		!slices.Contains([]string{"PATH", "HOME", "TMPDIR", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR",
			"NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP", "BASH_ENV", "ENV", "PERL5OPT", "RUBYOPT"}, up)
}
