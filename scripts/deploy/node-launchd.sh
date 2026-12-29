#!/bin/bash
# Run on a machine (a Mac in its login session, or Linux) to keep a resident personad node there:
#   ./scripts/deploy/node-launchd.sh install    # Mac: launchd agent com.persona.node; Linux: systemd user service personad-node;
#                                        # started at login / boot, restarted whenever it exits
#   ./scripts/deploy/node-launchd.sh restart    # request the same safe activation as restart-idle
#   ./scripts/deploy/node-launchd.sh restart-idle  # after a new binary (deploy.sh does this): once no conversation is
#                                        # busy (SIGHUP to the node only)
#   ./scripts/deploy/node-launchd.sh uninstall  # back to the hub starting the node over ssh
#   ./scripts/deploy/node-launchd.sh activate-service  # activate a staged service definition after the runtime drains
# The hub keeps connecting over ssh as before; `personad node --stdio` relays to this node when it's running, so what
# the node starts runs in the login session and can read the login keychain. Set up for tailcat
# (`personad node tailcat init`), the resident node is also how the hub reaches the machine when ssh cannot.
set -euo pipefail
if [ -z "${_PERSONA_NODE_UNIT:-}" ]; then
  _env=$(python3 "$(dirname "${BASH_SOURCE[0]}")/../persona_identity.py" --shell --service node) || exit $?
  eval "$_env"; unset _env
fi
ROOT="$_PERSONA_STATE_DIR"
BIN="$_PERSONA_NODE_BIN"
xml_escape() {
  # Not ${value//&/...}: bash 3.2 (macOS /bin/bash) and 5.2 (patsub_replacement) read & and \ in the replacement differently.
  printf '%s' "$1" | LC_ALL=C sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'
}
systemd_quote() {
  local value="$1"
  value="${value//\\/\\\\}"; value="${value//\"/\\\"}"; value="${value//%/%%}"
  printf '"%s"' "$value"
}

# The serving version is the controller's: the listener owner, the resident host. The service supervisor can
# already be on the new image while the host still finishes work it runs itself (headless conversations, built-in
# companions, starts); terminal Agents never hold it back and keep running through the activation.
verify_resident_reload() {
  local installed now deadline
  installed=$("$BIN" node-update-check | python3 -c 'import json,sys; print(json.load(sys.stdin)["version"])') || return 1
  signal_resident || return 1
  deadline=$((SECONDS + ${PERSONA_RESTART_VERIFY_SECONDS:-15}))
  until [ "$SECONDS" -ge "$deadline" ]; do
    now=$("$BIN" node --serving-version 2>/dev/null || true)
    if [ "$now" = "$installed" ]; then
      echo "resident node activated $installed"
      return 0
    fi
    sleep 1
  done
  echo "pending_reload: $installed staged; serving version ${now:-unobserved} (the controller activates it once the work it runs itself ends)"
}

if [ "$(uname -s)" = Linux ]; then
  UNIT="$_PERSONA_NODE_UNIT.service"
  signal_resident() {
    if systemctl --user is-active --quiet "$UNIT"; then
      systemctl --user kill -s HUP --kill-who=main "$UNIT"
    fi
  }
  UNIT_FILE="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/$UNIT"
  case "${1:-install}" in
    install)
      [ -x "$BIN" ] || { echo "no $BIN: deploy this machine first (scripts/deploy/deploy.sh)" >&2; exit 1; }
      mkdir -p "$(dirname "$UNIT_FILE")" "$ROOT"
      TARGET_FILE="$UNIT_FILE"
      if [ -f "$UNIT_FILE" ]; then
        TARGET_FILE="$UNIT_FILE.d/90-persona-compat.conf"
        mkdir -p "$(dirname "$TARGET_FILE")"
      fi
      cat > "$TARGET_FILE" <<UN
[Unit]
Description=Persona resident node (docs/server/server.md)
After=network-online.target

[Service]
ExecStart=
ExecStart=$(systemd_quote "${BIN//\$/\$\$}") node --service
Environment=$(systemd_quote "PERSONA_HOME=$ROOT")
Environment=$(systemd_quote "$_PERSONA_LEGACY_HOME_KEY=$ROOT")
# The same PATH as the hub's unit (hub-systemd.sh): the node finds herdr, claude and the rest where a hub-started one did.
Environment=PATH=%h/.local/bin:%h/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
Restart=always
RestartSec=10
KillMode=process
StandardError=append:${ROOT//%/%%}/node-attach.log

[Install]
WantedBy=default.target
UN
      systemctl --user daemon-reload
      systemctl --user enable --now "$UNIT"
      # Without linger the user's services stop when the last session ends (and do not start at boot).
      loginctl show-user "$(id -un)" -p Linger 2>/dev/null | grep -q yes ||
        echo "note: run 'sudo loginctl enable-linger $(id -un)' so it keeps running with nobody logged in" >&2
      echo "installed $UNIT" ;;
    restart|restart-idle)
      # The node only: a signal to the whole unit would reach the conversations' claude processes too.
      # --kill-who=: systemd before 252 knows no other name (--kill-whom= is 252's), and later ones still read it.
      signal_resident ;;
    restart-verify) verify_resident_reload ;;
    activate-service)
      "$BIN" node --retire systemctl --user restart "$UNIT" ;;
    uninstall)
      "$BIN" node --retire systemctl --user disable --now "$UNIT"
      rm -f "$UNIT_FILE" "$UNIT_FILE.d/90-persona-compat.conf" "$ROOT/node-attach.sock"
      rmdir "$UNIT_FILE.d" 2>/dev/null || true
      systemctl --user daemon-reload 2>/dev/null || true
      echo "removed $UNIT" ;;
    *) echo "usage: $0 [install|restart|restart-idle|restart-verify|activate-service|uninstall]" >&2; exit 2 ;;
  esac
  exit 0
fi

LABEL="$_PERSONA_NODE_LABEL"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
# ProcessType Interactive: without it launchd throttles the node and the claude it starts like a background job, and
# claude may not start in time (#5944). It grants no privacy (TCC) permission. `personad node doctor --fix` adds it to
# a plist written before.
DOMAIN="gui/$(id -u)"
signal_resident() {
  if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
    launchctl kill SIGHUP "$DOMAIN/$LABEL"
  fi
}
prepare_node_install() {
  local sign
  sign=$("$BIN" node-update-check | python3 -c 'import json,sys; print(json.load(sys.stdin).get("sign_install", False))')
  if [ "$sign" = True ]; then
    PERSONA_HOME="$ROOT" "$BIN" node sign-install
  fi
}
case "${1:-install}" in
  install)
    [ -x "$BIN" ] || { echo "no $BIN: deploy this machine first (scripts/deploy/deploy.sh)" >&2; exit 1; }
    loaded=
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
      loaded=1
    else
      prepare_node_install
    fi
    mkdir -p "$HOME/Library/LaunchAgents" "$ROOT"
    cat > "$PLIST.new" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key><array><string>$(xml_escape "$BIN")</string><string>node</string><string>--service</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>PATH</key><string>$(xml_escape "$HOME/.local/bin:$HOME/.local/share/antigravity-cli/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin")</string>
    <key>PERSONA_HOME</key><string>$(xml_escape "$ROOT")</string>
    <key>$_PERSONA_LEGACY_HOME_KEY</key><string>$(xml_escape "$ROOT")</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>AbandonProcessGroup</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardErrorPath</key><string>$(xml_escape "$ROOT/node-attach.log")</string>
</dict></plist>
PL
    python3 - "$PLIST" <<'PY'
import os, plistlib, sys
path = sys.argv[1]
with open(path + '.new', 'rb') as source:
    updated = plistlib.load(source)
if os.path.exists(path):
    with open(path, 'rb') as source:
        original = plistlib.load(source)
    values = original.get('EnvironmentVariables', {})
    values.update(updated['EnvironmentVariables'])
    original.update(updated)
    original['EnvironmentVariables'] = values
    updated = original
with open(path + '.new', 'wb') as target:
    plistlib.dump(updated, target)
os.replace(path + '.new', path)
PY
    if [ -n "$loaded" ]; then
      signal_resident
      echo "$LABEL definition staged for the next service start"
      exit 0
    fi
    launchctl bootstrap "$DOMAIN" "$PLIST"
    echo "installed $LABEL" ;;
  restart|restart-idle)
    signal_resident ;;
  restart-verify)
    verify_resident_reload ;;
  activate-service)
    prepare_node_install
    "$BIN" node --retire bash -ec '
      if launchctl print "$1/$2" >/dev/null 2>&1; then launchctl bootout "$1/$2"; fi
      exec launchctl bootstrap "$1" "$3"
    ' persona-node-service "$DOMAIN" "$LABEL" "$PLIST" ;;
  uninstall)
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
      "$BIN" node --retire launchctl bootout "$DOMAIN/$LABEL"
    fi
    rm -f "$PLIST" "$ROOT/node-attach.sock"
    echo "removed $LABEL" ;;
  *) echo "usage: $0 [install|restart|restart-idle|restart-verify|activate-service|uninstall]" >&2; exit 2 ;;
esac
