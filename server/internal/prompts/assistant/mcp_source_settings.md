mcp_sources accepts {version:1,sources:[...]} or, for add/set, one source definition.

Source fields: id, transport (stdio or streamable-http), command (absolute argv), env, secret_env, allowed_hosts,
url (HTTP(S)), headers, secret_headers, read_only_tools (exact upstream names), approval (ask), work_computers,
timeout_sec (default 30, max 300), idle_timeout_sec (default 300), meta (title, summary, author, reason).

Set replaces a document or updates a single source. Add creates one. Remove takes id. Import merges mcp.json or a supplied document.
Export writes mcp.json without secret values. Revert takes a revert_token. Dry runs show the candidate, approval reasons,
and changes to known declarations by role, with their eager byte counts. Candidates in pending_discovery are discovered after approval.
Declare only secret names. Enter values or op:// references on the Owner's masked card. Set one unchanged source to rotate its secrets,
or, when the breaker paused it, to resume it with the secrets it has.
Grant an exact tool name or source:<id> in tool_policy for each role that needs it. Discover the resulting tools through persona_call.
Example (stdio): {"id":"tracker","transport":"stdio","command":["/usr/local/bin/tracker-mcp"],"env":{"TRACKER_REGION":"eu"},"secret_env":["TRACKER_TOKEN"],"allowed_hosts":["api.example.com"]}
Example (http): {"id":"wiki","transport":"streamable-http","url":"https://mcp.example.com/mcp","secret_headers":["Authorization"],"read_only_tools":["search"]}
