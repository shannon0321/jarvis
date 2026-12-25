package harness

import (
	"encoding/json"
	"os"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// CheckWorkdir refuses to start an agent in a folder that is not there, such as the worktree of a finished task. The
// system reports that as the program missing ("fork/exec /bin/zsh: no such file or directory"), which sends the reader
// after a shell that is fine.
func CheckWorkdir(dir string) error {
	if dir == "" {
		return nil
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() || err != nil && !os.IsNotExist(err) {
		return nil // there, or not ours to judge: the start says what is wrong
	}
	return &rpc.Error{Code: proto.CodeNoFolder, Message: i18n.T(i18n.Default, "rpc-errors.workdir_gone", i18n.Args{"path": dir}),
		Data: json.RawMessage(`{"delivered":"none"}`)}
}
