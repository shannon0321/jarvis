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

Persona Link has its own executable and service. Node rollout leaves both alone. To upgrade a separately installed
Mac connector, run the verified new `persona-link install --no-node` in the login session with the owner's approval.
This reloads Link. Active Link waits at most one default heartbeat interval between ordinary retries, resets its delay
after a pong and honors credential refusals and rate limits separately.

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
| `~/.config/persona/config.json` (`PERSONA_CONFIG`) | only `scripts/` (through `scripts/persona_config.py`) | Machines, addresses and accounts to build for and deploy to. `config.example.json` shows its shape. The hub's own machine needs none: without it, `deploy.sh` releases to the hub that is set up there |
| `~/.persona/` on each machine (`PERSONA_HOME`) | the programs themselves | Run-time state: `hub.json`, `managers/assistant/manager.json`, `link.json`, keys |

`AGENTS/operations/config.md` is the field reference for both. A `PERSONA_*` environment variable overrides the
matching `hub.json` field without being written back.

## Operator source installations

For a self-hosted single-binary hub use `python3 scripts/source.py install`, then `upgrade` after a fast-forward
pull, or `rollback` to restore the verified predecessor. See the [quick start](../README.md#quick-start).
The builder pins the checkout's commit, builds one local program with the embedded client in a disposable clone
and delegates first installation to `personad hub setup`. Local switches share the publication lock, snapshot SQLite,
keep the previous executable, use the existing edge and verify the serving version. A rollback checks the digests
of both programs and leaves database contents in place. The source installer owns its verified pair under
`releases/source/`. A pending first setup resumes the same build. An interrupted switch restores the last confirmed
build before the next operation. Only hashed assets are retained on disk for open tabs. The operator workflow has
no Git publication, release-gate record or developer test dependency. Never use it to publish the project, replace a split installation or update a fleet.

## The command

**Rule.** A local source switch may report `pending_reload` while the same resident finishes host work.
Require `node_update_stage` from the connected Node through the identity-checked update relay before
and after the switch. The fresh Manager roster and live Hub inventory must identify the serving predecessor.
Verify the installed digest and the replacement's `node-update-check` identity and handover support
(`scripts/deploy/source_update.py`, `Live.smoke`). The Node owns activation.
**Reject** an unverified replacement, an unrelated serving version, or a temporary stdio Node still on the old build.

Maintainers publish the project and update the configured machines through this command only.

```bash
sh scripts/test/release-gate.sh --mode fast  # the gate selects synchronous full for high risk (09)
scripts/deploy/deploy.sh                 # release it to every machine of the configuration
scripts/deploy/deploy.sh <machine id>    # to one machine
scripts/deploy/deploy.sh web             # only the web app: no switch
scripts/deploy/deploy.sh rollback        # put back what the last release on the hub replaced
```

**Rule.** For bounded changes the fast pass starts full verification on a detached copy of the exact commit.
Shared or high-risk changes need full verification before publication. See [the gate policy](09-testing.md#the-release-gate-and-machine-sizes).
**Reject** deploying with a failed or abandoned provisional record. Stop further rollout after a late failure
and publish a verified correction. Consumers use Git trees and role inputs without signing setup.

This is the one way to release, run in a checkout of the commit. Do not push `main`, copy programs into a state root or
switch the hub by hand, and do not write a script that does. When the command lacks something, change the command.
`hub-systemd.sh` asks for the gate's record as well: it puts a build without one live only when the running build already
contains its commit, which is going back.

| What it does | Consequence for you |
| --- | --- |
| Refuses uncommitted changes, and code without a passing `scripts/test/release-gate.sh` | Commit, run the gate on that commit, then deploy. A full record covers the tree. A provisional record needs a live full worker and a covered base (`09`) |
| Takes the operation lock, `releases/hub/.publish.lock` (`scripts/deploy/operation_lock.py`) | Two releases never overlap; exit 75 says another one is running. Do not work around it |
| Refuses a commit that lacks local `main`, `origin`'s `main` or the build the hub runs | Rebase onto it and run the gate on the result. No release takes another one back |
| Builds everything before anything changes: the programs with `-tags "$(cat build-tags.txt)"` and a version from the nearest `v*` tag plus the build time, and the web app together. Up to two platform builds share the Go CPU budget with the web build | One build for all programs of a release; their versions must match. A failing build, the first-screen budget included, leaves `main` and every machine as they were |
| Makes the commit `main`: pushes it to `origin`, then fast-forwards the local branch in the checkout that has it | What runs is always on `main` |
| Runs one release plan, the same the hub's own update runs (`server/internal/hub/releaseplan`): stage every artifact, switch the hub, swap the controller of every named node, report each machine | Nothing serving changes before every artifact is in place and checked; a node whose build does not run there is skipped before the hub switches |
| Stages the Hub, the Manager, the node programs of every platform and the web app in `releases/hub/next` of the hub's state root, and exchanges them with the installed files. The files that were replaced stay in `releases/hub/previous` | Nodes update themselves from the hub's `bin/nodes/`, so its packages are always of the hub's build |
| Copies the Hub's and the Manager's database when the build has a migration that the live one lacks: after everything is staged, before any program is in place. It prints the two files | A copy that fails ends the release there, with the live build untouched ("Before a migration" below) |
| Switches the hub behind its edge (`scripts/deploy/hub-systemd.sh --switch-only`) and leaves the service units alone. When the switch fails, the old hub keeps serving and the files go back | A failed release leaves the owner on the old version, not on nothing. The switch overlaps when it can ("The hub's switch" below). Only where no hub runs yet, or its edge is too old for the build, is the service installed or restarted |
| Leaves the Manager to start again on its new program once nothing is going on | A release that you start from the main conversation ends with "manager: still on ...". That is not a failure |
| Leaves the node service of the hub's machine alone: it sends no signal and restarts nothing, and beside a Hub that runs as `persona-hub` it does not replace the resident node's `personad` | The manager's rollout updates that computer first ("Computers that update themselves") |
| Stages the build of each named computer beside its running one (`personad.staged`: checksum and `version` run there). After the switch it goes in place and the resident is asked for a verified reload (`node-launchd.sh restart-verify`) | The script reads the version from the serving controller (the resident host) for up to 15 s and reports `pending_reload` while the host still finishes work it runs itself: headless conversations, built-in companions still in the host, starts and launcher switches (`reload.HostWork`). Terminal Agents and drivers in runners never hold it back and keep running through the activation |
| Reads back the commit that the hub answers with and the page it serves, then prints a line for the Manager and one for each machine (`controller current / 2 draining sessions`, from the update view's `release`) | A `pending_reload`, an outdated controller or a draining count is not a failure: the controller activates once its host's own work ends, and old runners finish their sessions there |
| Starts the runtime with two SQLite files under `PERSONA_HOME/db` | A configuration that still names a PostgreSQL database starts only when both files are there: this version cannot import one |

The clone keeps one release bundle under its common Git directory. `npm run build:release` checks both the bundle
digest and its inputs (web, schemas, specs, browser WASM, tools and build environment). A miss runs the full
`npm run build`. A clean `npm ci` stamps the lockfile hash so deployment leaves a matching install in place.
Worktrees share the bundle, browser WASM and incremental compiler data, each with its own installed dependencies.
Reuse refreshes the web deployment stamp for Hub selection unless `SOURCE_DATE_EPOCH` pins it.

### Rolling back

`scripts/deploy/deploy.sh rollback` puts back everything the last release on the hub replaced and switches the hub to it.
It builds nothing and needs no test run, because that build was live. `main` stays where it is, and the next release goes
on from there. The same command once more takes the newer build again. It refuses when the hub's programs were replaced by
another route since, for it would take that release back unseen. To go back further, revert on `main` and release that: a
commit with exactly the files of a build that passed the gate has its record already.

### Before a migration

The two copies are `db-backups/hub-before-<commit>-<time>.sqlite.zst` and `manager-before-...` in the hub's state root.
The staged build makes them with `backup sqlite`, which reads a database in use, checks the integrity and the foreign keys
of the copy and compresses it; 117 MB took 12 s. It takes the files from `database_dir` of `hub.json`, else from `db/`.
Nothing deletes the copies. `rollback` puts programs back and leaves the databases as they are, so what a migration
deleted comes back only from the copy: `zstd -d` gives the database, and it goes in place while the program that owns it
is stopped. That is the owner's decision.

## Changes that affect a running system

| If you change | Then remember |
| --- | --- |
| How a program starts, its flags, its service unit | Services installed earlier still start `personad` with the old arguments: keep them working |
| A migration | It runs when the new hub or manager first opens the database, under a lock, and `deploy.sh` copies both databases before that; an old build may run against the new schema during a rollback (`04`). A hub build with one switches strictly; one without overlaps, so the old and the new hub share the database for up to 120 s ("The hub's switch") |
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

**Rule.** During a local source switch or rollback, install a child Manager before the Hub starts it.
Replace an independent Manager's watched executable only after the serving slot admits that service
on a fresh connection. Verify the source epoch, Hub identity, current Manager version and join, local
inventory, schemas, API and web assets. Report remote machines still reconnecting separately.
While a service replaces itself, observe the Hub's Manager roster until the target joins. The source
inventory probe calls the Manager and can prolong the predecessor's drain, including on its first upgrade.
For an independent Manager with a resident Node, pin the serving generation and Manager connection
before enrolling the resident. Require a complete inventory for the current epoch and phase. Keep
the resident through withdrawal. If a watched file was replaced, observe both a fresh authenticated
Manager join and a changed resident connection after restoring it. A lost rejoin reply may be settled
by these observations. Release only to that pair and reconcile every retained attempt, including
late completions, by its original trace and session on either path. A clean EOF on a read-only
probe can be observed again within the original deadline. Reject a truncated reply.

**Rule.** Before a first upgrade, establish coverage separately for the installed Manager's automatic
starts and timers, owner requests, each remote tool producer, and completion and control traffic.
Require a demonstrated admission boundary or durable original-ID recovery through both outcomes.
The local tool inventory covers only that resident. The Hub's connection wait and a client operation
receipt cover only their respective requests.
Stage a compatible Hub first and keep the serving Manager and its packages until the authenticated
attached cohort is pinned. Verify the return image and exact target for each peer before uploads.
Use the Node-update relay, its issued ID and a fresh connection to verify promotion. An unindexed
return image needs the authenticated executable digest, build identity, accepted source tree and
exact platform role key. During withdrawal retain the relay until all original IDs settle and the
observed controllers return. A late machine never joins the approved cohort implicitly.
The publisher compares the scheduler projection and a read-only Manager snapshot before the watched
replacement, before withdrawal on rollback, and after rejoin before releasing held resident tools and
client operations on either path; post-release work executes live and is reconciled via resident tool
and client operation receipts. Preserve changed runs, assignments and queue claims for reconciliation.
Never clear them as part of an upgrade.
When the local resident still lacks `manager_drain_v1`, verify positive readiness (`update_busy=false`
from the authenticated `node-update/sessions` relay) before touching the Hub, remote peers or the local
node binary, and re-verify after remote peer staging. Stage the local node role separately and observe
only the passive Hub peer inventory within a bounded promotion window until the promoted local resident
authenticates with `manager_drain_v1` and a live control-socket generation before arming the 18-second
Manager cut. When the serving local resident already advertises `manager_drain_v1`, validate the stored
candidate node executable up front and defer replacing the installed local node executable until after
Manager handover settlement is durable, while the resident itself defers binary reload while an unsettled
Manager handover drain is active. Wrap read-only handover work observations (`observe_work`) in `observe()` and allow `/api/v1/assistant/tasks`
reads up to 4 seconds within the remaining transaction deadline so slow cold-start schedule projections and
transient HTTP errors recover within the existing deadline instead of aborting early at 1 second. During recovery of a pre-watch withdrawal where the Manager executable
and live service remained untouched, zero local receipts were recorded, and the local resident already
promoted to the verified candidate executable, recovery may re-pin the local drain to that promoted
resident so `OpenHandover` proves zero unresolved sealed ledger entries and all remote peers settle
cleanly before restoring the predecessor executable. During recovery of a prior `rollback_blocked`
withdrawal (`phase == "reverting"`), after granting release and draining live retries for a bounded grace
window, never-dispatched abandoned `held` receipts (with zero `uncertain` receipts) may settle and retire;
if a legacy local resident still refuses settlement solely on abandoned `held` receipts, post-settlement
recovery may cycle the verified candidate and predecessor node executables after verifying `update_busy=false`
so the resident clears its wedged drain via normal self-exec without restarting the node service.
**Reject** authorizing a cut from a quiet interval, a PID, a local drain alone, or a successful rejoin
command. Missing coverage keeps publication on hold. Reject replay of an uncertain write, probing
inventory before the target joins, accepting a stale join, rolling back healthy core components for a
delayed remote, raising the Manager-cut deadline, polling the draining local Node directly, staging a
legacy promotion while `update_busy` is true or unknown, replacing a `manager_drain_v1`-capable local
resident's executable before Manager settlement, re-binding a recovery drain after `watch_armed`,
`manager_watch`, any Manager replacement, or non-empty receipts, forcing idle, cutting an active
headless turn, or diffing post-release live Manager work against the pre-watch snapshot after opening
admission.
See [source switch tests](../scripts/test/test_source.py).

The edge starts the new hub next to the one serving and lets it check itself (its configuration, its database) before
anything changes. Its standby then says whether it would apply a migration to the hub's database: it overlaps only when
the migrations it carries are exactly the ones the database recorded (`server/internal/hub/overlap`); any difference,
an error while telling or a way back after a failed update is the strict order.

| Order | What happens | What a client sees |
| --- | --- | --- |
| Overlapped (no schema change) | New connections are held for the second or two the handover takes; the old hub gives up what only one hub may hold (the database writer's lock, the machines, the manager, the WebSockets and the bus) the way a planned stop does and says drained; the new hub is activated and gets every new connection; the old one finishes the HTTP requests it already had, for up to 120 s, then exits (the edge kills it a little after that) | A long download or streamed answer started before the switch ends whole; new requests reach the new build at once; WebSockets reconnect to it |
| Strict (a migration, or unknown) | New connections are held; the old hub stops whole (its requests in flight get the stop's 2 s), then the new one migrates the database and starts | As before: in-flight requests may be cut, nothing new is refused |

`python3 scripts/test/hub_overlap_e2e.py` runs both on this machine in a throwaway home (real edge, real slots, a
15 s download across the switch) and prints a JSON summary line.

A successful full deployment passes the commit and program digests to the local or remote lock holder.
It verifies the installed programs, backs them up as `releases/hub/hub-<commit>` (`personad` as the node of that machine
has it then) and retires old releases there (`scripts/deploy/release_gc.py`). A release is a folder whose name carries the commit or the time of a build, made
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

Whatever switched the hub (its own update, a release, a rollback), the manager sees the hub's new build and, with node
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
reports what that node needs. If something is wrong, say so first and run `scripts/deploy/deploy.sh rollback` rather than
patching forward on a live system.

## What you never do

- Read or edit the owner's live files (`~/.persona/hub.json`, `manager.json`, `secret.key`, service files) to "check
  something". Use the test profile and a throw-away home.
- Restart, stop or signal a running service outside a deploy the owner asked for.
- Put a machine name, address, token or account into the repository, a log or a commit message. The privacy scan
  blocks the commit.

## Backups

The offline drill `scripts/test/backup_restore_drill.py --execute --binary /path/to/personad` uses an isolated
SQLite fixture and compares database rows and runtime files after restore. Running `personad backup create`
directly makes WAL snapshots with `VACUUM INTO` and zstd compression. Default backup retention affects only
verified SQLite bundles in `backups/sqlite`.
