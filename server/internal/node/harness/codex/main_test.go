package codex

import (
	"os"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Main(m.Run)) }
