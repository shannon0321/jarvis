mcp_sources accepts {version:1,sources:[...]} or, for add/set, one source definition.
Use a driver or backend ID such as playwright, chrome, or desktop. The computer and browser prefixes are reserved.

Source fields: id, transport (stdio, script, or streamable-http), command (absolute argv for stdio), script (absolute path), args (optional script arguments), env, secret_env, allowed_hosts,
url (HTTP(S)), headers, secret_headers, read_only_tools (exact upstream names), approval (ask), work_computers,
timeout_sec (default 30, max 300), idle_timeout_sec (default 300), meta (title, summary, author, reason).
Set machine_id to run a source on that computer. A streamable-http source with machine_id requires a loopback URL using localhost, 127.0.0.1, or [::1]. A script prints its tool declarations for --describe and reads JSON arguments on stdin when called with a tool name. Set the source again to approve changed script bytes.

Set replaces a document or updates a single source. Add creates one. Remove takes id. Import merges mcp.json or a supplied document.
Export writes mcp.json without secret values. Revert takes a revert_token. Dry runs show the candidate, approval reasons,
and changes to known declarations by role, with their eager byte counts. Candidates in pending_discovery are discovered after approval.
Declare only secret names. Enter values or op:// references on the Owner's masked card. Set one unchanged source to rotate its secrets,
or, when the breaker paused it, to resume it with the secrets it has.
Grant an exact tool name or source:<id> in tool_policy for each role that needs it. Discover the resulting tools through persona_call.
Example (stdio): {"id":"tracker","transport":"stdio","command":["/usr/local/bin/tracker-mcp"],"env":{"TRACKER_REGION":"eu"},"secret_env":["TRACKER_TOKEN"],"allowed_hosts":["api.example.com"]}
Example (http): {"id":"wiki","transport":"streamable-http","url":"https://mcp.example.com/mcp","secret_headers":["Authorization"],"read_only_tools":["search"]}
