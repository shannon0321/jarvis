package gates

// Call is one gated command's or lark-cli's invocation read off a Bash command.
type Call struct {
	Gate   int    // the command gate (index in the config's Gates); -1 for lark-cli
	Method string // HTTP method; "CLI" for a lark-cli command (larkcligate.go)
	Path   string // without /agent/v1 and the query string; a lark-cli command's words joined by "/"
	Query  string
	Body   string // JSON text, a file's content (@file, cut), or "upload file X" (in Chinese)

	CLI  bool     // lark-cli
	Risk string   // lark-cli's own risk level for a "CLI" call: read | write | high-risk-write ("" unknown, CLIMissing)
	Args []string // lark-cli's arguments, for the phone card

	RelFile      bool // a relative @file body or query input, read from the conversation's directory (ClassifyLark, #8404)
	QueryUnknown bool // execution-time stdin, expansion, or -G data cannot be bound to a query-confirmed grant
	DataInQuery  bool // -G moved the parsed data argument to the query, leaving the actual request body empty
}

// Verdict: what the gate makes of a whole Bash command (ClassifyLark).
type Verdict struct {
	Calls    []Call // read off a plain command only
	Deny     string // why the command is refused
	Other    bool   // no call was read off it: it is not a plain command, or one that only prints
	Unknown  bool   // Other, and it names lark-cli or a gate, or an expansion supplies a command name: asked about whole
	CliWrite bool   // a lark-cli call that is not a read, or lark-cli named in a command whose calls were not read
	Unread   []int  // gates (indexes in the config's Gates) named in a command whose calls were not read
	Seen     []Call // the calls written out in full in a command whose calls were not read: only a rule that denies one counts
}
