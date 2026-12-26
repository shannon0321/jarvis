package extwire

// SecretReferenceView is a secret that holds a reference, as its extension's details show it: "From 1Password:
// op://…" with what it names under it.
type SecretReferenceView struct {
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Reference    string `json:"reference"`
	// Title is what the reference names (the provider's words; the reference itself when it can't be asked).
	Title string `json:"title"`
}

// LauncherReference is a model provider's key that holds a reference (the assistant's launchers, Options.LauncherReferences).
type LauncherReference struct {
	Launcher, LauncherName string
	Machine                string // "": the provider's own key; else that computer's
	Reference              string
}

// SecretError is why a reference did not resolve. Code is for callers (no_provider, provider_off, not_found,
// not_signed_in, rate_limited, refused, failed); the words read in the asker's language.
type SecretError struct {
	Code string
	// RetryAfter is the provider's own wait for rate_limited, in seconds (0: unknown).
	RetryAfter float64
	Cause      error
}

func (e *SecretError) Error() string { return e.Cause.Error() }

func (e *SecretError) Unwrap() error { return e.Cause }
