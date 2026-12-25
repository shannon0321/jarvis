package knowledgecli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/knowledge"
)

func txFlags(flags *flag.FlagSet, options *knowledge.TransactionOptions) {
	flags.StringVar(&options.Message, "commit-message", "", "descriptive Git commit message")
	flags.StringVar(&options.Message, "m", "", "descriptive Git commit message")
	flags.BoolVar(&options.NoPublish, "no-publish", false, "keep the commit local")
	flags.BoolVar(&options.DryRun, "dry-run", false, "validate without committing")
}

func (a application) printChange(out knowledge.ChangeResult, err error, machine bool) error {
	if machine {
		if err != nil {
			out.Status = "invalid_request"
		}
		return errors.Join(err, a.json(out))
	}
	for _, proof := range out.Recall {
		fmt.Fprintf(a.out, "recall: rank=%d matched=%t %s\n", proof.Rank, proof.Matched, proof.Query)
	}
	if out.Commit != "" || err == nil {
		fmt.Fprintf(a.out, "status=%s\n", out.Status)
	}
	if out.PublishError != "" {
		fmt.Fprintln(a.stderr, out.PublishError)
	}
	return err
}

func (a application) profile(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	op, args := args[0], args[1:]
	flags := a.flags("profile " + op)
	machine := flags.Bool("json", false, "print machine-readable output")
	switch op {
	case "show":
		if _, err := parse(flags, args, 0, 0); err != nil {
			return err
		}
		status, err := a.engine.Profile(ctx)
		if err != nil {
			return err
		}
		if *machine {
			if err := a.json(status); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(a.out, "profile_exists: %t\nmounted: %t\n", status.Exists, status.Mounted)
			for _, key := range keys(status.Frontmatter) {
				fmt.Fprintf(a.out, "%s: %v\n", key, status.Frontmatter[key])
			}
		}
		if !status.Exists {
			return errors.New("profile has not been initialized")
		}
		return nil
	case "set", "append":
		required := 1
		if op == "set" {
			required = 2
		}
		pos, err := parse(flags, args, required, required)
		if err != nil {
			return err
		}
		key := ""
		if op == "set" {
			key = pos[0]
		}
		updated, err := a.engine.EditProfile(ctx, key, pos[len(pos)-1])
		if err != nil {
			return err
		}
		if *machine {
			out := map[string]any{"updated": updated}
			if key != "" {
				out["key"] = key
			}
			return a.json(out)
		}
		fmt.Fprintf(a.out, "updated=%t\n", updated)
		return nil
	default:
		return errUsage
	}
}

func keys[V any](values map[string]V) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

func (a application) registry(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	op, args := args[0], args[1:]
	flags := a.flags("registry " + op)
	machine := flags.Bool("json", false, "print machine-readable output")
	switch op {
	case "show":
		if _, err := parse(flags, args, 0, 0); err != nil {
			return err
		}
		result, err := a.engine.Registry(ctx)
		if err != nil {
			return err
		}
		if *machine {
			return a.json(result)
		}
		fmt.Fprintln(a.out, "registry_dir:", result.Directory)
		fmt.Fprintln(a.out, "domains:")
		for _, key := range keys(result.Domains) {
			v := result.Domains[key]
			fmt.Fprintf(a.out, "  %s (%s) %s\n", key, v.Name, strings.Join(v.Aliases, ", "))
		}
		fmt.Fprintln(a.out, "projects:")
		for _, key := range keys(result.Projects) {
			fmt.Fprintf(a.out, "  %s -> %s\n", key, result.Projects[key].Domain)
		}
		return nil
	case "rebuild", "domain", "project":
		change := knowledge.RegistryChange{Kind: op}
		txFlags(flags, &change.TransactionOptions)
		required := 0
		if op != "rebuild" {
			required = 1
			flags.StringVar(&change.Name, "name", "", "domain display name")
			flags.StringVar(&change.Domain, "domain", "", "registered domain")
			multi(flags, "add-alias", "add a routing alias", &change.Add)
			multi(flags, "remove-alias", "remove a routing alias", &change.Remove)
		}
		pos, err := parse(flags, args, required, required)
		if err != nil {
			return err
		}
		if len(pos) > 0 {
			change.Key = pos[0]
		}
		out, err := a.engine.UpdateRegistry(ctx, change)
		return a.printChange(out, err, true)
	default:
		return errUsage
	}
}

func (a application) recall(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	op, args := args[0], args[1:]
	flags := a.flags("recall " + op)
	machine := flags.Bool("json", false, "print machine-readable output")
	switch op {
	case "list":
		pos, err := parse(flags, args, 1, 1)
		if err != nil {
			return err
		}
		proofs, err := a.engine.Recall(ctx, pos[0])
		if err != nil {
			return err
		}
		if *machine {
			return a.json(map[string]any{"status": "ok", "path": pos[0], "recall": proofs})
		}
		for _, proof := range proofs {
			fmt.Fprintf(a.out, "recall: rank=%d matched=%t %s\n", proof.Rank, proof.Matched, proof.Query)
		}
		return nil
	case "move", "remove":
		change := knowledge.RecallChange{}
		txFlags(flags, &change.TransactionOptions)
		multi(flags, "query", "saved question", &change.Queries)
		required := 1
		if op == "move" {
			required = 2
		}
		pos, err := parse(flags, args, required, required)
		if err != nil {
			return err
		}
		change.Source = pos[0]
		if op == "move" {
			change.Destination = pos[1]
		}
		out, err := a.engine.EditRecall(ctx, change)
		return a.printChange(out, err, *machine)
	default:
		return errUsage
	}
}

func (a application) docIndex(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	op, args := args[0], args[1:]
	flags := a.flags("doc-index " + op)
	machine := flags.Bool("json", false, "print machine-readable output")
	switch op {
	case "show":
		pos, err := parse(flags, args, 1, 1)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(pos[0], "docs/feishu/documents/") {
			return errUsage
		}
		meta, err := a.engine.Frontmatter(ctx, pos[0])
		if err != nil {
			return err
		}
		if *machine {
			return a.json(map[string]any{"path": pos[0], "frontmatter": meta})
		}
		fmt.Fprintln(a.out, "path:", pos[0])
		for _, key := range keys(meta) {
			fmt.Fprintf(a.out, "%s: %v\n", key, meta[key])
		}
		return nil
	case "set":
		change := knowledge.Change{Operation: "doc-index", Set: map[string]string{}, Add: map[string][]string{}, Remove: map[string][]string{}}
		opts := knowledge.TransactionOptions{}
		txFlags(flags, &opts)
		curated := []string{"domain", "project", "summary", "summary_updated_at", "summary_source"}
		for _, field := range curated {
			flags.Func(strings.ReplaceAll(field, "_", "-"), "set curator metadata", func(value string) error {
				change.Set[field] = value
				return nil
			})
		}
		for _, key := range []string{"topic", "alias", "relation"} {
			flags.Func("add-"+key, "add a curator metadata value", func(value string) error {
				change.Add[key+"s"] = append(change.Add[key+"s"], value)
				return nil
			})
			flags.Func("remove-"+key, "remove a curator metadata value", func(value string) error {
				change.Remove[key+"s"] = append(change.Remove[key+"s"], value)
				return nil
			})
		}
		multi(flags, "clear", "clear a curator metadata field", &change.Clear)
		pos, err := parse(flags, args, 1, 1)
		if err != nil {
			return err
		}
		for _, key := range change.Clear {
			if !slices.Contains(curated, key) && !slices.Contains([]string{"topics", "aliases", "relations"}, key) {
				return errUsage
			}
		}
		change.Paths = pos
		change.Message, change.NoPublish, change.DryRun = opts.Message, opts.NoPublish, opts.DryRun
		out, err := a.engine.Change(ctx, change)
		return a.printChange(out, err, *machine)
	default:
		return errUsage
	}
}

func (a application) migrate(ctx context.Context, args []string) error {
	flags := a.flags("migrate")
	opts := knowledge.TransactionOptions{}
	txFlags(flags, &opts)
	flags.Bool("json", false, "print machine-readable output")
	if _, err := parse(flags, args, 0, 0); err != nil {
		return err
	}
	if !opts.DryRun && opts.Message == "" {
		return errUsage
	}
	out, err := a.engine.Migrate(ctx, opts)
	return a.printChange(out, err, true)
}

func (a application) syncSource(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	name, args := args[0], args[1:]
	flags := a.flags("sync " + name)
	request := knowledge.SourceRequest{}
	opts := knowledge.TransactionOptions{}
	flags.StringVar(&opts.Message, "commit-message", "", "audit message for the cache update")
	flags.BoolVar(&opts.NoPublish, "no-publish", false, "keep the cache update local")
	multi(flags, "query", "search query", &request.Queries)
	multi(flags, "doc", "source document", &request.Documents)
	multi(flags, "source", "configured source", &request.Sources)
	flags.IntVar(&request.PageSize, "page-size", 0, "search page size")
	flags.IntVar(&request.MaxPages, "max-pages", 0, "search page limit")
	flags.IntVar(&request.MaxDocs, "max-docs", 0, "document limit")
	flags.BoolVar(&request.Force, "force", false, "refetch unchanged documents")
	flags.BoolVar(&request.DryRun, "dry-run", false, "preview updates")
	flags.BoolVar(&request.PruneExcluded, "prune-excluded", false, "remove excluded caches")
	if _, err := parse(flags, args, 0, 0); err != nil {
		return err
	}
	out, err := a.engine.SyncSource(ctx, name, request, opts)
	return a.printChange(out, err, true)
}
