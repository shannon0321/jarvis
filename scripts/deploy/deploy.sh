#!/bin/bash
# Build personad and install it on every machine of the config (AGENTS/operations/config.md); (re)start the hub on its machine.
# One release runs the same plan as the hub's own update (server/internal/hub/releaseplan): stage every artifact (each
# machine's build checked where it will run, the hub's node packages), switch the hub, swap the controller of every
# node (each resident activates the staged build once the work its host runs itself ends), then report each machine.
#   ./scripts/deploy/deploy.sh                 # all machines
#   ./scripts/deploy/deploy.sh <hub machine>   # only the hub
#   ./scripts/deploy/deploy.sh <machine id>    # only one machine (node binary; the hub restarts its connection)
#   ./scripts/deploy/deploy.sh web # only the web client (web/): no restart
# Only committed code that passed scripts/test/release-gate.sh is deployed, to whatever target. The checkout must also
# contain the local main branch; PERSONA_DEPLOY_ANY_COMMIT=1 skips that check, for a rollback.
# Who may open the hub's admin UI: --admin-access <loopback|lan|cidrs|any> [--admin-cidrs a,b] (or
# PERSONA_ADMIN_ACCESS / PERSONA_ADMIN_CIDRS) sets it on the hub; without them a hub that never had one chosen asks on
# a terminal, else keeps the default (lan) and says so.
set -euo pipefail
cd "$(dirname "$0")/../.."
# The build reads the working files, so they have to be the ones the gate passed on.
sh scripts/test/gate_record.sh tree >/dev/null && sh scripts/test/gate_record.sh check HEAD || exit 2
# Validate the release against the local trunk even when no remote is configured.
if [ -z "${PERSONA_DEPLOY_ANY_COMMIT:-}" ]; then
  if ! git merge-base --is-ancestor refs/heads/main HEAD; then
    echo "deploy: the checkout must contain local refs/heads/main; use PERSONA_DEPLOY_ANY_COMMIT=1 for a deliberate rollback" >&2
    exit 2
  fi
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
# Straight from the default branch, for when a change cannot wait for a release: the build number is the build time
# (UTC), so an older release never replaces it and the next release does.
BUILD="$(date -u +%Y%m%d%H%M)"
# The nearest vX.Y.Z tag names it, a lightweight one too (a GitHub release's tag is one; plain `git describe` counts
# annotated tags only, so builds after v0.4.0 read v0.3.1-…, #7201); non-release tags never do.
VERSION="$(git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)-$BUILD"
TARGETS=("$@")
[ ${#TARGETS[@]} -eq 0 ] && read -ra TARGETS <<< "$PERSONA_MACHINES"

# web_deps (in web/): npm ci when there is no node_modules or package-lock.json changed since the last install, so a
# pull that adds or bumps a dependency builds with it. npm's own node_modules/.package-lock.json never equals
# package-lock.json (no root entry, no optional packages for other platforms): the lockfile's hash is kept instead.
web_deps() {
  local want
  want=$(python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' package-lock.json)
  [ -d node_modules ] && [ "$(cat node_modules/.persona-lock-sha256 2>/dev/null)" = "$want" ] && return 0
  npm ci --no-audit --no-fund && printf '%s\n' "$want" > node_modules/.persona-lock-sha256
}

# Exercise both sides of the chat contract before staging any program or Web assets.
(cd ../web && web_deps)
sh ../scripts/test/check-chat-golden.sh

# build_web: the web client's dependencies and build (web/dist), before any machine is touched (#1728): when it fails
# nothing is installed, and its output is printed.
build_web() {
  [ -f ../web/package.json ] || return 0
  local log
  log=$(mktemp)
  if ! (cd ../web && npm run build) >"$log" 2>&1; then
    cat "$log" >&2
    rm -f "$log"
    echo "web: build failed (output above); nothing was deployed" >&2
    exit 1
  fi
  rm -f "$log"
  echo "built web"
}

# upload_web: the built web client (build_web) replaces the old one atomically within the hub's selected state root.
upload_web() {
  [ -f ../web/package.json ] || return 0
  # macOS tar packs each file's extended attributes (build output carries com.apple.provenance), useless on the hub:
  # COPYFILE_DISABLE stops the ._<name> AppleDouble entries GNU tar unpacks as files, --no-xattrs the LIBARCHIVE.xattr
  # pax headers GNU tar drops with a warning per file. GNU tar takes --no-xattrs too.
  local root script
  root=$(python3 ../scripts/persona_identity.py --service hub --prepare --prefix -)
  script="$root
"'set -eu
stage=$(mktemp -d "$PERSONA_HOME/.web-upload.XXXXXX")
trap '\''rm -rf "$stage"'\'' EXIT
tar -xzf - -C "$stage"
python3 "$stage/publish_web.py" "$PERSONA_HOME/web" "$stage/dist"'
  COPYFILE_DISABLE=1 tar --no-xattrs -czf - -C ../scripts/deploy publish_web.py -C "$(cd ../web && pwd)" dist | ssh "$PERSONA_HUB_SSH" "$script"
  echo "web: deployed to the hub state root"
}
if [ "${TARGETS[*]}" = web ]; then build_web; upload_web; exit 0; fi
HUB="$PERSONA_HUB_MACHINE"
# The other machines (NODES) are staged before the hub switches and swapped after it: a new hub serves older nodes (their
# protocol and capabilities decide what it asks of them), and each node reconnects to it as its controller activates.
NODES=()
HUB_TOO=
for t in "${TARGETS[@]}"; do if [ "$t" = "$HUB" ]; then HUB_TOO=1; else NODES+=("$t"); fi; done
# machine <id> <field>: a field of a machine in the config (ssh host, os, arch, hostnames, via).
field() { python3 ../scripts/persona_config.py machine "$1" | python3 -c "import json,sys;v=json.load(sys.stdin).get('$2','');print(' '.join(v) if isinstance(v,list) else v)"; }
state_root() { python3 ../scripts/persona_identity.py --service "${1:-hub}" --prepare; }
state_prefix() { python3 ../scripts/persona_identity.py --service "${1:-hub}" --prepare --prefix -; }
remote_state() {
  local host=$1 command=$2 role=${3:-hub}
  ssh -o ConnectTimeout=10 "$host" "$(state_prefix "$role")
$command"
}
mkdir -p bin
# The commit it is built from, "-dirty" after it with changes in server/ not committed: a release installs itself over
# this build only when its code contains that commit.
COMMIT="$(git rev-parse HEAD 2>/dev/null || true)"
[ -n "$COMMIT" ] && [ -n "$(git status --porcelain -- . 2>/dev/null)" ] && COMMIT="$COMMIT-dirty"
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
for plat in "${PLATFORMS[@]}"; do
  GOOS=${plat%-*} GOARCH=${plat#*-} CGO_ENABLED=0 go build -tags "$TAGS" -trimpath -ldflags "$LDFLAGS" -o "bin/personad-$plat" ./cmd/personad
  GOOS=${plat%-*} GOARCH=${plat#*-} CGO_ENABLED=0 go build -tags "$TAGS" -trimpath -ldflags "$LDFLAGS" -o "bin/persona-node-$plat" ./cmd/persona-node
  GOOS=${plat%-*} GOARCH=${plat#*-} CGO_ENABLED=0 go build -tags "$TAGS" -trimpath -ldflags "$LDFLAGS" -o "bin/persona-link-$plat" ./cmd/persona-link
done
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
adhoc_identifiers bin
echo "built $VERSION"
# The web client goes with the hub: built here with the binaries, uploaded after the hub restarts.
if [[ " ${TARGETS[*]} " == *" $HUB "* ]]; then build_web; fi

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

# install_bin <hub machine id> <binary>: the hub's personad, its bytes checked before it goes in place; the running
# one is kept as personad.prev, which hub-systemd.sh switches back to if the new one fails while taking over.
install_bin() {
  local id=$1 bin=$2 root out plat digest
  plat=${bin##*/personad-}
  digest=$(sha256_of "$bin") || return 1
  if is_here "$id"; then
    root=$(state_root hub) || return 1
    mkdir -p "$root/bin" || return 1
    local previous
    previous=$(python3 ../scripts/persona_identity.py --service hub --shell) || return 1
    eval "$previous"
    [ ! -f "$_PERSONA_HUB_BIN" ] || cp -p "$_PERSONA_HUB_BIN" "$root/bin/personad.prev" || return 1
    { cp "$bin" "$root/bin/personad.new"; } || return 1
    if [ "$(sha256_of "$root/bin/personad.new")" != "$digest" ]; then
      rm -f "$root/bin/personad.new"
      echo "$id: staged executable checksum mismatch" >&2
      return 1
    fi
    if ! out=$(PERSONA_HOME="$root" "$root/bin/personad.new" version 2>&1); then
      rm -f "$root/bin/personad.new"
      echo "$id: the $plat build does not run there: $out" >&2
      return 1
    fi
    mv "$root/bin/personad.new" "$root/bin/personad" || return 1
    python3 ../scripts/persona_identity.py --alias-binaries "$root/bin" || return 1
  elif ! out=$(remote_state "$PERSONA_HUB_SSH" '{ [ ! -f "$_PERSONA_HUB_BIN" ] || cp -p "$_PERSONA_HUB_BIN" "$PERSONA_HOME/bin/personad.prev"; } && '"$(run_command "$digest" personad.staged)"' &&
      mv "$PERSONA_HOME/bin/personad.staged" "$PERSONA_HOME/bin/personad" && persona_alias_binaries "$PERSONA_HOME/bin"' hub < "$bin" 2>&1); then
    echo "$id: the $plat build is not installed or does not run there: $out" >&2
    return 1
  fi
}

# take_command <sha256> <path in bin/> [check]: the remote shell that takes a build on stdin into $PERSONA_HOME/bin/<path>.
# A connection that drops ends stdin early without an error there, so the build goes to a file of its own and takes the
# path only once its bytes are the ones sent (and "$stage" passes check, a command).
take_command() {
  printf '%s' 'digest='"$1"' && target="$PERSONA_HOME/bin/'"$2"'" && mkdir -p "${target%/*}" &&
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

# run_command <sha256> <path in bin/>: take_command for a program that machine runs: it has to start there.
run_command() {
  take_command "$1" "$2" '"$stage" version >/dev/null'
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
  plat=${bin##*/personad-}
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
  else
    out=$(on_node "$id" "$(run_command "$digest" personad.staged)" < "$bin" 2>&1) || status=$?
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

# hub_release_report: the hub's own report of every machine ("<name>: controller current / 0 draining sessions",
# the update view's release field), read on its machine once the controllers are current or a minute passed; nothing
# from a hub that is older or does not answer.
hub_release_report() {
  remote_state "$PERSONA_HUB_SSH" 'python3 - "$PERSONA_HOME/hub.json" 60' < ../scripts/deploy/release_report.py 2>/dev/null || true
}

# install_program <hub machine id> <os-arch> <program>: the hub and manager programs released with personad
# (update.ProgramNames). Keep a.prev for rollback after a failed switch.
install_program() {
  local id=$1 plat=$2 name=$3 bin digest keep=
  bin="bin/$name-$plat"
  GOOS=${plat%-*} GOARCH=${plat#*-} CGO_ENABLED=0 go build -tags "$TAGS" -trimpath -ldflags "$LDFLAGS" -o "$bin" "./cmd/$name" || return 1
  case $name in persona-hub | persona-manager)
    keep="{ if [ -f \"\$PERSONA_HOME/bin/$name\" ]; then cp -p \"\$PERSONA_HOME/bin/$name\" \"\$PERSONA_HOME/bin/$name.prev\"; else rm -f \"\$PERSONA_HOME/bin/$name.prev\"; fi; } && " ;;
  esac
  if is_here "$id"; then
    local root
    root=$(state_root) && mkdir -p "$root/bin" || return 1
    if [ -n "$keep" ]; then
      PERSONA_HOME="$root" sh -c "${keep% && }" || return 1
    fi
    local target="$root/bin/$name"
    cp "$bin" "$target.new" && { [ ! -L "$target" ] || rm -f "$target"; } && mv "$target.new" "$target" || return 1
    python3 ../scripts/persona_identity.py --alias-binaries "$root/bin"
  else
    digest=$(sha256_of "$bin") || return 1
    remote_state "$PERSONA_HUB_SSH" "$keep$(run_command "$digest" "$name")"' && persona_alias_binaries "$PERSONA_HOME/bin"' < "$bin"
  fi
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

# verify_hub_resident: the swap on the hub's own machine, whose resident shares the hub's personad.
verify_hub_resident() {
  local out
  if is_here "$HUB"; then
    local root
    root=$(state_root node) || return 1
    out=$(PERSONA_HOME="$root" restart_resident --shared-hub) || return 1
  else
    out=$(python3 ../scripts/persona_identity.py --service node --prefix ../scripts/deploy/node-launchd.sh |
      ssh "$PERSONA_HUB_SSH" 'bash -s restart-verify --shared-hub') || return 1
  fi
  [ -z "$out" ] || printf '%s\n' "$out" | sed "s/^/$HUB: /"
  REPORT+=("$HUB: $(controller_line "$out")")
}

# The admin UI's scope on the hub (its new binary is in place, the hub restarts right after): what was given, else a
# question when it was never chosen and there is a terminal, else the default and one line about it.
hub_admin_access() {
  local current out cmd
  if [ -z "$ADMIN_ACCESS" ]; then
    current=$(remote_state "$PERSONA_HUB_SSH" '"$PERSONA_HOME/bin/personad" hub admin access --get' 2>/dev/null || true)
    [ -n "$current" ] && return 0
    ask_admin_access || { admin_access_reminder; return 0; }
  fi
  # Both were checked against fixed shapes (admin_access_valid) before they get into a remote command line.
  cmd='"$PERSONA_HOME/bin/personad" hub admin access '"'$ADMIN_ACCESS'"
  [ "$ADMIN_ACCESS" = cidrs ] && cmd='"$PERSONA_HOME/bin/personad" hub admin access cidrs --cidrs '"'$ADMIN_CIDRS'"
  # shellcheck disable=SC2029
  if out=$(remote_state "$PERSONA_HUB_SSH" "$cmd" 2>/dev/null); then
    echo "hub: ${out%%$'\n'*}"
  else
    echo "hub: could not set the admin UI's scope (personad hub admin access on the hub machine)" >&2
  fi
}

# 1. Stage every artifact: each node's build where it will run, the hub's node packages. A machine that could not be
# asked is unreachable (asleep, no route): it is skipped and the run still succeeds. A platform there is no build for is
# skipped by name and fails the run at the end (#3103).
STAGED=()
REPORT=()
for t in ${NODES[@]+"${NODES[@]}"}; do
  [[ " $PERSONA_MACHINES " == *" $t "* ]] || { echo "unknown machine $t (not in the config)" >&2; exit 2; }
  if plat=$(machine_platform "$t"); then
    if stage_node "$t" "bin/personad-$plat"; then STAGED+=("$t"); echo "$t: staged"
    elif [ $? = 3 ]; then echo "$t: unreachable, skipped" >&2
    else echo "$t: not staged, skipped" >&2; NOT_CURRENT=1; fi
  elif [ $? = 3 ]; then
    echo "$t: unreachable, skipped" >&2
  else
    echo "$t: skipped" >&2
    NO_PLATFORM=1
  fi
done
if [ -n "$HUB_TOO" ]; then
  hub_plat=$(machine_platform "$HUB") || exit 2
  for plat in "${PLATFORMS[@]}"; do
    # What Redeploy gives a machine (devices/deploy.go) and a switch to Persona Link sends (devices/connector_package.go).
    # persona-node and persona-link are used only while the version file beside them is the hub's (the hub's own updates
    # replace personad-* alone, devices/packages.go), so the old version file goes first and the new one comes last: a
    # deploy that stops half way leaves them unused. personad's is the hub's version without a file.
    for name in personad persona-node persona-link; do
      package="nodes/$name-$plat"
      digest=$(sha256_of "bin/$name-$plat")
      remote_state "$PERSONA_HUB_SSH" 'rm -f "$PERSONA_HOME/bin/'"$package.version"'"; '"$(take_command "$digest" "$package")" < "bin/$name-$plat"
      [ "$name" = personad ] || printf '%s\n' "$VERSION" | remote_state "$PERSONA_HUB_SSH" 'cat > "$PERSONA_HOME/bin/'"$package.version"'"'
    done
  done
  remote_state "$PERSONA_HUB_SSH" 'persona_alias_binaries "$PERSONA_HOME/bin/nodes"'

  # 2. Switch the hub: its binary and programs in place, then its edge switches (hub-systemd.sh: overlapped when the
  # build changes no schema), and the web client it serves with it.
  install_bin "$HUB" "bin/personad-$hub_plat" || { echo "$HUB: the hub's build is not installed; nothing was switched" >&2; exit 1; }
  for p in persona-hub persona-manager; do install_program "$HUB" "$hub_plat" "$p" || { echo "$HUB: $p is not installed; the hub was not switched" >&2; exit 1; }; done
  # Record installed ancestry from local Git objects for deployment readback.
  if python3 ../scripts/deploy/deployed_commits.py --local ${COMMIT:+--commit "${COMMIT%-dirty}"} --out bin/deployed-commits.txt; then
    remote_state "$PERSONA_HUB_SSH" 'cat > "$PERSONA_HOME/bin/deployed-commits.txt.new" && mv "$PERSONA_HOME/bin/deployed-commits.txt.new" "$PERSONA_HOME/bin/deployed-commits.txt"' < bin/deployed-commits.txt ||
      echo "hub: deployed-commits.txt not written" >&2
  else
    echo "hub: deployed-commits.txt not made" >&2
  fi
  ensure_herdr "$HUB"
  hub_admin_access
  python3 ../scripts/persona_identity.py --service hub --prepare --prefix ../scripts/deploy/hub-systemd.sh | ssh "$PERSONA_HUB_SSH" 'bash -s'
  echo "$HUB: hub on the new binary"
  upload_web
fi

# 3. Swap the controller of every node: the hub's own machine, then each staged one.
[ -z "$HUB_TOO" ] || verify_hub_resident || NOT_CURRENT=1
for t in ${STAGED[@]+"${STAGED[@]}"}; do
  if activate_node "$t"; then echo "$t: installed"; ensure_herdr "$t"; else echo "$t: not installed" >&2; NOT_CURRENT=1; fi
done

# 4. Report each machine: what its resident said, and the hub's own count of the sessions still draining.
if [ ${#REPORT[@]} -gt 0 ]; then
  echo "release:"
  printf '  %s\n' "${REPORT[@]}"
fi
if [ -n "$HUB_TOO" ]; then
  hub_release_report | sed 's/^/  hub: /'
fi
if [ -n "${NOT_CURRENT:-}" ]; then
  echo "deploy: at least one machine did not take the build or confirm it (see above)" >&2
  exit 1
fi
if [ -n "${NO_PLATFORM:-}" ]; then
  echo "deploy: some machines have no personad build for their platform (see above)" >&2
  exit 2
fi

# Only a successful full Hub switch supplies the holder of .publish.lock
# with the commit and the exact local digests it may retain.
if [ -n "$HUB_TOO" ] && [ -n "${PERSONA_DEPLOY_RECEIPT:-}" ] && [[ "$COMMIT" =~ ^[a-f0-9]{40}$ ]]; then
  {
    echo "$COMMIT"
    for program in personad persona-hub persona-manager; do
      sha256_of "bin/$program-$hub_plat"
    done
  } | paste -sd ' ' - > "$PERSONA_DEPLOY_RECEIPT"
fi
