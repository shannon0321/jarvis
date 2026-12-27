package proto

// Equal compares context policies by their token counts. An empty policy inherits both fields.
func (p *ContextPolicy) Equal(other *ContextPolicy) bool {
	if p == nil {
		p = &ContextPolicy{}
	}
	if other == nil {
		other = &ContextPolicy{}
	}
	equal := func(a, b *int) bool { return a == b || a != nil && b != nil && *a == *b }
	return equal(p.ContextWindowTokens, other.ContextWindowTokens) && equal(p.AutoCompactTokens, other.AutoCompactTokens)
}

// CatalogSpec describes one launcher's discovery sources and selection policy.
type CatalogSpec struct {
	ContextModels     map[string]ModelContextCapability `json:"context_models,omitempty"`
	Source            CatalogSource                     `json:"source"`
	FallbackSource    *CatalogSource                    `json:"fallback_source,omitempty"`
	SupplementSource  *CatalogSource                    `json:"supplement_source,omitempty"`
	WatchFiles        []string                          `json:"watch_files,omitempty"`
	AllowTypedModel   *bool                             `json:"allow_typed_model,omitempty"`
	Closed            bool                              `json:"closed,omitempty"`
	DefaultModel      string                            `json:"default_model,omitempty"`
	Aliases           map[string]string                 `json:"aliases,omitempty"`
	Policy            *CatalogPolicy                    `json:"policy,omitempty"`
	CheckFlagOverride bool                              `json:"check_flag_override,omitempty"`
}

func (s CatalogSpec) TypedModel() *bool {
	if s.Closed {
		return new(false)
	}
	return s.AllowTypedModel
}

type CatalogSource struct {
	Kind         string       `json:"kind"`
	Models       []AgentModel `json:"models,omitempty"`
	Path         string       `json:"path,omitempty"`
	DefaultFrom  string       `json:"default_from,omitempty"`
	Format       string       `json:"format,omitempty"`
	Argv         []string     `json:"argv,omitempty"`
	Parser       string       `json:"parser,omitempty"`
	UnsetEnv     []string     `json:"unset_env,omitempty"`
	TimeoutMS    int          `json:"timeout_ms,omitempty"`
	BaseURL      string       `json:"base_url,omitempty"`
	BaseURLEnv   string       `json:"base_url_env,omitempty"`
	AuthMode     string       `json:"auth_mode,omitempty"`
	AuthEnv      string       `json:"auth_env,omitempty"`
	EnableEnv    string       `json:"enable_env,omitempty"`
	IDFilter     string       `json:"id_filter,omitempty"`
	ExcludeHost  string       `json:"exclude_host,omitempty"`
	WindowSuffix string       `json:"window_suffix,omitempty"`
}

// CatalogPolicy turns native model entries into the shared picker catalog.
type CatalogPolicy struct {
	ProviderPresets       bool                     `json:"provider_presets,omitempty"`
	FoldAliases           *CatalogAliasFold        `json:"fold_aliases,omitempty"`
	ExplicitOnly          []string                 `json:"explicit_only,omitempty"`
	CollapseNamedAliases  bool                     `json:"collapse_named_aliases,omitempty"`
	SeriesRules           []CatalogSeriesRule      `json:"series_rules,omitempty"`
	CompactNames          []CatalogCompactNameRule `json:"compact_names,omitempty"`
	DefaultEfforts        []string                 `json:"default_efforts,omitempty"`
	DefaultEffort         string                   `json:"default_effort,omitempty"`
	EffortVariantSuffixes []string                 `json:"effort_variant_suffixes,omitempty"`
	VariantSeparator      string                   `json:"variant_separator,omitempty"`
}

// CatalogAliasFold groups aliases that address the same model and context window.
type CatalogAliasFold struct {
	WindowSuffix   string   `json:"window_suffix"`
	StandardWindow int      `json:"standard_window"`
	ExtendedWindow int      `json:"extended_window"`
	KeepSeparate   []string `json:"keep_separate,omitempty"`
	BaseURLEnv     string   `json:"base_url_env,omitempty"`
	NativeHost     string   `json:"native_host,omitempty"`
}

// CatalogSeriesRule describes how a native catalog encodes related versions.
type CatalogSeriesRule struct {
	Pattern        string   `json:"pattern"`
	Label          string   `json:"label"`
	Key            string   `json:"key"`
	Ranks          []string `json:"ranks,omitempty"`
	VersionedLabel bool     `json:"versioned_label,omitempty"`
}

// CatalogCompactNameRule projects a catalog display name for narrow controls.
type CatalogCompactNameRule struct {
	Pattern string `json:"pattern"`
	Label   string `json:"label"`
}
