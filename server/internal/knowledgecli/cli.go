package knowledgecli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/knowledgemcp"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

const Usage = "  personad knowledge …     manage a local or remote Git knowledge store"

type application struct {
	engine      *knowledge.Engine
	in          io.Reader
	out, stderr io.Writer
}

func Main(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	osproc.ReapInherited()
	app := application{engine: knowledge.New(knowledge.Options{StateDir: filepath.Join(identity.HomeDir(), "knowledge")}), in: in, out: out, stderr: stderr}
	err := app.run(ctx, args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	fmt.Fprintln(stderr, err)
	if errors.Is(err, errUsage) {
		return 2
	}
	return 1
}

var errUsage = errors.New("invalid knowledge command")

func (a application) usage() {
	fmt.Fprintln(a.out, "usage: knowledge <mcp|mount|repo|read|search|grep|list|relate|schema|doctor|benchmark|profile|registry|recall|doc-index|migrate|sync|upsert|patch|retire|move|remove|retype> …")
}

func (a application) run(ctx context.Context, args []string) error {
	if len(args) == 0 || slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		a.usage()
		return nil
	}
	name, args := args[0], args[1:]
	switch name {
	case "mcp":
		if len(args) != 0 {
			return errUsage
		}
		return knowledgemcp.New(a.engine, "stdio", "local").ServeStdio(ctx, a.in, a.out)
	case "mount":
		return a.mount(ctx, args)
	case "repo":
		return a.repo(ctx, args)
	case "read":
		return a.read(ctx, args)
	case "search", "relate":
		return a.search(ctx, args, name)
	case "list":
		return a.list(ctx, args)
	case "grep":
		return a.grep(ctx, args)
	case "schema":
		return a.schema(args)
	case "doctor":
		return a.doctor(ctx, args)
	case "benchmark":
		return a.benchmark(ctx, args)
	case "profile":
		return a.profile(ctx, args)
	case "registry":
		return a.registry(ctx, args)
	case "recall":
		return a.recall(ctx, args)
	case "doc-index":
		return a.docIndex(ctx, args)
	case "migrate":
		return a.migrate(ctx, args)
	case "sync":
		return a.syncSource(ctx, args)
	case "upsert", "patch", "retire", "move", "remove", "retype":
		return a.write(ctx, args, name)
	default:
		return errUsage
	}
}

func (a application) flags(name string) *flag.FlagSet {
	flags := flag.NewFlagSet("knowledge "+name, flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	return flags
}

type boolFlag interface{ IsBoolFlag() bool }

// The existing command accepts flags on either side of positional arguments.
func parse(flags *flag.FlagSet, args []string, minArgs, maxArgs int) ([]string, error) {
	var options, positional []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			positional = append(positional, args...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		options = append(options, arg)
		key, _, valueInline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if f := flags.Lookup(key); f != nil && !valueInline && len(args) > 0 {
			if _, ok := f.Value.(boolFlag); !ok {
				options = append(options, args[0])
				args = args[1:]
			}
		}
	}
	if err := flags.Parse(append(append(options, "--"), positional...)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, err
		}
		return nil, errUsage
	}
	if flags.NArg() < minArgs || flags.NArg() > maxArgs {
		flags.Usage()
		return nil, errUsage
	}
	return flags.Args(), nil
}

func multi(flags *flag.FlagSet, name, usage string, target *[]string) {
	flags.Func(name, usage, func(value string) error {
		*target = append(*target, value)
		return nil
	})
}

func (a application) json(value any) error {
	encoder := json.NewEncoder(a.out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func (a application) mount(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	op, args := args[0], args[1:]
	flags := a.flags("mount " + op)
	machine := flags.Bool("json", false, "print machine-readable status")
	switch op {
	case "init", "bind", "bind-remote":
		opts := knowledge.Store{}
		flags.StringVar(&opts.Mode, "mode", "local", "local or remote")
		flags.StringVar(&opts.Path, "path", "", "Git checkout")
		flags.StringVar(&opts.Path, "data-root", "", "Git checkout")
		flags.StringVar(&opts.Branch, "branch", "", "Git branch")
		flags.StringVar(&opts.Remote, "remote-name", "origin", "configured remote name")
		remoteFile := flags.String("remote-file", "", "read the approved Git URL from a file or stdin (-)")
		if op == "init" {
			flags.StringVar(&opts.URL, "remote", "", "approved Git URL")
			if _, err := parse(flags, args, 0, 0); err != nil {
				return err
			}
			if opts.URL != "" || *remoteFile != "" {
				opts.Mode = "remote"
			} else if opts.Mode == "local" {
				opts.Remote = ""
			}
		} else {
			pos, err := parse(flags, args, 1, 1)
			if err != nil {
				return err
			}
			opts.Mode, opts.URL = "remote", pos[0]
		}
		if *remoteFile != "" {
			if opts.URL != "" {
				return errUsage
			}
			data, err := a.readInput(*remoteFile, 4096)
			if err != nil {
				return err
			}
			opts.URL = strings.TrimSpace(string(data))
		}
		if err := a.engine.Configure(ctx, opts); err != nil {
			return err
		}
	case "status":
		if _, err := parse(flags, args, 0, 0); err != nil {
			return err
		}
	default:
		return errUsage
	}
	status, err := a.engine.Status(ctx)
	if err != nil {
		return err
	}
	if *machine {
		return a.json(status)
	}
	fmt.Fprintf(a.out, "mounted: %t\nmode: %s\nbranch: %s\nsync: %s\ndocuments: %d\nchunks: %d\n",
		status.Mounted, status.Mode, status.Branch, status.Sync, status.Documents, status.Chunks)
	return nil
}

func (a application) repo(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	op, args := args[0], args[1:]
	switch op {
	case "status", "diff":
		if op == "status" && len(args) != 0 {
			return errUsage
		}
		out, err := a.engine.RepoRead(ctx, op, args)
		if err != nil {
			return err
		}
		_, err = io.WriteString(a.out, out)
		return err
	case "add", "commit":
		flags := a.flags("repo " + op)
		var message string
		if op == "commit" {
			flags.StringVar(&message, "commit-message", "", "descriptive Git commit message")
			flags.StringVar(&message, "m", "", "descriptive Git commit message")
		}
		paths, err := parse(flags, args, 1, len(args))
		if err != nil {
			return err
		}
		id, err := a.engine.RepoStage(ctx, paths, op == "commit", message)
		if err == nil && id != "" {
			fmt.Fprintln(a.out, id)
		}
		return err
	case "rebase-continue", "abort-rebase":
		if len(args) != 0 {
			return errUsage
		}
		out, err := a.engine.RepoRecover(ctx, op)
		if err != nil {
			return err
		}
		_, err = io.WriteString(a.out, out)
		return err
	case "pull", "push":
		if len(args) != 0 {
			return errUsage
		}
		return a.engine.Sync(ctx, op == "push")
	default:
		return errUsage
	}
}

func (a application) read(ctx context.Context, args []string) error {
	flags := a.flags("read")
	body := flags.Bool("body", false, "print Markdown without frontmatter")
	outline := flags.Bool("outline", false, "print section headings and sizes")
	section := flags.String("section", "", "print the named section")
	pos, err := parse(flags, args, 1, 1)
	if err != nil {
		return err
	}
	text, err := a.engine.Read(ctx, pos[0], *section, !*body && !*outline && *section == "", *outline)
	if err == nil {
		_, err = io.WriteString(a.out, text)
	}
	return err
}

func (a application) search(ctx context.Context, args []string, name string) error {
	flags := a.flags(name)
	opts := knowledge.SearchOptions{}
	flags.IntVar(&opts.Top, "top", 10, "maximum results")
	flags.BoolVar(&opts.Refresh, "refresh", false, "require a clean, synchronized checkout")
	flags.BoolVar(&opts.Full, "full", false, "print full summaries and snippets")
	flags.BoolVar(&opts.Explain, "explain", false, "include ranking reasons")
	flags.BoolVar(&opts.Debug, "debug", false, "print scoring")
	flags.BoolVar(&opts.NoRelated, "no-related", false, "only rank the leading domain")
	multi(flags, "domain", "restrict results by domain", &opts.Domains)
	multi(flags, "entity-type", "restrict results by entity type", &opts.EntityTypes)
	multi(flags, "role", "restrict results by role", &opts.Roles)
	multi(flags, "exclude-path", "exclude a file or directory", &opts.Excluded)
	machine := flags.Bool("json", false, "print machine-readable results")
	pos, err := parse(flags, args, 1, 1)
	if err != nil {
		return err
	}
	if opts.Top < 1 || opts.Top > 100 {
		return fmt.Errorf("%w: top must be between 1 and 100", errUsage)
	}
	if name == "relate" {
		opts.Debug = true
	}
	result, err := a.engine.Search(ctx, pos[0], opts)
	if err != nil {
		return err
	}
	if name == "relate" {
		if *machine {
			return a.json(map[string]any{"query": result.Query, "graph": result.Graph})
		}
		for _, entity := range result.RelatedEntities {
			fmt.Fprintf(a.out, "%s | %s | %s\n", entity.Title, entity.EntityID, entity.Path)
		}
		return nil
	}
	if *machine && (opts.Debug || opts.Explain) {
		return a.json(result.DebugPayload())
	}
	if *machine {
		return a.json(result.Results)
	}
	if result.TopHit != nil {
		for _, hit := range append([]knowledge.Hit{*result.TopHit}, result.RelatedHits...) {
			fmt.Fprintf(a.out, "[%d] %s | %s | %s", hit.Rank, hit.Title, hit.Confidence, hit.EntityType)
			if hit.LastConfirmed != "" {
				fmt.Fprintf(a.out, " | confirmed=%s", hit.LastConfirmed)
			}
			if hit.Stale {
				fmt.Fprint(a.out, " | STALE")
			}
			if hit.Status != "" {
				fmt.Fprint(a.out, " | ", strings.ToUpper(hit.Status))
			}
			fmt.Fprintf(a.out, "\n    %s:%d-%d\n", hit.Path, hit.LineStart, hit.LineEnd)
			if hit.Snippet != "" {
				fmt.Fprintf(a.out, "    %s\n", hit.Snippet)
			}
			if opts.Explain && len(hit.Reasons) > 0 {
				fmt.Fprintf(a.out, "    %s\n", strings.Join(hit.Reasons, ", "))
			}
		}
	}
	if result.Hint != "" {
		fmt.Fprintln(a.out, "hint:", result.Hint)
	}
	for _, query := range result.NextQueries {
		fmt.Fprintln(a.out, "next_query:", query)
	}
	return nil
}

func (a application) list(ctx context.Context, args []string) error {
	flags := a.flags("list")
	filter := knowledge.Filter{}
	multi(flags, "domain", "restrict results by domain", &filter.Domains)
	multi(flags, "project", "restrict results by project", &filter.Projects)
	multi(flags, "entity-type", "restrict results by entity type", &filter.EntityTypes)
	multi(flags, "role", "restrict results by role", &filter.Roles)
	flags.StringVar(&filter.Status, "status", "", "restrict results by status")
	flags.BoolVar(&filter.Stale, "stale", false, "select current pages past their freshness window")
	summary := flags.Bool("summary", false, "include page summaries")
	machine := flags.Bool("json", false, "print machine-readable rows")
	if _, err := parse(flags, args, 0, 0); err != nil {
		return err
	}
	rows, err := a.engine.List(ctx, filter)
	if err != nil {
		return err
	}
	if *machine {
		return a.json(rows)
	}
	for _, row := range rows {
		fmt.Fprintf(a.out, "%-10s %-10s %s  %s", row.EntityType, row.LastConfirmed, row.Path, row.Title)
		if len(row.Flags) > 0 {
			fmt.Fprintf(a.out, " | %s", strings.Join(row.Flags, " | "))
		}
		fmt.Fprintln(a.out)
		if *summary && row.Summary != "" {
			fmt.Fprintln(a.out, "          ", row.Summary)
		}
	}
	fmt.Fprintf(a.out, "%d pages\n", len(rows))
	return nil
}

func (a application) grep(ctx context.Context, args []string) error {
	flags := a.flags("grep")
	opts := knowledge.GrepOptions{}
	flags.BoolVar(&opts.Regex, "regex", false, "treat the pattern as a regular expression")
	flags.BoolVar(&opts.CaseSensitive, "case-sensitive", false, "match case")
	flags.BoolVar(&opts.IncludeCache, "include-cache", false, "include source cache pages")
	flags.BoolVar(&opts.CurrentOnly, "current-only", false, "exclude historical pages")
	flags.StringVar(&opts.Prefix, "prefix", "", "select documents by path prefix")
	flags.IntVar(&opts.Limit, "limit", 100, "maximum matching lines")
	machine := flags.Bool("json", false, "print machine-readable results")
	pos, err := parse(flags, args, 1, 1)
	if err != nil {
		return err
	}
	hits, err := a.engine.Grep(ctx, pos[0], opts)
	if err != nil {
		return err
	}
	if *machine {
		return a.json(hits)
	}
	pages := map[string]bool{}
	for _, hit := range hits {
		fmt.Fprintf(a.out, "%s:%d: %s\n", hit.Path, hit.Line, hit.Text)
		pages[hit.Path] = true
	}
	fmt.Fprintf(a.out, "%d lines in %d pages\n", len(hits), len(pages))
	return nil
}

func (a application) schema(args []string) error {
	flags := a.flags("schema")
	machine := flags.Bool("json", false, "print machine-readable vocabulary")
	if _, err := parse(flags, args, 0, 0); err != nil {
		return err
	}
	schema := knowledge.Schema()
	if *machine {
		return a.json(schema)
	}
	fmt.Fprintln(a.out, "entity_type (type and role are derived):")
	kinds := schema["entity_types"].(map[string]knowledge.EntityKind)
	names := make([]string, 0, len(kinds))
	for key := range kinds {
		names = append(names, key)
	}
	slices.Sort(names)
	for _, key := range names {
		spec := kinds[key]
		fmt.Fprintf(a.out, "  %-12s type=%-10s role=%-10s %s\n", key, spec.Type, spec.Role, spec.Meaning)
	}
	return nil
}

func (a application) doctor(ctx context.Context, args []string) error {
	flags := a.flags("doctor")
	machine := flags.Bool("json", false, "print machine-readable findings")
	verbose := flags.Bool("verbose", false, "include all warnings")
	var scopes []string
	multi(flags, "scope", "require this page to have no warnings", &scopes)
	if _, err := parse(flags, args, 0, 0); err != nil {
		return err
	}
	report, err := a.engine.Doctor(ctx, scopes)
	if err != nil {
		return err
	}
	if *machine {
		if err := a.json(report); err != nil {
			return err
		}
	} else {
		for _, issue := range report.Errors {
			fmt.Fprintln(a.out, "error", issue.Code, issue.Path)
		}
		warnings := report.Completion.ScopedWarnings
		if *verbose {
			warnings = report.Warnings
		}
		for _, issue := range warnings {
			if issue.Detail != "" {
				fmt.Fprintln(a.out, "warning", issue.Code, issue.Path, "-", issue.Detail)
			} else {
				fmt.Fprintln(a.out, "warning", issue.Code, issue.Path)
			}
		}
		if len(scopes) > 0 && report.Completion.Complete {
			fmt.Fprintln(a.out, "maintenance: complete")
		}
	}
	if !report.Completion.Complete {
		return errors.New("knowledge maintenance is incomplete")
	}
	return nil
}

func (a application) benchmark(ctx context.Context, args []string) error {
	flags := a.flags("benchmark")
	opts := knowledge.BenchmarkOptions{}
	flags.IntVar(&opts.Top, "top", 10, "maximum results per query")
	flags.BoolVar(&opts.Recall, "recall", false, "replay saved recall cases")
	flags.BoolVar(&opts.IncludeRanks, "case-ranks", false, "include benchmark case identifiers and ranks")
	machine := flags.Bool("json", false, "print benchmark metrics as JSON")
	pos, err := parse(flags, args, 0, 1)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		opts.FixtureDir = pos[0]
	}
	report, err := a.engine.Benchmark(ctx, opts)
	if err != nil {
		return err
	}
	if *machine {
		return a.json(report)
	}
	fmt.Fprintf(a.out, "Cases: %d\nTop-1 hits: %d\nTop-%d hits: %d\nRecall@%d: %.4f\nMRR: %.4f\n",
		report.Cases, report.FirstHits, report.Top, report.TopHits, report.Top, report.Recall, report.MRR)
	return nil
}
