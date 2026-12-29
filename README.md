# Jarvis

A self-hosted personal agent workspace: a hub on a server, a node on each of your computers that runs coding agents
(Claude Code, Codex and compatible app-server CLIs, Antigravity), an assistant that plans and supervises their work,
and a web app as the only client. Each installation serves one owner.

The programs and their state directory are named Persona (`personad`, `~/.persona`).

## Architecture

```
web app ⇄ hub ⇄ manager (assistant, devices, extensions) ⇄ node on each computer ⇄ agent CLIs
```

| Part | What it does | Code |
| --- | --- | --- |
| Hub | Authenticates, routes, relays and serves files. No product logic | `server/internal/hub` |
| Manager | Tasks, to-dos, inbox, schedules, the assistant, devices and extensions | `server/internal/{assistant,devices,extmgr}` |
| Node | Starts and drives agents on one computer: Claude Code over stream-JSON, Codex over app-server, Antigravity over ACP | `server/internal/node` |
| Web app | React, TypeScript, Vite | `web/` |
| Extensions | Go and TypeScript SDKs, JSON Schemas | `sdk/`, `schema/` |

State is SQLite, kept beside each program. The design is described in
[AGENTS/01-project-overview.md](AGENTS/01-project-overview.md).

## Quick start

For a local hub on Linux or macOS, install Git, Go 1.27, Node.js 22.13 or later with npm, Python 3 and the
agent CLIs you want to run. Use a normal user account with systemd user services or launchd.

```sh
git clone https://github.com/shannon0321/jarvis.git
cd jarvis
python3 scripts/source.py install
```

This builds the checked-out commit for this computer with the web app embedded in `personad`. It runs
`personad hub setup` to install the services, check the hub and pair a first device. Serve the hub over HTTPS
before reaching it from another computer. See [Configuration](AGENTS/operations/config.md).

### Upgrade a source installation

For hubs installed with this command, pull the version you trust and run the local upgrade.
If first-time setup was interrupted, repeat `python3 scripts/source.py install` to finish with the same build.

```sh
git pull --ff-only
python3 scripts/source.py upgrade
```

The command snapshots the local databases, asks the running hub to switch and checks the serving version.
To return to the preceding program and embedded web app, run `python3 scripts/source.py rollback`.
Database contents stay in place. Verified SQLite snapshots are under `db-backups/` in the state directory.

These commands build committed files only. They never run developer test suites, publish code or push to Git.
They manage a local single-binary installation. The [maintainer release](AGENTS/10-deployment.md) command
`scripts/deploy/deploy.sh` publishes `main` and updates the configured fleet.

## Custom app-server CLIs

A CLI that speaks Codex's app-server protocol can run as a launcher of its own. Declare it in
`~/.persona/app-server-launchers.json` on the computer that runs it:

```json
{
  "example": { "command": ["example-agent", "--profile", "work"], "display_name": "Example Agent" }
}
```

See [App-server launchers](AGENTS/operations/config.md#app-server-launchers).

## Development

[AGENTS.md](AGENTS.md) holds the rules that keep the code consistent. The fast gate is
`sh scripts/test/check-fast.sh`; `git config core.hooksPath scripts/hooks` runs it, and the privacy check, on every
commit.

`scripts/privacy_check.py` finds secrets, private network addresses, personal email addresses and home directory paths.
Keep your own names (employer, internal projects, people) out of the repository in
`~/.config/persona/private-words.txt`, which the check reads; `PRIVACY_CHECK_REQUIRE_WORDLIST=1` makes it refuse to run
without a list.

## Fork and attribution

Jarvis is forked and derived from an original MIT-licensed project, whose copyright line stays in [LICENSE](LICENSE)
and [NOTICE](NOTICE). It no longer follows that project. Several parts of the web app and the node are ported from [Cindy](https://github.com/makecindy/cindy)
under the Apache License 2.0. [NOTICE](NOTICE) lists the ported files and the third-party software.

## License and security

[MIT](LICENSE), except the files [NOTICE](NOTICE) names under other licenses. Report a vulnerability as
[SECURITY.md](SECURITY.md) describes.
