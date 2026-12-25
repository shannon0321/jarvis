# Security

## Reporting a vulnerability

Report it privately with GitHub's **Report a vulnerability** button under the Security tab of
`https://github.com/shannon0321/jarvis`. Do not open a public issue for it. Say what an attacker needs (access to the
network, a paired device, a computer's account), the steps, and the version or commit.

Only the current `main` is maintained.

## What an installation exposes

Jarvis runs coding agents on your computers. Whoever controls the hub, or signs in to it, can start agents there that
read and change files and run commands as you.

- Serve the hub over HTTPS, and do not expose it on a public network without a password and device pairing
  ([browser sign-in](AGENTS/protocol/protocol.md#browser-sign-in)).
- Each browser and computer has its own credential; revoke a lost one in **Settings → Devices**.
- Configuration under `~/.persona` holds tokens and keys. Keep the directory private and out of backups you share.
- Extensions run as programs on the hub's computer: install only ones you trust.
- Never put tokens, keys or private names in the repository. `scripts/privacy_check.py` scans for them; see the
  [README](README.md#development).
