package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var (
	identifierToken = lazyre.New(`(?i)\b([a-z0-9]+(?:[-_./][a-z0-9]+)+)`)
	errorCode       = lazyre.New(`\b[A-Z]{1,6}[0-9]{2,4}\b`)
	letterRun       = lazyre.New(`[A-Za-z][A-Za-z0-9]{5,}`)
)

// functionWords are the English words that ask and connect. They say nothing about a page, and in a
// store that is not mostly English prose they are rare, so a question would be ranked by its "should".
// A word that is somebody's or something's name is none of them: Will, May, CAN, did. Nor is any other
// short term: CI, S3, P0, Go.
var functionWords = wordSet(`
	am an and are as at be been but by could do does for from had has have he how if in into is it its me
	might must my no not of on or our should so than that the their them then there these they this those to
	up was we were what when where which while who whom whose why with would you your`)

func wordSet(text string) map[string]bool {
	words := map[string]bool{}
	for word := range strings.FieldsSeq(text) {
		words[word] = true
	}
	return words
}

type lexicon struct {
	domains     map[string][]string
	projects    map[string][]string
	terms       map[string]bool
	fingerprint string
	segment     func() *segmentDictionary
	observe     func(event, detail string) // set by tests
}

// finish derives the rest of a lexicon from its terms.
func (l *lexicon) finish() *lexicon {
	values := sortedKeys(l.terms)
	sum := sha256.Sum256([]byte(strings.Join(values, "\x00")))
	l.fingerprint = hex.EncodeToString(sum[:])
	if len(values) > 0 {
		l.segment = sync.OnceValue(func() *segmentDictionary { return configuredDictionary(values) })
	}
	return l
}

type vocabulary struct {
	Domains  map[string][]string `json:"domains"`
	Projects map[string][]string `json:"projects"`
	Terms    []string            `json:"terms"`
}

func (l *lexicon) encode() ([]byte, error) {
	return json.Marshal(vocabulary{Domains: l.domains, Projects: l.projects, Terms: sortedKeys(l.terms)})
}

func decodeLexicon(data []byte) (*lexicon, error) {
	var v vocabulary
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, errors.New("invalid knowledge index vocabulary")
	}
	l := &lexicon{domains: v.Domains, projects: v.Projects, terms: map[string]bool{}}
	for _, term := range v.Terms {
		l.terms[term] = true
	}
	return l.finish(), nil
}

// differs is the terms only one of two vocabularies has.
func (l *lexicon) differs(other *lexicon) []string {
	var terms []string
	for _, pair := range [][2]map[string]bool{{l.terms, other.terms}, {other.terms, l.terms}} {
		for term := range pair[0] {
			if !pair[1][term] {
				terms = append(terms, term)
			}
		}
	}
	return terms
}

func corpusLexicon(root *os.Root) (*lexicon, error) {
	l := &lexicon{domains: map[string][]string{}, projects: map[string][]string{}, terms: map[string]bool{}}
	add := func(values ...string) {
		for _, v := range values {
			v = strings.TrimSpace(v)
			if v != "" {
				l.terms[v] = true
			}
		}
	}
	rootDir := "knowledge_registry"
	raw, err := root.ReadFile(path.Join(rootDir, "tokenizer_terms.txt"))
	if err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if term := strings.TrimSpace(line); !strings.HasPrefix(term, "#") {
				add(term)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("could not read the configured tokenizer terms")
	}
	for _, group := range []string{"domains", "projects", "entities"} {
		dir := path.Join(rootDir, group)
		err := fs.WalkDir(root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				if name == dir && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return errors.New("could not scan the tokenizer registry")
			}
			if !d.Type().IsRegular() || path.Ext(name) != ".json" {
				return nil
			}
			data, err := root.ReadFile(name)
			var row struct {
				ID      string   `json:"entity_id"`
				Name    string   `json:"name"`
				Aliases []string `json:"aliases"`
				Project string   `json:"project"`
				Topics  []string `json:"topics"`
			}
			if err != nil || json.Unmarshal(data, &row) != nil {
				return errors.New("invalid tokenizer registry entry")
			}
			key := strings.TrimSuffix(path.Base(name), ".json")
			switch group {
			case "domains":
				l.domains[key] = append([]string{key}, row.Aliases...)
				add(l.domains[key]...)
			case "projects":
				l.projects[key] = append([]string{key}, row.Aliases...)
				add(l.projects[key]...)
			case "entities":
				add(row.ID, row.Name, row.Project)
				add(row.Aliases...)
				add(row.Topics...)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return l.finish(), nil
}

func terms(text string) []string { return (*lexicon)(nil).tokenize(text) }

func (l *lexicon) tokenize(text string) []string {
	if text == "" {
		return nil
	}
	dictionary := baseDictionary()
	if l != nil && l.segment != nil {
		dictionary = l.segment()
	}
	var result []string
	seen := map[string]bool{}
	add := func(term string) {
		term = strings.ToLower(term)
		if term != "" && !functionWords[term] && !seen[term] {
			seen[term] = true
			result = append(result, term)
		}
	}
	for _, word := range dictionary.searchWords(text) {
		word = strings.ToLower(strings.TrimSpace(word))
		// Punctuation is no term: a question mark would be the rarest word of its query.
		if meaningfulTerms(word) && (len(word) != 1 || numeric(word)) {
			add(word)
		}
	}
	for _, word := range letterRun.FindAllString(text, -1) {
		add(word)
	}
	for _, match := range identifierToken.FindAllStringSubmatch(text, -1) {
		add(match[1])
	}
	for _, code := range errorCode.FindAllString(text, -1) {
		add(code)
	}
	return result
}

func preserved(text string) map[string]bool {
	result := map[string]bool{}
	for _, match := range identifierToken.FindAllStringSubmatch(text, -1) {
		result[strings.ToLower(match[1])] = true
	}
	for _, code := range errorCode.FindAllString(text, -1) {
		result[strings.ToLower(code)] = true
	}
	return result
}

func meaningfulTerms(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}
