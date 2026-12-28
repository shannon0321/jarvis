# Deployment

> How a build reaches the machines that run Persona, and what you may and may not do there. Read this before you run
> `scripts/deploy`, change it, or change anything about how the programs start, update or restart. You usually arrive
> from core constraint 11 of `AGENTS.md`.

---

## The rule first

Deploying replaces the programs the owner is using right now, on the hub's machine and on their computers. You deploy
only when the owner asked for it in this conversation. Finishing a change, passing tests or merging a branch is not
a request to deploy.

## Updates interrupt nothing

Do not wait for Agents to be idle, and do not hold a release or a computer back for them:

| Part | How it goes over | What goes on meanwhile |
| --- | --- | --- |
| Hub and Manager | The blue-green switch behind the edge ("The hub's switch") | Requests, nodes and every turn; pages reconnect |
| A computer's node | The build is staged while Agents work, a runner of each kind starts beside the old one and takes each session over at its turn's end, and the host swaps in a second or two once nothing of its own is out: a tool call, a start, a headless conversation, a session on its way between runners | Every turn; a tool call that comes during the swap is asked again |

A release can go to the computers right away (Redeploy, `machine_redeploy`); by itself the manager takes its time
("Computers that update themselves"). Only two kinds of
node wait, for their own work and no longer: one without a service (`node --stdio`, or Windows, where the drivers run
in the host) and one older than the staged update. No release needs the node's service (`personad-node.service`,
`com.persona.node`) restarted or stopped, and you never do it: these guarantees are for the update path, not for a
service restart.

## Computers that update themselves

With `auto_update_nodes` on (the default; an "off" in `hub.json` or the update settings stays off) the manager updates
the computers by itself, with a brake (`server/internal/devices/rollout`):

| Rule | What it means |
| --- | --- |
| The build stands first | A computer is sent the hub's build once it has been live for 30 minutes. A newer release, or one taken back, starts the wait again: a run of releases is one update, and one rolled back within the 30 minutes reaches no computer. Only a build of the hub's own version goes, so a release without node packages sends nothing |
| One at a time, the hub's own first | The next starts only when this one runs the build and answers the same control-plane checks as before the update: its Agents' list, each CLI's own settings, and its launchers. On macOS the node checks folder access when a caller selects a workspace (`AGENTS/operations/mac-node-signing.md`). An offline computer gets the build when it is back. Three interrupted transfers leave that computer out of the current build |
| The first fault stops it | A refused update, a rollback, a computer that does not run the build within 20 minutes or does not answer within 2: nothing more is sent, one "Needs you" row in the Inbox says which computer and why, and it holds across releases and restarts |
| Putting it right | Once that computer runs the build and answers again (a Redeploy, or by itself; looked at every 10 minutes), or is removed, the others follow |

Redeploy and `machine_redeploy` work as before, at any time. The state is one record in the manager's settings,
`node.rollout`, beside each computer's `node.deploy.<id>`. A manager rolls out the computers it carries; one from
before the rollout is told "on" only where somebody chose it (capability `node.rollout`).

## What runs where

| Machine | Runs | Installed as |
| --- | --- | --- |
| The Linux server | hub, manager, its own node | systemd user services (`scripts/deploy/hub-systemd.sh`) behind the hub's edge, which holds the listening sockets while the binary is switched |
| Each computer of the owner | node and Persona Link | a launchd agent on macOS (`node-launchd.sh`), a systemd user service on Linux (`link-systemd.sh`) |

Two kinds of configuration exist, and neither is in the repository:

| File | Read by | Holds |
| --- | --- | --- |
| `~/.config/persona/config.json` (`PERSONA_CONFIG`) | only `scripts/` (through `scripts/persona_config.py`) | Machines, addresses and accounts to build for and deploy to. `config.example.json` shows its shape |
| `~/.persona/` on each machine (`PERSONA_HOME`) | the programs themselves | Run-time state: `hub.json`, `managers/assistant/manager.json`, `link.json`, keys |

`AGENTS/operations/config.md` is the field reference for both. A `PERSONA_*` environment variable overrides the
matching `hub.json` field without being written back.

## The command

```bash
scripts/deploy/deploy.sh                 # every machine of the configuration
scripts/deploy/deploy.sh <machine id>    # one machine
scripts/deploy/deploy.sh web             # only the web app: no restart
```

| What it does | Consequence for you |
| --- | --- |
| Refuses uncommitted changes, and code without a passing `scripts/test/release-gate.sh` | Commit, run the gate on that commit, then deploy. The record goes by the content (`09`), so code that passed once needs no second run, a rollback to it included |
| Refuses a checkout that lacks commits of local `refs/heads/main` | Deploy from the trunk or a branch that contains it. `PERSONA_DEPLOY_ANY_COMMIT=1` exists for a deliberate rollback only |
| Takes the operation lock (`scripts/deploy/operation_lock.py`) | Two deploys never overlap; do not work around a held lock |
| Builds the web app first (`npm ci` when the lock file changed, `npm run build`) | A failing web build, including the first-screen budget, stops the deploy before any machine is touched |
| Builds the server with `-tags "$(cat build-tags.txt)"` and a version from the nearest `v*` tag plus the build time | One build for all programs of a deploy; their versions must match |
| Runs one release plan, the same the hub's own update runs (`server/internal/hub/releaseplan`): stage every artifact, switch the hub, swap the controller of every node, report each machine | Nothing serving changes before every artifact is in place and checked; a node whose build does not run there is skipped before the hub switches |
| Stages each node's build beside its running one (`personad.staged`: checksum and `version` run there) and puts this build's node programs for every platform into the hub's `bin/nodes/` before it switches the hub | Nodes update themselves from the hub. Never update a hub by copying a binary and switching by hand: its nodes would not match |
| Switches the hub to the new binary behind its edge (`scripts/deploy/hub-systemd.sh`); when the switch fails the old hub keeps serving and the script restores the previous binary | A failed deploy leaves the owner on the old version, not on nothing. The switch overlaps when it can ("The hub's switch" below) |
| Then swaps each node's controller: the staged build goes in place and the resident is asked for a verified reload (`node-launchd.sh restart-verify`), the hub's own machine first | The script reads the version from the serving controller (the resident host) for up to 15 s and reports `pending_reload` while the host still finishes work it runs itself: headless conversations, built-in companions still in the host, starts and launcher switches (`reload.HostWork`). Terminal Agents and drivers in runners never hold it back and keep running through the activation |
| Ends with a report per machine: what its resident said, then the hub's own line for each (`controller current / 2 draining sessions`, from the update view's `release`, waited for up to a minute) | A `pending_reload` or a draining count is not a failure: the controller activates once its host's own work ends, and old runners finish their sessions there |
| Starts the runtime with two SQLite files under `PERSONA_HOME/db` | A legacy PostgreSQL install requires a verified import before either process starts |

## Changes that affect a running system

| If you change | Then remember |
| --- | --- |
| How a program starts, its flags, its service unit | Services installed earlier still start `personad` with the old arguments: keep them working |
| A migration | It runs when the new hub or manager first opens the database, under a lock; an old build may run against the new schema during a rollback (`04`). A hub build with one switches strictly; one without overlaps, so the old and the new hub share the database for up to 120 s ("The hub's switch") |
| Anything a node or the web app reads from the hub | Nodes and open pages are older than the hub for a while (`06`). Every API answer names the web build the hub serves (`X-Persona-Build`, `AGENTS/protocol/protocol.md`); an open page of another build reloads itself when quiet, else offers a reload, and keeps loading its own assets until then (the current and two previous builds stay) |
| What starts child processes or listens on a port | The reaping and listener rules of `02`: a switched hub must not inherit or orphan children and sockets |
| The updater (`internal/update`, `nodeupdate`) | A broken updater cannot fix itself. Test it against an installed older build before it ships |

## On the hub's machine

| Fact | Consequence |
| --- | --- |
| The hub is socket-activated | `systemctl --user stop personad` alone does not keep it stopped; stop `personad.socket` too |
| `PERSONA_HUB_EDGE=0 scripts/deploy/hub-systemd.sh` turns the edge off, `=1` on | That is the rollback of the switching mechanism itself |
| `PERSONA_HUB_OVERLAP=0` in the hub service's environment makes every switch strict | The rollback of the overlapped switch alone; the edge reads it when the service starts |
| The edge speaks protocol 2 (drain) | The first deploy of a build with it restarts the hub's service once (`hub switch` exits 3 for an older edge); switches after that can overlap |
| A slot that does not stop is killed after its stop timeout; extension programs run in their own process groups | Check for survivors before the next start |
| A local node started on the manager's stdio owns its companions only until that connection closes | On a machine that runs managed Agents, install the resident node with `node-launchd.sh install` while the old node is idle. The manager then reconnects through a relay. The resident owns those turns across Manager restarts. Restart the Manager through its binary watcher, which drains its own in-flight work. The Node activates a staged build once no work of its host's own is out; its runners' turns go on. |
| The node service runs every built-in driver in a runner (`personad node runner`, `AGENTS/operations/node-runners.md`); `PERSONA_NODE_RUNNERS=off` in its environment keeps them in the host | Their turns survive a host reload or crash, and a new build's runners take each session over at its turn's end; headless conversations stay in the host and hold its reload back; set it in the service definition so the service, its host and its runners agree, and never stop a runner by hand: an outdated one steps aside once idle |
| A macOS node keeps its privacy permissions across updates only when it is signed with a stable identity; by default it signs with a certificate the Mac makes for itself | `AGENTS/operations/mac-node-signing.md` |

## The hub's switch

The edge starts the new hub next to the one serving and lets it check itself (its configuration, its database) before
anything changes. Its standby then says whether it would apply a migration to the hub's database: it overlaps only when
the migrations it carries are exactly the ones the database recorded (`server/internal/hub/overlap`); any difference,
an error while telling, a storage cutover or a way back after a failed update is the strict order.

| Order | What happens | What a client sees |
| --- | --- | --- |
| Overlapped (no schema change) | New connections are held for the second or two the handover takes; the old hub gives up what only one hub may hold (the database writer's lock, the machines, the manager, the WebSockets and the bus) the way a planned stop does and says drained; the new hub is activated and gets every new connection; the old one finishes the HTTP requests it already had, for up to 120 s, then exits (the edge kills it a little after that) | A long download or streamed answer started before the switch ends whole; new requests reach the new build at once; WebSockets reconnect to it |
| Strict (a migration, or unknown) | New connections are held; the old hub stops whole (its requests in flight get the stop's 2 s), then the new one migrates the database and starts | As before: in-flight requests may be cut, nothing new is refused |

`python3 scripts/test/hub_overlap_e2e.py` runs both on this machine in a throwaway home (real edge, real slots, a
15 s download across the switch) and prints a JSON summary line.

For an existing local install with artifacts already staged under the operation
lock, set the absolute `PERSONA_HOME` and run
`scripts/deploy/hub-systemd.sh --switch-only persona-hub` (or `personad` when that
is the active edge program). The selected binary needs an executable `.prev`.
This entry only uses the blue-green switch path and leaves service units alone.

Local releases use `refs/heads/main` even when an `origin` remote is configured.
Before acquiring the Hub operation lock, verify the candidate by changed scope
(`AGENTS/09-testing.md`) and build its release artifacts (Hub, Manager, Node
packages, and Web assets when web or shared wire assets changed). When integrating
already-verified feature branches with zero merge conflicts, run
`sh scripts/test/check-fast.sh`, fast targeted smoke tests covering the integrated
change points (target `< 30 s`), and `go build`/`go vet` (with cross-platform
`GOOS=windows`/`GOOS=darwin` checks when `node`/`link` changed); do **not**
re-run full multi-package or large-package `-race` / partitioned test suites, and
skip web unit tests when `web/` and shared wire contracts are untouched. Expand
candidate verification to broader or full regression only when conflict resolution
changed code across packages, shared core protocols/interfaces or toolchain/core
dependencies changed, or the owner explicitly asks for full regression. Generate
the ancestry file with
`python3 scripts/deploy/deployed_commits.py --local --out <file> --commit <candidate>`.
While holding `<state root>/releases/hub/.publish.lock`, check that the tested
commit contains both local `main` and the running Hub commit, then
fast-forward the clean primary checkout with `git merge --ff-only <candidate>`.
Stage the same build's node packages, previous binaries and Web rollback copy,
switch the Hub with `--switch-only`, and activate the matching Web bundle.
Use `scripts/deploy/publish_web.py` under the same lock to prepare and atomically exchange
the disk Web bundle. The Vite manifest and retained inventories cover the current build and
the two previous sets of content-addressed assets so already open tabs can keep loading them.
The manager stages the switched Hub's build on the Hub's own machine itself
when node updates are on (below). Request `node-launchd.sh restart-idle` for an
existing resident Node and release the lock before waiting for it to activate. Verify the Hub health
commit, the served Web assets and the running Manager and Node binary versions.

A successful full deployment passes the commit and program digests to the local or remote lock holder.
It verifies the installed programs, backs them up as `releases/hub/hub-<commit>` and retires old releases there
(`scripts/deploy/release_gc.py`). A release is a folder whose name carries the commit or the time of a build, made
by the publisher or by hand. It goes once nothing in it has changed for seven days, unless one of these keeps it:

| What keeps a release | Detail |
| --- | --- |
| Its rank | It is one of the three newest releases or of the three newest verified backups |
| A pointer or a receipt | A file or link beside the releases, or a finished SQLite cutover, names it or its full commit; the live commit counts as named |
| A link or a service | A link anywhere in `PERSONA_HOME`, or a systemd unit, leads into it; links that stay inside the release do not count |
| A process | It runs from the release, works in it, or has a file of it open or mapped, as far as `/proc` shows the publisher. Without `/proc` (macOS) only verified backups go |

Everything stays while a transition is unfinished, or a pointer or a release cannot be read. What is not a release
always stays: files, folders without a build in their name (`diagnostic-maps`, `sqlite-cutover`, `web.prev`,
`nodes.prev`) and a `hub-` folder that does not match its receipt. Give a folder you make here by hand the commit or
build time in its name, or neither when it has to last. This retention does not manage the Web asset generations or
the separate rollback binaries.

## After a deploy

When the hub updates itself, the new hub runs the rest of the release once it confirmed the update: the node packages
go where Redeploy takes them, and the computers take them by the manager's rollout above or a Redeploy. It logs a
report line per machine once every reachable controller is current or after two minutes (`update:
release: <machine>: controller current / 0 draining sessions`). `GET /api/v1/hub/update` carries the same report,
read now, as `release`.

Whatever switched the hub (its own update, a deploy, `--switch-only`), the manager sees the hub's new build and, with node
updates on, its rollout stages it on the hub's own machine first, through its resident, when that resident stages while
it works and the matching node package is in place. Replacing the node program never cuts
the main conversation or a running turn: each runner kind's new generation starts at once beside the old one, which
hands its sessions over at their turns' ends, and the host activates at its next idle boundary. A task that starts on a
runner older than the hub's build carries a note on its card.

The machine’s Redeploy action uses the resident update protocol when the running Node supports it, including on SSH connections and on the hub's own machine, whose resident takes the hub's build as an already installed target and activates it once the host's own work ends. `machines_list` reports `controller_outdated`, `blocking_sessions` (the outdated controller's own sessions at work, which hold its activation back) and `draining_sessions` (sessions old-build runners still finish; AGENTS/operations/node-runners.md). A staging receipt reports `pending_reload` until the Node reports the target version. SSH fallback verifies the artifact and leaves activation to the resident watcher.
Each upload captures the installed image at Begin. A competing disk change cancels that upload and a retry
can use the newly installed image. The updater checks the backup's actual version for rollback and asks for
an idle reload when the target is already installed.

A service definition from before `node --service` (`node --attach`: the node and every Agent in one process) runs as
the service all the same from the first build after it that is activated: the process the service manager started
becomes the service, and its host and runners start below it. That one activation still waits for the old process to be
idle, since it is the old build that decides. `node-launchd.sh install` and `activate-service` write and load the
newer definition, for what else it says; activation acquires the runtime retirement lease and defers if the resident
cannot safely release it. Read back the serving version with `personad node --serving-version` and the actual service
definition from the OS.

Check what the owner would notice, not what the script printed: the hub answers, the manager is joined, each
computer shows as connected, and a message to an Agent goes through and comes back. Check the running Node version separately when it is waiting for work to finish. `personad node doctor` on a computer
reports what that node needs. If something is wrong, say so first and roll back with the previous commit rather than
patching forward on a live system.

## What you never do

- Read or edit the owner's live files (`~/.persona/hub.json`, `manager.json`, `secret.key`, service files) to "check
  something". Use the test profile and a throw-away home.
- Restart, stop or signal a running service outside a deploy the owner asked for.
- Put a machine name, address, token or account into the repository, a log or a commit message. The privacy scan
  blocks the commit.

## Moving an installed PostgreSQL runtime to SQLite

Rehearse the exact candidate pair and verify both stores before the deployment lock. Legacy configurations stay in
place for the importer and rollback before the SQLite writer boundary. The native Linux or macOS Hub edge must
already be running. The Manager must run as an independent service with its resident node keeping managed turns.

Under the Hub publish lock, arm a private `releases/hub/sqlite-cutover/<full candidate commit>/plan.json` under
`PERSONA_HOME`. It contains `commit`, the verified `rehearsal_dir`, the configured `database_dir`, and the
`importer_sha256` of the staged `persona-migrate-sqlite` in that same private directory. The final data directory
must not yet exist. The plan is applied only to its exact commit.

- Install the candidate Manager at the watched executable path. The old Manager waits for idle, drains and
  replaces itself. Verify `manager-drained` is the PID of the service using the candidate Manager inode. The
  candidate waits without opening a database or accepting work.
- Stage the candidate Hub at the installed startup path and retain the old binary as the explicit pre-activation
  fallback. Verify the service startup path resolves to the staged candidate so a restart cannot reopen PostgreSQL
  during the handoff. Ask the live edge to switch using the native `hub switch` command.
- The standby verifies the staged importer and both rehearsal files. The edge holds new connections and waits
  for the old Hub's process to exit. The new slot then verifies quiescent PostgreSQL sources, reruns the import
  and publishes the exact SQLite pair. It binds its listeners, reads back its active PID and build from the edge,
  and records `sqlite-authoritative` before startup writes. The edge may queue new connections for up to 60 seconds.
- Verify Hub health on the candidate commit, then write the candidate commit followed by a newline to the
  mode-0600 `activate-manager` file. The Manager rechecks the authority marker and the two databases before
  connecting. Read back its executable version and verify its bus, devices and data.
- Before the authority marker, a failed switch may return to the preserved PostgreSQL binaries. After the marker,
  restart or fix the SQLite candidate using the published files. PostgreSQL is left untouched and cannot receive
  later SQLite writes through a binary rollback. Never restart an old binary over the previous databases after
  authority changes. Retain the old data, the verified candidate pair and activation evidence separately.

The offline drill `scripts/test/backup_restore_drill.py --execute --binary /path/to/personad` uses an isolated
SQLite fixture and compares database rows and runtime files after restore. Running `personad backup create`
directly makes WAL snapshots with `VACUUM INTO` and zstd compression. Default backup retention affects only
verified SQLite bundles in `backups/sqlite`.
