#!/bin/bash
# The one way to release: build this checkout's commit, make it main on origin and here, and put it live on the hub and on
# every machine of the config (AGENTS/operations/config.md). Without a config the hub is this computer. A computer that is
# not named takes the hub's build by itself, and so does the resident node of the hub's own machine.
# One release runs the same plan as the hub's own update (server/internal/hub/releaseplan): stage every artifact (each
# machine's build checked where it will run, the hub's programs, node packages and web client), switch the hub, swap the
# controller of every named node, then report each machine. The hub and its manager go over while they run. Nothing here
# signals, stops or restarts the node service of the hub's machine.
#   ./scripts/deploy/deploy.sh                 # all machines
#   ./scripts/deploy/deploy.sh <hub machine>   # only the hub
#   ./scripts/deploy/deploy.sh <machine id>    # only one machine (node binary; the hub restarts its connection)
#   ./scripts/deploy/deploy.sh web             # only the web client (web/): no switch
#   ./scripts/deploy/deploy.sh rollback        # what the last release on the hub replaced goes back; nothing is built
# Only committed code that passed scripts/test/release-gate.sh is released, and only when it contains local main, origin's
# main and the build the hub runs: no release takes another one back. A rollback asks for none of this. To go back
# further, revert on main: files that passed the gate once keep its record.
# Who may open the hub's admin UI: --admin-access <loopback|lan|cidrs|any> [--admin-cidrs a,b] (or
# PERSONA_ADMIN_ACCESS / PERSONA_ADMIN_CIDRS) sets it on the hub; without them a hub that never had one chosen asks on
# a terminal, else keeps the default (lan) and says so.
set -euo pipefail
cd "$(dirname "$0")/../.."
ROLLBACK=
[ "$*" != rollback ] || ROLLBACK=1
# The build reads the working files, so they have to be the ones the gate passed on.
if [ -z "$ROLLBACK" ]; then
  TREE=$(sh scripts/test/gate_record.sh tree) && sh scripts/test/gate_record.sh check HEAD || exit 2
fi
# All callers, including remote build computers, serialize against the hub's lock.
if [ "${PERSONA_OPERATION_DEPLOY_LOCKED:-}" != 1 ]; then
  exec python3 scripts/deploy/operation_lock.py -- bash "$PWD/scripts/deploy/deploy.sh" "$@"
fi
# Normalize caller overrides before reading deployment options; never print their values.
eval "$(python3 scripts/persona_identity.py --env)"
# shellcheck source=scripts/deploy/admin-access.sh
source "$PWD/scripts/deploy/admin-access.sh"
INSTALL_LANG=$(install_language)
ADMIN_ACCESS="${PERSONA_ADMIN_ACCESS:-}"
ADMIN_CIDRS="${PERSONA_ADMIN_CIDRS:-}"
ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --admin-access)
      [ $# -ge 2 ] || { echo "--admin-access needs a value" >&2; exit 2; }
      ADMIN_ACCESS="$2"; shift ;;
    --admin-access=*) ADMIN_ACCESS="${1#*=}" ;;
    --admin-cidrs)
      [ $# -ge 2 ] || { echo "--admin-cidrs needs a value" >&2; exit 2; }
      ADMIN_CIDRS="$2"; shift ;;
    --admin-cidrs=*) ADMIN_CIDRS="${1#*=}" ;;
    *) ARGS+=("$1") ;;
  esac
  shift
done
if [ -n "$ADMIN_ACCESS" ] && ! admin_access_valid "$ADMIN_ACCESS" "$ADMIN_CIDRS"; then
  echo "--admin-access must be loopback, lan, cidrs (with --admin-cidrs a,b) or any" >&2
  exit 2
fi
set -- ${ARGS[@]+"${ARGS[@]}"}
_env=$(python3 scripts/persona_config.py env) || exit $?
eval "$_env"; unset _env
cd server
COMMIT=$(git rev-parse HEAD)
# The build number is the build time (UTC), so an older release never replaces it and the next release does.
BUILD="$(date -u +%Y%m%d%H%M)"
# The nearest vX.Y.Z tag names it, a lightweight one too (a GitHub release's tag is one; plain `git describe` counts
# annotated tags only, so builds after v0.4.0 read v0.3.1-…, #7201); non-release tags never do.
VERSION="$(git describe --tags --match 'v[0-9]*' --always 2>/dev/null || echo dev)-$BUILD"
TARGETS=("$@")
[ ${#TARGETS[@]} -eq 0 ] && read -ra TARGETS <<< "$PERSONA_MACHINES"
HUB="$PERSONA_HUB_MACHINE"
# The other machines (NODES) are staged before the hub switches and swapped after it: a new hub serves older nodes (their
# protocol and capabilities decide what it asks of them), and each node reconnects to it as its controller activates.
NODES=()
HUB_TOO= # the hub's programs and node packages
WEB=     # its web client
case "${TARGETS[*]}" in
  web) WEB=1 ;;
  rollback) ;;
  *) for t in "${TARGETS[@]}"; do
      [[ " $PERSONA_MACHINES " == *" $t "* ]] || { echo "deploy: $t is no machine of the config, nor web or rollback" >&2; exit 2; }
      if [ "$t" = "$HUB" ]; then HUB_TOO=1 WEB=1; else NODES+=("$t"); fi
    done ;;
esac
if [ -z "$ROLLBACK$WEB" ] && [ ${#NODES[@]} -eq 0 ]; then
  echo "deploy: no target: name machines of the config or web, or give rollback alone" >&2
  exit 2
fi

# field <machine id> <name>: a field of a machine in the config (ssh host, os, arch, hostnames, via).
field() { python3 ../scripts/persona_config.py machine "$1" "$2"; }
state_root() { python3 ../scripts/persona_identity.py --service "$1" --prepare; }
state_prefix() { python3 ../scripts/persona_identity.py --service "$1" --prepare --prefix -; }
remote_state() {
  local host=$1 command=$2 role=$3
  ssh -o ConnectTimeout=10 "$host" "$(state_prefix "$role")
$command"
}

# is_here <machine id>: the config lists this computer's host name for it. Only non-empty names count (#1725): a
# machine without hostnames is remote, and an empty `hostname -s` or scutil (none on Linux) matches nothing.
is_here() {
  local here name
  here=" $(field "$1" hostnames) "
  [[ "$here" == *[![:space:]]* ]] || return 1
  for name in "$(hostname -s 2>/dev/null)" "$(scutil --get LocalHostName 2>/dev/null)"; do
    [ -n "$name" ] && [[ "$here" == *" $name "* ]] && return 0
  done
  return 1
}

# on_hub <command>: command in bash on the hub's machine, which is this one or is reached over ssh; stdin goes along.
# HUB_STATE gives it the hub's state root and service names, as that machine's own services say them.
HUB_HERE=
! is_here "$HUB" || HUB_HERE=1
HUB_STATE=
on_hub() {
  if [ -n "$HUB_HERE" ]; then bash -c "$HUB_STATE$1"
  else ssh -o ConnectTimeout=10 "$PERSONA_HUB_SSH" "bash -c $(python3 -c 'import shlex, sys; print(shlex.quote(sys.argv[1]))' "$HUB_STATE$1")"; fi
}
HUB_STATE="$(on_hub 'python3 - --shell --service hub --prepare' < ../scripts/persona_identity.py)
"

# hub_commit: the commit the hub that answers was built from ("" from a build that does not say).
hub_commit() { on_hub 'python3 - "$PERSONA_HOME/hub.json" commit' < ../scripts/deploy/release_report.py 2>/dev/null; }

# EDGE: what the hub's edge says it runs now, "" when no edge answers there. HUB_PROGRAM: the program that serves,
# persona-hub or personad, "" while none does.
EDGE=$(on_hub 'for p in persona-hub personad; do "$PERSONA_HOME/bin/$p" hub switch --status 2>/dev/null && break; done' | grep '^edge ' || true)
HUB_PROGRAM=$(sed -n 's|.*/\([^/)]*\))$|\1|p' <<< "$EDGE")
HUB_PROGRAM=${HUB_PROGRAM%.prev}

# contains <commit> <what it is>: this release holds it, else it ends here.
contains() {
  git merge-base --is-ancestor "$1" HEAD 2>/dev/null && return 0
  echo "deploy: this checkout does not contain $2. Rebase onto it, run scripts/test/release-gate.sh on the result and deploy again" >&2
  exit 2
}
if [ -z "$ROLLBACK" ]; then
  contains refs/heads/main "local refs/heads/main"
  if git remote get-url origin >/dev/null 2>&1; then
    git fetch --quiet origin main
    contains FETCH_HEAD "origin's main ($(git rev-parse --short FETCH_HEAD))"
  fi
  live=$(hub_commit) || [ -z "$HUB_PROGRAM" ] || { echo "deploy: the hub does not say which build it runs" >&2; exit 1; }
  [ -z "$live" ] || contains "${live%-dirty}" "the build the hub runs ($live)"
fi

# The release build checks its inputs and reuses only a verified bundle of this clone.
build_web() {
  local log status
  log=$(mktemp)
  (cd ../web && npm run build:release) >"$log" 2>&1 || {
    status=$?
    cat "$log" >&2
    rm -f "$log"
    echo "web: build failed (output above); nothing was deployed" >&2
    return "$status"
  }
  tail -1 "$log"
  rm -f "$log"
}

# build <os-arch> <program>...: bin/<program>-<os-arch> of each. One go command shares their work and links them in parallel.
build() {
  local plat=$1 name
  shift
  if [ "$plat" = "$hub_plat" ]; then set -- "$@" persona-hub persona-manager; fi
  mkdir -p "bin/$plat"
  GOOS=${plat%-*} GOARCH=${plat#*-} CGO_ENABLED=0 go build -p "$GOMAXPROCS" -tags "$TAGS" -trimpath -ldflags "$LDFLAGS" -o "bin/$plat/" "${@/#/./cmd/}"
  for name in "$@"; do mv -f "bin/$plat/$name" "bin/$name-$plat"; done
  rmdir "bin/$plat"
}
# Each worker owns disjoint output directories. A failed worker stops its own queue.
build_platforms() {
  local i plat
  for ((i=$1; i<${#PLATFORMS[@]}; i+=workers)); do
    plat=${PLATFORMS[i]}
    build "$plat" personad persona-node persona-link
  done
}

# Divide the available Go parallelism between the two platform workers and the web build (WASM and esbuild).
# Wait for every child even on failure so no build outlives the publish lock.
build_all() {
  local budget workers=2 i pid status=0 jobs=()
  if [ -z "$HUB_TOO" ] && [ ${#NODES[@]} -eq 0 ]; then build_web; return; fi
  budget=${GOMAXPROCS:-$(python3 ../scripts/test/machine_limits.py go-p)}
  if [ "$budget" -lt 2 ]; then workers=1; fi
  if [ -n "$WEB" ]; then
    if [ "$budget" -gt 2 ]; then
      GOMAXPROCS=$((budget / 3)) build_web &
      jobs+=("$!")
      budget=$((budget - budget / 3))
    else
      build_web
    fi
  fi
  for ((i=0; i<workers; i++)); do
    GOMAXPROCS=$((budget / workers)) build_platforms "$i" &
    jobs+=("$!")
  done
  for pid in "${jobs[@]}"; do
    wait "$pid" || status=$?
  done
  return "$status"
}

# adhoc_identifiers <dir>: the darwin builds in dir, signed ad hoc again under their program's identifier
# (com.shannon0321.jarvis.personad, com.shannon0321.jarvis.persona-node, ...) in place of the a.out Go's linker always writes. Only the name
# changes: an ad-hoc signature's designated requirement stays the build's cdhash, so keeping macOS privacy permissions
# across updates takes a certificate on the node's Mac (AGENTS/operations/mac-node-signing.md). Only on a Mac, which has
# codesign; builds made elsewhere keep a.out.
adhoc_identifiers() {
  local f prog
  [ "$(uname -s)" = Darwin ] && command -v codesign >/dev/null 2>&1 || return 0
  for f in "$1"/*-darwin-amd64 "$1"/*-darwin-arm64; do
    [ -f "$f" ] || continue
    prog=${f##*/}
    prog=${prog%-darwin-*}
    codesign --force --sign - --identifier "com.shannon0321.jarvis.$prog" "$f" 2>/dev/null ||
      echo "note: $f keeps the Go linker's ad-hoc identifier a.out (codesign failed)" >&2
  done
}

# machine_platform <machine id>: the os-arch of the binary that machine runs ("<os>-<arch>", bin/personad-<os>-<arch>).
# `os` and `arch` in the config win; whatever it leaves out is asked of the machine itself (`uname -s` / `uname -m`,
# normalized below), so an Intel Mac is not handed an Apple-silicon build and an ARM Linux
# box not an amd64 one. A platform there is no build for is an error, never a silent install (#3103).
# Returns 3 when the machine could not be asked at all (asleep, no route): that is an unreachable machine, which is a
# normal deploy (`unreachable, skipped`), not a platform the hub has no build for. 1 is a platform it cannot run.
machine_platform() {
  local id=$1 host via vh os arch said answered said_os said_arch
  os=$(field "$id" os)
  arch=$(field "$id" arch)
  if [ -z "$os" ] || [ -z "$arch" ]; then
    host=$(field "$id" ssh); host=${host:-$id}
    via=$(field "$id" via)
    if is_here "$id"; then
      said=$(uname -s 2>/dev/null; uname -m 2>/dev/null) || said=
      answered=1
    elif [ -n "$via" ]; then
      vh=$(field "$via" ssh); vh=${vh:-$via}
      if said=$(ssh -o ConnectTimeout=10 "$vh" "ssh -o BatchMode=yes -o ConnectTimeout=15 $host 'uname -s; uname -m'" 2>/dev/null); then answered=1; else said=; fi
    else
      if said=$(ssh -o ConnectTimeout=10 "$host" 'uname -s; uname -m' 2>/dev/null); then answered=1; else said=; fi
    fi
    # The last two lines of the answer: a login shell that prints a banner first does not hide them.
    said_arch=${said##*$'\n'}
    said_os=${said%$'\n'*}
    said_os=${said_os##*$'\n'}
    case "$said_os" in
      Linux) said_os=linux ;;
      Darwin) said_os=darwin ;;
      *) said_os= ;;
    esac
    case "$said_arch" in
      x86_64 | amd64) said_arch=amd64 ;;
      arm64 | aarch64) said_arch=arm64 ;;
      *) said_arch= ;;
    esac
    os=${os:-${said_os:-}}
    arch=${arch:-${said_arch:-}}
  fi
  if [ -z "$os" ] || [ -z "$arch" ]; then
    if [ -z "$answered" ]; then
      echo "$id: could not reach it to ask its os and arch; write os / arch for it in the config (machines[])" >&2
      return 3
    fi
    echo "$id: could not tell its os and arch; write os / arch for it in the config (machines[])" >&2
    return 1
  fi
  case "$os-$arch" in
    linux-amd64 | linux-arm64 | darwin-amd64 | darwin-arm64) printf '%s-%s\n' "$os" "$arch" ;;
    *)
      echo "$id: no personad build for $os/$arch (linux or darwin; amd64 or arm64)" >&2
      return 1 ;;
  esac
}

# sha256_of <file>
sha256_of() {
  local digest
  if command -v sha256sum >/dev/null 2>&1; then digest=$(sha256sum < "$1"); else digest=$(shasum -a 256 < "$1"); fi || return 1
  printf '%s\n' "${digest%% *}"
}

# take_command <sha256> <path> [check]: the shell that takes a build on stdin into $PERSONA_HOME/<path>.
# A connection that drops ends stdin early without an error there, so the build goes to a file of its own and takes the
# path only once its bytes are the ones sent (and "$stage" passes check, a command).
take_command() {
  printf '%s' 'digest='"$1"' && target="$PERSONA_HOME/'"$2"'" && mkdir -p "${target%/*}" &&
      stage=$(mktemp "$target.new.XXXXXX") &&
      trap '\''rm -f "$stage"'\'' EXIT &&
      cat > "$stage" &&
      if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum < "$stage"); else actual=$(shasum -a 256 < "$stage"); fi &&
      if [ "${actual%% *}" != "$digest" ]; then echo "staged executable checksum mismatch" >&2; exit 1; fi &&
      chmod 755 "$stage" &&
      '"${3:-:}"' &&
      { [ ! -L "$target" ] || rm -f "$target"; } &&
      mv "$stage" "$target"'
}

# run_command <sha256> <path> [node OS] checks the staged program before publishing it.
run_command() {
  local check='"$stage" version >/dev/null'
  if [ "${3:-}" = darwin ]; then
    check+=' && "$stage" node sign-install "$PERSONA_HOME/bin/personad"'
  fi
  take_command "$1" "$2" "$check"
}

# on_node <machine-id> <command>: command in the node's state root on that machine, over ssh (through its via machine
# when it has one); stdin goes along.
on_node() {
  local id=$1 command=$2 host via vh quoted
  host=$(field "$id" ssh); host=${host:-$id}
  via=$(field "$id" via)
  if [ -n "$via" ]; then
    vh=$(field "$via" ssh); vh=${vh:-$via}
    quoted=$(python3 -c 'import shlex,sys; print(shlex.quote(sys.argv[1]))' "$(state_prefix node)
$command")
    ssh -o ConnectTimeout=10 "$vh" "ssh -o BatchMode=yes -o ConnectTimeout=15 $host $quoted"
  else
    remote_state "$host" "$command" node
  fi
}

# stage_node <machine-id> <binary>: the plan's first step on a node: its build beside the running one as
# personad.staged, checked where it will run, nothing in place yet. Every node is staged before the hub switches.
# Returns 3, as machine_platform does, when ssh did not reach it.
stage_node() {
  local id=$1 bin=$2 root out plat digest status=0
  case "$bin" in
    */personad) plat=${bin%/*}; plat=${plat##*/} ;;
    *) plat=${bin##*/}; plat=${plat#personad-} ;;
  esac
  digest=$(sha256_of "$bin") || return 1
  if is_here "$id"; then
    root=$(state_root node) || return 1
    mkdir -p "$root/bin" && cp "$bin" "$root/bin/personad.staged" || return 1
    if [ "$(sha256_of "$root/bin/personad.staged")" != "$digest" ]; then
      rm -f "$root/bin/personad.staged"
      echo "$id: staged executable checksum mismatch" >&2
      return 1
    fi
    if ! out=$(PERSONA_HOME="$root" "$root/bin/personad.staged" version 2>&1); then
      rm -f "$root/bin/personad.staged"
      echo "$id: the $plat build does not run there: $out" >&2
      return 1
    fi
    if [[ "$plat" = darwin-* ]]; then
      PERSONA_HOME="$root" "$root/bin/personad.staged" node sign-install "$root/bin/personad" || {
        rm -f "$root/bin/personad.staged"
        return 1
      }
    fi
  else
    out=$(on_node "$id" "$(run_command "$digest" bin/personad.staged "${plat%%-*}")" < "$bin" 2>&1) || status=$?
    [ "$status" != 255 ] || return 3 # ssh's own failure, the way through another machine included
    if [ "$status" != 0 ]; then
      echo "$id: the $plat build is not installed or does not run there: $out" >&2
      return 1
    fi
  fi
}

# activate_node <machine-id>: the plan's swap on a node: the staged build goes in place (the running one kept as
# personad.node-prev) and the resident is asked to activate it (restart-verify: its controller does as soon as the work
# its host runs itself ends; terminal Agents keep running, and the node service starts the new runner generation by
# itself). A node reached through another machine gets the file only, as before. The outcome goes to REPORT.
activate_node() {
  local id=$1 out= keep='{ [ ! -f "$PERSONA_HOME/bin/personad" ] || cp -p "$PERSONA_HOME/bin/personad" "$PERSONA_HOME/bin/personad.node-prev"; } &&
      mv "$PERSONA_HOME/bin/personad.staged" "$PERSONA_HOME/bin/personad" && persona_alias_binaries "$PERSONA_HOME/bin"'
  if is_here "$id"; then
    local root
    root=$(state_root node) || return 1
    { [ ! -f "$root/bin/personad" ] || cp -p "$root/bin/personad" "$root/bin/personad.node-prev"; } &&
      mv "$root/bin/personad.staged" "$root/bin/personad" &&
      python3 ../scripts/persona_identity.py --alias-binaries "$root/bin" || return 1
    out=$(PERSONA_HOME="$root" restart_resident) || return 1
  else
    if ! out=$(on_node "$id" "$keep" 2>&1); then
      echo "$id: the staged build did not go in place: $out" >&2
      return 1
    fi
    out=
    if [ -z "$(field "$id" via)" ]; then
      local host
      host=$(field "$id" ssh); host=${host:-$id}
      out=$(python3 ../scripts/persona_identity.py --service node --prefix ../scripts/deploy/node-launchd.sh |
        ssh "$host" 'bash -s restart-verify') || return 1
    fi
  fi
  [ -z "$out" ] || printf '%s\n' "$out" | sed "s/^/$id: /"
  REPORT+=("$id: $(controller_line "$out")")
}

# controller_line <restart-verify output>: what it says of the node's controller, for the report.
controller_line() {
  case "$1" in
    *"resident node activated"*) echo "controller current" ;;
    *pending_reload*) echo "controller pending: it activates once the work its host runs itself ends" ;;
    "") echo "build in place (no resident asked)" ;;
    *) echo "${1%%$'\n'*}" ;;
  esac
}

# hub_release_report <seconds>: what the hub says after the switch: its manager, which starts again on the new build once
# nothing is going on, and every machine ("<name>: controller current / 0 draining sessions", the update view's release
# field). It waits up to 90 s for the manager and up to the seconds given for the controllers. It is a reading: a hub that
# is older or does not answer says nothing.
hub_release_report() {
  on_hub 'python3 - "$PERSONA_HOME/hub.json" report 90 '"$1" < ../scripts/deploy/release_report.py 2>/dev/null | sed 's/^/  hub: /' || true
}

# herdr on a machine that has none (scripts/deploy/ensure-herdr.sh; PERSONA_SKIP_HERDR=1 skips it): a first install should
# leave a machine whose Agents show up. Never fails the deploy.
ensure_herdr() { # machine-id
  local id=$1 host via vh
  [ "${PERSONA_SKIP_HERDR:-}" = 1 ] && return 0
  host=$(field "$id" ssh); host=${host:-$id}
  via=$(field "$id" via)
  if is_here "$id"; then
    sh ../scripts/deploy/ensure-herdr.sh
  elif [ -n "$via" ]; then
    vh=$(field "$via" ssh); vh=${vh:-$via}
    ssh -o ConnectTimeout=10 "$vh" "ssh -o BatchMode=yes -o ConnectTimeout=15 $host 'sh -s'" < ../scripts/deploy/ensure-herdr.sh
  else
    ssh -o ConnectTimeout=10 "$host" 'sh -s' < ../scripts/deploy/ensure-herdr.sh
  fi 2>&1 | sed "s/^/$id: /" || true
}

# Ask the resident to activate the staged build and confirm the controller serves it: it waits only for the work it
# runs itself (reload.HostWork), so terminal Agents keep running; pending_reload names the controller still serving.
restart_resident() { ../scripts/deploy/node-launchd.sh restart-verify "$@"; }

# The admin UI's scope on the hub, set by its staged program: the hub that switches to it right after reads the choice.
# It is what was given, else a question when it was never chosen and there is a terminal, else the default and one line.
hub_admin_access() {
  local current out cmd='"$PERSONA_HOME/releases/hub/next/bin/persona-hub" hub admin access'
  if [ -n "${LOCAL_SOURCE:-}" ]; then cmd='"$PERSONA_HOME/bin/'"$HUB_PROGRAM"'" hub admin access'; fi
  if [ -z "$ADMIN_ACCESS" ]; then
    current=$(on_hub "$cmd --get" 2>/dev/null || true)
    [ -n "$current" ] && return 0
    ask_admin_access || { admin_access_reminder; return 0; }
  fi
  # Both were checked against fixed shapes (admin_access_valid) before they get into a command line.
  if [ "$ADMIN_ACCESS" = cidrs ]; then cmd="$cmd cidrs --cidrs '$ADMIN_CIDRS'"; else cmd="$cmd '$ADMIN_ACCESS'"; fi
  if out=$(on_hub "$cmd" 2>/dev/null); then
    echo "hub: ${out%%$'\n'*}"
  else
    echo "hub: could not set the admin UI's scope (persona-hub admin access on the hub machine)" >&2
  fi
}

# stage_hub: this build as releases/hub/next/bin of the hub's state root, laid out as the installed bin/. Every file has
# the bytes that were sent, and the programs that machine runs start there. Nothing installed changes yet.
stage_hub() {
  local plat name digest
  # What Redeploy gives a machine (devices/deploy.go) and a switch to Persona Link sends (devices/connector_package.go).
  # The version file beside each says which build it is: the hub offers no package of another version than its own.
  for plat in "${PLATFORMS[@]}"; do
    for name in personad persona-node persona-link; do
      digest=$(sha256_of "bin/$name-$plat") || return 1
      on_hub "$(take_command "$digest" "releases/hub/next/bin/nodes/$name-$plat") && echo '$VERSION' > \"\$target.version\"" \
        < "bin/$name-$plat" || return 1
    done
  done
  for name in "${PROGRAMS[@]}"; do
    digest=$(sha256_of "bin/$name-$hub_plat") || return 1
    on_hub "$(run_command "$digest" "releases/hub/next/bin/$name")" < "bin/$name-$hub_plat" || return 1
  done
  on_hub 'cat > "$PERSONA_HOME/releases/hub/next/bin/deployed-commits.txt"' < bin/deployed-commits.txt
}

# stage_web: the web client as releases/hub/next/web, with the assets that open pages of the builds before still load.
stage_web() {
  # macOS tar packs each file's extended attributes (build output carries com.apple.provenance), useless on the hub:
  # COPYFILE_DISABLE stops the ._<name> AppleDouble entries GNU tar unpacks as files, --no-xattrs the LIBARCHIVE.xattr
  # pax headers GNU tar drops with a warning per file. GNU tar takes --no-xattrs too.
  COPYFILE_DISABLE=1 tar --no-xattrs -czf - -C ../scripts/deploy publish_web.py -C "$(cd ../web && pwd)" dist | on_hub 'set -eu
upload=$(mktemp -d "$PERSONA_HOME/.web-upload.XXXXXX")
trap '\''rm -rf "$upload"'\'' EXIT
tar -xzf - -C "$upload"
mkdir -p "$PERSONA_HOME/releases/hub/next"
python3 "$upload/publish_web.py" "$PERSONA_HOME/web" "$upload/dist" --stage "$PERSONA_HOME/releases/hub/next/web"'
}

# snapshot_databases: a checked and compressed copy of the Hub's and the Manager's database, read while they are in use by
# the staged program (personad backup sqlite), as db-backups/<part>-before-<commit>-<time>.sqlite.zst of the state root.
snapshot_databases() {
  local files
  files=$(on_hub 'python3 - "$PERSONA_HOME/hub.json" databases' < ../scripts/deploy/release_report.py) || return 1
  on_hub 'set -eu
stamp=$(date -u +%Y%m%dT%H%M%SZ)
while read -r part file; do
  [ -n "'"$live"'" ] || [ -e "$file" ] || continue # nothing is live: a first install has no database yet
  copy="$PERSONA_HOME/db-backups/$part-before-'"${COMMIT:0:10}"'-$stamp.sqlite.zst"
  "$PERSONA_HOME/releases/hub/next/bin/persona-hub" backup sqlite --part "$part" --source "$file" --output "$copy" < /dev/null
  echo "$part database before the migration: $copy"
done' <<< "$files"
}

# exchange: the files of releases/hub/next/bin go in place in bin/, and the ones they replace are left there instead, so
# the same exchange takes them back. Each goes in place by a rename: a program that runs keeps the file it has, and the
# manager sees another one and starts again on it.
exchange() {
  on_hub 'set -eu
cd "$PERSONA_HOME/releases/hub/next/bin"
mkdir -p "$PERSONA_HOME/bin/nodes"
files=$(find . -type f ! -name "*.replaced" | sed "s|^\./||")
for f in $files; do
  rm -f "$f.replaced"
  [ ! -e "$PERSONA_HOME/bin/$f" ] || ln -L "$PERSONA_HOME/bin/$f" "$f.replaced"
done
for f in $files; do
  [ ! -L "$PERSONA_HOME/bin/$f" ] || rm -f "$PERSONA_HOME/bin/$f"
  mv -f "$f" "$PERSONA_HOME/bin/$f"
  [ ! -e "$f.replaced" ] || mv -f "$f.replaced" "$f"
done'
}

# Full verification can fail after a fast pass, including during staging.
eligible() { (cd .. && sh scripts/test/gate_record.sh check "$COMMIT"); }

# switch_hub: the hub goes over to the program in place. Its edge switches one that serves, and nothing restarts
# (hub-systemd.sh). It starts one that kept failing by itself. Without an edge that can do either, the service is started.
switch_hub() {
  local status=0
  [ -n "$ROLLBACK" ] || eligible || return 1
  if [ -n "$HUB_PROGRAM" ]; then
    on_hub 'cd "$PERSONA_HOME" && rm -f "bin/'"$HUB_PROGRAM"'.prev" && ln "releases/hub/next/bin/'"$HUB_PROGRAM"'" "bin/'"$HUB_PROGRAM"'.prev"' || return 1
    on_hub "PERSONA_HUB_NO_PUT_BACK=1 bash -s -- --switch-only $HUB_PROGRAM" < ../scripts/deploy/hub-systemd.sh || status=$?
    [ "$status" = 3 ] || return "$status"
  elif [ -n "$EDGE" ]; then
    echo "hub: nothing is serving; its edge starts the program in place"
    return 0
  fi
  on_hub 'bash -s' < ../scripts/deploy/hub-systemd.sh
}

# Keep the source receipt with the programs it describes in both directions.
exchange_source() {
  on_hub 'set -eu
cd "$PERSONA_HOME/releases/hub"
if [ -f source-state.json ]; then
  python3 -c "import json,sys; sys.exit(bool(json.load(open(\"source-state.json\")).get(\"pending\")))"
  test ! -e next/source-state.json
  mv source-state.json next/source-state.json
elif [ -f next/source-state.json ]; then
  mv next/source-state.json source-state.json
fi'
}

# go_live: what is staged takes the place of what is installed: the programs, which the hub switches to, then the web
# client. When the hub does not take them, all is as before. What was replaced stays as releases/hub/previous, with the
# version that replaced it.
go_live() {
  local folder
  exchange_source || return 1
  if on_hub '[ -d "$PERSONA_HOME/releases/hub/next/bin" ]'; then
    exchange || { echo "deploy: the programs did not all go in place; the hub was not switched, and releases/hub/next has the rest" >&2; return 1; }
    for folder in bin bin/nodes; do # the names from before the product was renamed; without one nothing new breaks
      on_hub 'python3 - --alias-binaries "$PERSONA_HOME/'"$folder"'"' < ../scripts/persona_identity.py || true
    done
    if ! switch_hub; then
      exchange && exchange_source && echo "deploy: the hub did not take the build; the one before is back in place" >&2
      return 1
    fi
  fi
  on_hub 'python3 - "$PERSONA_HOME/web" "$PERSONA_HOME/releases/hub/next/web" --switch' < ../scripts/deploy/publish_web.py || return 1
  on_hub 'cd "$PERSONA_HOME/releases/hub" && { "$PERSONA_HOME/bin/persona-hub" version > next/replaced-by 2>/dev/null || true; } && rm -rf previous && mv next previous'
}

# verify_live [commit]: the hub answers with that commit, and serves the web client in place.
verify_live() {
  local live= end=$((SECONDS + 60))
  if [ -n "${1:-}" ]; then
    until live=$(hub_commit) && [ "$live" = "$1" ]; do
      if [ "$SECONDS" -ge "$end" ]; then
        echo "deploy: the hub answers with ${live:-no build}, not $1" >&2
        return 1
      fi
      sleep 1
    done
    echo "live: $live"
  fi
  on_hub 'page="$PERSONA_HOME/web/index.html"; [ ! -f "$page" ] || python3 - "$PERSONA_HOME/hub.json" web "$page"' < ../scripts/deploy/release_report.py
}

# land: this commit becomes main on origin, then here, before anything goes live: what runs is always on main.
land() {
  local checkout
  if git remote get-url origin >/dev/null 2>&1; then git push origin "$COMMIT:refs/heads/main"; fi
  checkout=$(git worktree list --porcelain | awk '/^worktree /{at = substr($0, 10)} $0 == "branch refs/heads/main"{print at}')
  if [ -n "$checkout" ]; then git -C "$checkout" merge --quiet --ff-only "$COMMIT"; else git branch --quiet --force main "$COMMIT"; fi
  echo "main: $COMMIT"
}

# The local edge and the source CLI share a transaction and publication lock.
# Remote staging and first service installation still need their transports.
LOCAL_SOURCE=
SOURCE_PUBLISH=
if [ -n "$HUB_HERE" ] && [ -n "$WEB$ROLLBACK" ] && on_hub '[ -S "$PERSONA_HOME/run/hub-edge.sock" ] || [ -f "$PERSONA_HOME/releases/hub/source-state.json" ]'; then
  LOCAL_SOURCE=1
  if [ -n "$ROLLBACK" ]; then
    if on_hub 'cd "$PERSONA_HOME/releases/hub" && test -f source-state.json &&
      python3 -c "import json,sys; s=json.load(open(\"source-state.json\")); sys.exit(not (s.get(\"previous\") or s.get(\"pending\")))"'; then
      exec python3 -I ../scripts/source.py revert
    fi
    # The edge predates source ownership. Its verified previous/ pair is still authoritative.
  elif [ -n "$HUB_TOO" ]; then
    SOURCE_PUBLISH=1
    PERSONA_UPDATE_URL="${PERSONA_UPDATE_URL:-${PERSONA_PUBLISH_URL:+$PERSONA_PUBLISH_URL/dl}}" python3 -I ../scripts/source.py prepare
  else
    python3 -I ../scripts/source.py prepare-web
  fi
  HUB_TOO=
  WEB=
fi

if [ -n "$ROLLBACK" ]; then
  if ! on_hub 'cd "$PERSONA_HOME/releases/hub/previous" && [ -n "$(find bin web -type f | head -n 1)" ]' 2>/dev/null; then
    echo "deploy: nothing to go back to: deploy.sh has replaced no build on this hub" >&2
    exit 2
  fi
  # Another release in between, by hand or the hub's own update, would be taken back unseen. A program that does not even
  # say its version has to go.
  since=$(on_hub 'now=$("$PERSONA_HOME/bin/persona-hub" version 2>/dev/null) || exit 0
[ "$now" = "$(cat "$PERSONA_HOME/releases/hub/previous/replaced-by")" ] || echo "$now"')
  if [ -n "$since" ]; then
    echo "deploy: the hub's programs are of $since, which deploy.sh did not put there; the build it kept is from before that. Revert on main and release that instead" >&2
    exit 2
  fi
  # The web client that goes back takes along the assets of the one it replaces, for the pages that are open. Going back
  # does not depend on that.
  on_hub 'cd "$PERSONA_HOME/releases/hub/previous" && [ -d web ] || exit 0
rm -rf web.stage && python3 - "$PERSONA_HOME/web" web --former --stage web.stage && rm -rf web && mv web.stage web' < ../scripts/deploy/publish_web.py ||
    echo "note: pages that are open now may have to reload" >&2
  on_hub 'cd "$PERSONA_HOME/releases/hub" && rm -rf next previous/web.stage && mv previous next'
  if ! go_live; then
    on_hub 'cd "$PERSONA_HOME/releases/hub" && mv next previous'
    exit 1
  fi
  COMMIT=
  if on_hub '[ -d "$PERSONA_HOME/releases/hub/previous/bin" ]'; then
    COMMIT=$(on_hub 'grep -v "^#" "$PERSONA_HOME/bin/deployed-commits.txt" | sed -n "1s/ .*//p"')
  fi
  verify_live "$COMMIT"
  hub_release_report 0
  echo "rolled back; the same command takes the build that was replaced once more"
  exit 0
fi

# 1. Build everything, before main or any machine changes.
# The update source built in: the config's publish.update_url, else publish.site_url's dl/ (scripts/persona_config.py
# update_url); none without either. hub.json's update.url replaces it at run time.
UPDATE_URL="${PERSONA_UPDATE_URL:-${PERSONA_PUBLISH_URL:+$PERSONA_PUBLISH_URL/dl}}"
# Without publish.update_url the hub carries the site's dl/, which may no longer take releases (#8108): say so once.
if [ -z "$(python3 ../scripts/persona_config.py get publish.update_url 2>/dev/null)" ]; then
  echo "note: publish.update_url is not set, so the hub's update source is ${UPDATE_URL:-none (it will not look for releases)}; publish.update_url in the config, or update.url in the hub's hub.json, sets another (docs/operations/hub-update.md \"Update source\")" >&2
fi
LDFLAGS="-s -w -X main.version=$VERSION -X main.channel=release -X main.build=$BUILD -X main.commit=$COMMIT${UPDATE_URL:+ -X main.updateURL=$UPDATE_URL}"
# Build tags (server/build-tags.txt): without the tailscale.com features persona never uses.
TAGS="$(cat build-tags.txt)"
# Build the Linux and macOS variants for the configured machines and for Redeploy.
PLATFORMS=(linux-amd64 linux-arm64 darwin-amd64 darwin-arm64)
# persona-node is the device's own program (cmd/persona-node): the hub keeps it beside personad, and "Redeploy" gives it
# to a machine whose node runs it (devices/deploy.go nodeBinary). The connector (cmd/persona-link) goes there too: a
# switch of an ssh computer to Persona Link sends it (devices/connector_package.go). Machines this script installs get
# personad.
# PROGRAMS: what goes into the hub's bin/ besides the node packages. Beside a hub that runs as persona-hub, personad is the
# program of the resident node alone (node-attach.sock is its socket), and the manager's rollout updates that node like any
# other computer's.
PROGRAMS=(persona-hub persona-manager)
if [ "$HUB_PROGRAM" != persona-hub ] || ! on_hub '[ -S "$PERSONA_HOME/node-attach.sock" ]'; then PROGRAMS+=(personad); fi
hub_plat=
if [ -n "$HUB_TOO" ]; then hub_plat=$(machine_platform "$HUB") || exit 2; fi
if [ -z "$LOCAL_SOURCE" ]; then build_all; fi
if [ -n "$HUB_TOO" ]; then
  python3 ../scripts/deploy/deployed_commits.py --local --commit "$COMMIT" --out bin/deployed-commits.txt
fi
if [ -n "$HUB_TOO" ] || [ ${#NODES[@]} -gt 0 ]; then
  adhoc_identifiers bin
  echo "built $VERSION"
fi
if [ "$(sh ../scripts/test/gate_record.sh tree)" != "$TREE" ]; then
  echo "deploy: the checkout changed while it was built; nothing was deployed" >&2
  exit 2
fi
(cd .. && sh scripts/test/gate_record.sh check-failures "$COMMIT")
land

# 2. Stage every artifact: each node's build where it will run, the hub's programs, node packages and web client. A
# machine that could not be asked is unreachable (asleep, no route): it is skipped and the run still succeeds. A platform
# there is no build for is skipped by name and fails the run at the end (#3103).
STAGED=()
REPORT=()
for t in ${NODES[@]+"${NODES[@]}"}; do
  if plat=$(machine_platform "$t"); then
    node_file="bin/personad-$plat"
    if [ -n "$SOURCE_PUBLISH" ]; then
      package=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["packages"][sys.argv[2]]["personad"]["path"])' "$PERSONA_DEPLOY_RECEIPT.source" "$plat")
      node_file="$(state_root hub)/$package"
    fi
    if stage_node "$t" "$node_file"; then STAGED+=("$t"); echo "$t: staged"
    elif [ $? = 3 ]; then echo "$t: unreachable, skipped" >&2
    else echo "$t: not staged, skipped" >&2; NOT_CURRENT=1; fi
  elif [ $? = 3 ]; then
    echo "$t: unreachable, skipped" >&2
  else
    echo "$t: skipped" >&2
    NO_PLATFORM=1
  fi
done
[ -z "$WEB" ] || on_hub 'rm -rf "$PERSONA_HOME/releases/hub/next"'
if [ -n "$HUB_TOO" ]; then
  stage_hub || { echo "$HUB: the hub's build is not staged; nothing was switched" >&2; exit 1; }
  ensure_herdr "$HUB"
  hub_admin_access
fi
[ -z "$WEB" ] || stage_web
# A migration that the live build does not have changes the databases for good, and the manager starts on a new program by
# itself: they are copied before any program is in place. When nobody says what is live, they are copied too.
if [ -n "$HUB_TOO" ] && { [ -z "$live" ] || [ -n "$(git diff --name-only --diff-filter=A "${live%-dirty}" HEAD -- internal/db/migrations)" ]; }; then
  if ! snapshot_databases; then
    echo "deploy: the databases could not be copied before the migration; nothing was put in place, and the live build runs on" >&2
    exit 1
  fi
fi

# 3. Switch the hub to what is staged, and read back what is live.
eligible
if [ -n "$LOCAL_SOURCE" ]; then
  if [ -n "$ADMIN_ACCESS" ]; then hub_admin_access; fi
  python3 -I ../scripts/source.py publish
  python3 ../scripts/deploy/deployed_commits.py --local --commit "$COMMIT" --out "$(state_root hub)/bin/deployed-commits.txt"
  echo "live: $COMMIT"
elif [ -n "$WEB" ]; then
  go_live || exit 1
  if [ -n "$HUB_TOO" ] || hub_commit >/dev/null; then # a web client alone can go to a hub that is stopped
    if ! verify_live "${HUB_TOO:+$COMMIT}"; then
      echo "deploy: scripts/deploy/deploy.sh rollback puts the build before back" >&2
      exit 1
    fi
  fi
fi

# 4. Swap the controller of every staged node.
for t in ${STAGED[@]+"${STAGED[@]}"}; do
  eligible
  if activate_node "$t"; then echo "$t: installed"; ensure_herdr "$t"; else echo "$t: not installed" >&2; NOT_CURRENT=1; fi
done

# 5. Report each machine: what its resident said, then what the hub says. Only controllers swapped here follow at once.
if [ ${#REPORT[@]} -gt 0 ]; then
  echo "release:"
  printf '  %s\n' "${REPORT[@]}"
fi
[ -z "$HUB_TOO" ] || hub_release_report $((${#STAGED[@]} > 0 ? 60 : 0))
if [ -n "${NOT_CURRENT:-}" ]; then
  echo "deploy: at least one machine did not take the build or confirm it (see above)" >&2
  exit 1
fi
if [ -n "${NO_PLATFORM:-}" ]; then
  echo "deploy: some machines have no personad build for their platform (see above)" >&2
  exit 2
fi

# Only a successful full Hub switch supplies the holder of .publish.lock with the commit and the exact installed digests
# it may retain.
if [ -n "$SOURCE_PUBLISH" ]; then
  printf 'source %s %s\n' "$COMMIT" "$TREE" > "$PERSONA_DEPLOY_RECEIPT"
elif [ -n "$HUB_TOO" ] && [ -n "${PERSONA_DEPLOY_RECEIPT:-}" ]; then
  {
    echo "$COMMIT"
    for program in personad persona-hub persona-manager; do
      case " ${PROGRAMS[*]} " in
        *" $program "*) sha256_of "bin/$program-$hub_plat" ;;
        *) on_hub 'python3 -c "import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], \"rb\").read()).hexdigest())" "$PERSONA_HOME/bin/'"$program"'"' || true ;;
      esac
    done
  } | paste -sd ' ' - > "$PERSONA_DEPLOY_RECEIPT"
fi
