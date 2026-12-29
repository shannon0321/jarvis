// Package deployment stages and observes Node images without controlling the resident process.
package deployment

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Gzip is r gzipped as it is read, for an ssh's stdin. The caller closes it once ssh is done: exec copies a
// non-*os.File Stdin in its own goroutine and never closes it, so once ssh exits early (auth failure, connect timeout,
// the remote script failing, ctx done) nothing reads it, and the gzip writer would block for good (#2377). Closing it
// makes that Write fail with io.ErrClosedPipe so it returns.
func Gzip(r io.Reader) *io.PipeReader {
	pr, pw := io.Pipe()
	go func() {
		zw, _ := gzip.NewWriterLevel(pw, gzip.BestSpeed)
		_, err := io.Copy(zw, r)
		if err == nil {
			err = zw.Close()
		}
		pw.CloseWithError(err)
	}()
	return pr
}

// ExitWrapper is the deploy script's exit status when bin is a script (remote_bin a wrapper that sets the node's
// environment, PERSONA_HOME say, and execs personad): replacing it would move the node to another data directory and
// machine uid, so nothing is replaced and the owner updates the binary the wrapper runs.
const ExitWrapper = 5

// Script installs the checked binary. It never controls the resident
// process or disconnects a stdio node that may own a turn.
// An installed file that is a script is never replaced (ExitWrapper); one that is replaced is kept as bin.prev.
// personaNode: the binary is persona-node, which never replaces a file that is not persona-node already (a personad,
// which may run a hub or a manager too, put there since the node said what it runs). The file says which it is in
// node-update-check; a build that does not say is personad.
func Script(bin, digest string, personaNode bool) string {
	target := Quote(bin)
	if rest, ok := strings.CutPrefix(bin, "~/"); ok {
		target = `"$HOME"/` + Quote(rest)
	}
	keep := ""
	if personaNode {
		keep = `if [ -e "$b" ] && ! "$b" node-update-check 2>/dev/null | grep -q '"program":"persona-node"'; then ` +
			`echo "$b is personad, which may run a hub or a manager too: not replacing it with persona-node" >&2; exit 3; fi; `
	}
	return POSIXCommand("set -e; b=" + target + `; mkdir -p "$(dirname "$b")"; stage=$(mktemp "${b}.new.XXXXXX"); ` +
		`trap 'rm -f "$stage"' EXIT; gzip -dc > "$stage"; ` +
		`if command -v sha256sum >/dev/null 2>&1; then sum=$(sha256sum < "$stage"); else sum=$(shasum -a 256 < "$stage"); fi; ` +
		`[ "${sum%% *}" = ` + Quote(digest) + ` ] || { echo "staged node checksum mismatch" >&2; exit 4; }; chmod 755 "$stage"; ` + keep +
		`if ! "$stage" version >/dev/null; then echo "$b failed its staged version check: keeping the current binary and node" >&2; exit 4; fi; ` +
		`if [ -f "$b" ] && [ "$(head -c 2 "$b")" = '#!' ]; then ` +
		`echo "$b is a script, not personad: not replacing it (update the personad it runs instead)" >&2; exit ` + strconv.Itoa(ExitWrapper) + `; fi; ` +
		`if [ "$(uname -s)" = Darwin ]; then info=$("$stage" node-update-check); ` +
		`sign=$(printf %s "$info" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("sign_install",False))'); ` +
		`if [ "$sign" = True ]; then "$stage" node sign-install "$b"; fi; fi; ` +
		`if [ -f "$b" ]; then ln -f "$b" "$b.prev" 2>/dev/null || cp -p "$b" "$b.prev"; fi; ` +
		`mv "$stage" "$b"`)
}

// Quote quotes s for a POSIX shell only (the script inside POSIXCommand); a remote command goes through
// anyShellQuote.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// POSIXCommand is a remote command that runs a POSIX sh script on any machine. sshd hands the remote command to the
// user's login shell, which is not always a POSIX shell: on a machine whose login shell is fish the script failed at
// its first assignment and nothing was installed (#1770). `sh -c <script>` reads the same in sh, bash, zsh, fish and
// csh once the script is quoted by anyShellQuote; sh then runs the script itself.
func POSIXCommand(script string) string { return "sh -c " + LoginShellQuote(script) }

// anyShellQuote quotes s as one word that POSIX shells, fish and csh all read back as s. Inside single quotes fish
// still takes \\ and \' as escapes and csh still expands !history (POSIX shells take all three literally), so a quote,
// a backslash or a ! is put outside the quotes, backslash-escaped, which every one of them reads alike. s must be one
// line: csh rejects a newline inside quotes.
func LoginShellQuote(s string) string {
	return "'" + strings.NewReplacer(`'`, `'\''`, `\`, `'\\'`, `!`, `'\!'`).Replace(s) + "'"
}

func StageSSH(ctx context.Context, host, remote, bin string, guard bool) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	f, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", host, Script(remote, hex.EncodeToString(hash.Sum(nil)), guard))
	pr := Gzip(f)
	defer pr.Close()
	cmd.Stdin = pr
	if out, err := cmd.CombinedOutput(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == ExitWrapper {
			return i18n.Err("devices-deploy.wrapper", i18n.Args{"path": remote})
		}
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return i18n.Err("devices-deploy.install_failed", i18n.Args{"err": msg})
	}
	return nil
}
