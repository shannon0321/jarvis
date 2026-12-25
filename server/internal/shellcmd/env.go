package shellcmd

import "strings"

// EnvValue returns the first definition of key, as getenv does after syscall.Exec.
func EnvValue(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, prefix); ok {
			return value
		}
	}
	return ""
}
