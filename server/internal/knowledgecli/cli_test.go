package knowledgecli

import (
	"flag"
	"io"
	"slices"
	"testing"
)

func TestParserAcceptsExistingInterspersedArguments(t *testing.T) {
	t.Parallel()
	flags := flag.NewFlagSet("search", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	top := flags.Int("top", 10, "")
	machine := flags.Bool("json", false, "")
	var domains []string
	multi(flags, "domain", "", &domains)
	args, err := parse(flags, []string{"--domain", "first", "example query", "--top", "8", "--domain=second", "--json"}, 1, 1)
	if err != nil || !slices.Equal(args, []string{"example query"}) || *top != 8 || !*machine || !slices.Equal(domains, []string{"first", "second"}) {
		t.Fatalf("parse: args=%v top=%d json=%t domains=%v err=%v", args, *top, *machine, domains, err)
	}
}
