package assistant

import "github.com/shannon0321/jarvis/server/internal/managerconf"

// A manager made in the app is the same program as the assistant the hub starts, with
// a directory of its own: manager.json there says who it is and where the hub is, and everything it keeps on disk (the
// knowledge base, secret.key, extensions and SQLite database) is under it.

const ManagerFile = managerconf.ManagerFile

type ManagerConfig = managerconf.ManagerConfig

var (
	DefaultManagerDir    = managerconf.DefaultManagerDir
	ReadManagerConfig    = managerconf.ReadManagerConfig
	WriteManagerConfig   = managerconf.WriteManagerConfig
	WriteManagerConfigTo = managerconf.WriteManagerConfigTo
)
