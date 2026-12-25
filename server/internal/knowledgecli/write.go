package knowledgecli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/shannon0321/jarvis/server/internal/knowledge"
)

type replacement struct{ edits []knowledge.BodyEdit }

func (r *replacement) String() string   { return "" }
func (r *replacement) Set(string) error { return errUsage }

func (a application) write(ctx context.Context, args []string, name string) error {
	flags := a.flags(name)
	change := knowledge.Change{Operation: name, Set: map[string]string{}, Add: map[string][]string{}, Remove: map[string][]string{}}
	machine := flags.Bool("json", false, "print machine-readable write status")
	flags.StringVar(&change.Message, "commit-message", "", "descriptive Git commit message")
	flags.StringVar(&change.Message, "m", "", "descriptive Git commit message")
	flags.BoolVar(&change.NoPublish, "no-publish", false, "keep a local commit without pushing")
	flags.BoolVar(&change.DryRun, "dry-run", false, "validate changes without writing")
	multi(flags, "verify-query", "prove the page is retrievable", &change.Verify)
	var input, set, add, after, editsInput string
	var deleting []string
	replace := replacement{}
	if name == "upsert" || name == "patch" {
		metadataFlags(flags, &change)
	}
	switch name {
	case "upsert":
		flags.StringVar(&input, "body-file", "", "Markdown body file or - for stdin")
		flags.BoolVar(&change.AllowSectionDrop, "allow-section-drop", false, "allow removing existing sections")
	case "patch":
		flags.Var(&replace, "replace", "replace OLD NEW exactly once")
		flags.StringVar(&set, "set-section", "", "replace the body of a heading")
		flags.StringVar(&add, "add-section", "", "add an H2 section")
		flags.StringVar(&after, "after", "", "add after this heading")
		multi(flags, "delete-section", "delete a heading", &deleting)
		flags.StringVar(&editsInput, "edits-file", "", "read a JSON array of body edits")
		flags.StringVar(&input, "section-file", "", "replacement body file or - for stdin")
		var err error
		args, err = extractReplacement(args, &replace)
		if err != nil {
			return err
		}
	case "retype":
		flags.Func("entity-type", "new authored type", func(value string) error { change.Set["entity_type"] = value; return nil })
	case "retire":
		flags.StringVar(&change.Reason, "reason", "", "why the pages were retired")
		flags.StringVar(&change.SupersededBy, "superseded-by", "", "replacement entity identifier")
		flags.StringVar(&change.Date, "date", "", "effective date (YYYY-MM-DD)")
	}
	minArgs, maxArgs := 1, 1
	switch name {
	case "move":
		minArgs, maxArgs = 2, 2
	case "retire":
		maxArgs = len(args)
	}
	var err error
	change.Paths, err = parse(flags, args, minArgs, maxArgs)
	if err != nil {
		return err
	}
	if name == "patch" {
		if add != "" && set != "" || after != "" && add == "" ||
			(input != "") != (add != "" || set != "") || editsInput == "-" && input == "-" {
			return errUsage
		}
		if editsInput != "" {
			data, err := a.readInput(editsInput, 1<<20)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(data, &change.Edits); err != nil {
				return errUsage
			}
		}
		change.Edits = append(change.Edits, replace.edits...)
		for _, heading := range deleting {
			change.Edits = append(change.Edits, knowledge.BodyEdit{DeleteSection: heading})
		}
	}
	if input != "" {
		data, err := a.readInput(input, 1<<20)
		if err != nil {
			return err
		}
		text := string(data)
		if name == "upsert" {
			change.Body = &text
		} else {
			change.Edits = append(change.Edits, knowledge.BodyEdit{SetSection: set, AddSection: add, After: after, Body: text})
		}
	}
	out, err := a.engine.Change(ctx, change)
	if *machine && (err == nil || out.Commit != "" || len(out.Recall) > 0) {
		if err != nil && out.Commit == "" {
			out.Status = "recall_failed"
		}
		err = errors.Join(err, a.json(out))
	} else if !*machine {
		for _, proof := range out.Recall {
			fmt.Fprintf(a.out, "recall: rank=%d matched=%t %s\n", proof.Rank, proof.Matched, proof.Query)
		}
		for _, question := range out.Lost {
			fmt.Fprintf(a.out, "no longer answers: %s\n", question)
		}
		if out.Commit != "" {
			fmt.Fprintf(a.out, "%s: commit=%s published=%t\n", out.Status, out.Commit, out.Published)
			if out.PublishError != "" {
				fmt.Fprintln(a.stderr, out.PublishError)
			}
		} else if err == nil {
			fmt.Fprintln(a.out, out.Status)
		}
	}
	return err
}

func metadataFlags(flags *flag.FlagSet, c *knowledge.Change) {
	for _, key := range []string{"title", "domain", "project", "entity-type", "summary", "last-confirmed"} {
		key := key
		flags.Func(key, "set the page metadata", func(value string) error {
			field := key
			if key == "entity-type" {
				field = "entity_type"
			}
			if key == "last-confirmed" {
				field = "last_confirmed"
			}
			c.Set[field] = value
			return nil
		})
	}
	flags.Func("source", "record an evidence kind", func(value string) error {
		c.Add["source"] = append(c.Add["source"], value)
		return nil
	})
	for _, field := range []string{"alias", "topic", "relation"} {
		field := field
		flags.Func("add-"+field, "add a metadata value", func(value string) error {
			c.Add[field+"s"] = append(c.Add[field+"s"], value)
			return nil
		})
		flags.Func("remove-"+field, "remove a metadata value", func(value string) error {
			c.Remove[field+"s"] = append(c.Remove[field+"s"], value)
			return nil
		})
	}
}

func extractReplacement(args []string, replace *replacement) ([]string, error) {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if args[i] != "--replace" {
			continue
		}
		if i+2 >= len(args) || args[i+1] == "" {
			return nil, errUsage
		}
		replace.edits = append(replace.edits, knowledge.BodyEdit{Replace: args[i+1], With: args[i+2]})
		args = append(append([]string{}, args[:i]...), args[i+3:]...)
		i--
	}
	return args, nil
}

func (a application) readInput(name string, limit int64) ([]byte, error) {
	reader := a.in
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return nil, errors.New("could not open knowledge input")
		}
		defer f.Close()
		reader = f
	}
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("could not read bounded knowledge input")
	}
	return data, nil
}
