# Persona

A self-hosted assistant and agent workspace: a Go hub that serves the web app, and a node on each computer that runs
coding agents.

Start with the [development rules](../AGENTS.md). See the [MIT license](../LICENSE) and
[third-party notices](THIRD_PARTY_NOTICES.md).

## Reference index

Follow the [document lifecycle](../AGENTS.md#documentation-ownership) before adding a reference or closing a task.
All paths in code examples start at the repository root unless a command changes directories.

| Subject | References |
| --- | --- |
| Product and interaction | [Design system](design/DESIGN_SYSTEM.md) · [Principles](design/PRINCIPLES.md) · [Language and terminology](protocol/i18n.md) |
| Client protocol | [HTTP and WebSocket](protocol/protocol.md) · [Agent states](protocol/agent-states.md) · [Deep links](protocol/deep-links.md) |
| Connected systems | [Connectors](protocol/connector-protocol.md) · [External inbox](protocol/external-inbox-http.md) · [A2A](protocol/external-a2a.md) · [A2A in Chinese](protocol/external-a2a.zh-Hans.md) · [Shared chats](protocol/rooms.md) |
| Contracts and tests | [Wire schemas](contracts/wire.md) · [Extensions](contracts/extension.md) · [Fixture catalog](fixtures/README.md) |
| Runtimes | [Adapters](integrations/runtimes.md) · [Claude Code plugin](integrations/claude-code-plugin.md) · [Built-in Skills](integrations/builtin-skills.md) |
| Development | [Scripts](scripts.md) · [Extension SDK](sdk/README.md) · [Web assets](packaging/web-client.md) |
| Operations | [Configuration](operations/config.md) · [Node runners](operations/node-runners.md) · [macOS signing](operations/mac-node-signing.md) |

## Getting started

### Browser sign-in

Open the central hub over HTTPS and enter its administrator password. Without a password, use a pairing link.
Each browser receives its own device credential. Revoke it in **Settings → Devices**. Changing the administrator
password leaves existing devices connected. The optional connection password remains a separate sign-in method.
See [browser sign-in and proxy requirements](protocol/protocol.md#browser-sign-in).

### Launcher setup

[Configure a launcher's environment](operations/config.md#launcher-environments) on the computer that runs it.
Give each CLI its own proxy or let a tunnel handle connections. The model picker keeps installed launchers visible
when a check fails and explains what to fix.

### Git knowledge store

The Manager and the local stdio host use the same five Knowledge MCP tools. Configure a dedicated checkout
in Settings under `knowledge.store` or use the host commands below.

```sh
personad knowledge mount init --mode local
personad knowledge mount status --json
personad knowledge mcp
```

For an existing remote checkout use `personad knowledge mount init --mode remote --path <checkout> --remote <git-url> --branch <branch>`.
Keep credentials out of URLs. The Git checkout owns Markdown and recall cases. The disposable
`projection-<rules>.db` (SQLite WAL) holds the pages as they were parsed and tokenized, and names the
commit they came from. A write brings it up to the checkout. Everything that reads or plans a
write uses it: as it is while the checkout is clean at that commit, else with what differs parsed in
memory. One ranker decides what matches. Change `projectionRules` with any change to sections or tokens.
Hosts sharing a checkout use the same state directory. They may be of different builds, so each version of
the rules has a file of its own and none undoes the index of another. Host diagnostics and recovery
commands stay available for operators.

Reads and searches never wait for a write: while one is changing files they answer from the last
committed version. Writes run one at a time, fetching and pushing outside the short section that
changes the checkout and the index. A write that waits too long for another returns `knowledge_busy`
with nothing changed, and a cancelled write leaves no partial commit.

The mounted Manager offers search, read, patch and create directly. The progressive catalog offers
scan for exact text or an inventory. Edits require the revision returned by read. Writes run serially
and leave a caller fingerprint in the Git trailer. Remote publication follows the store policy. A
commit that could not be pushed goes out with the next write; only a page changed on both sides needs a person.

The body of a page owns its facts, and what search shows of them follows it. The newest dated line of the
evidence dates the page; a patch without one keeps the date and the stale warning. Read returns the
summary search shows, and patch corrects it. A write is judged by what it says, never by how search
ranks its page: a saved question that a change stops the page from answering is reported and dropped.

Set `PERSONA_KNOWLEDGE_MCP=1` on the Manager to enable the stateless Streamable HTTP endpoint at
`/api/v1/assistant/mcp/knowledge` through the authenticated Hub. It is off by default. Use HTTPS and an
existing full-access Hub bearer credential with a trusted machine client. This credential grants
broader Hub access than knowledge alone. The endpoint rejects browser origins, lists all five tools,
answers POST requests with JSON and accepts notifications with HTTP 202. GET returns 405.
The Manager announces the endpoint in its bus handshake. Authenticated requests receive 404
when the selected Manager is unavailable or has not enabled it. Use the Authorization header
with a Bearer credential. Query credentials are rejected. The Hub caps the body at 1 MiB before relay.
