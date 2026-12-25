package knowledge

import (
	"bufio"
	"bytes"
	"math"
	"strconv"
	"strings"
	"sync"

	dictionary "github.com/lengzhao/jiebago/embed"
	"github.com/lengzhao/jiebago/finalseg"
)

type segmentDictionary struct {
	words      map[string]float64
	configured map[string]float64
	total      float64
}

var baseDictionary = sync.OnceValue(func() *segmentDictionary {
	out := &segmentDictionary{words: map[string]float64{}}
	scan := bufio.NewScanner(bytes.NewReader(dictionary.DictData))
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) < 2 {
			panic("invalid embedded segmentation dictionary")
		}
		frequency, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			panic("invalid embedded segmentation frequency")
		}
		word := fields[0]
		out.total += frequency
		out.words[word] = frequency
		for i := range word {
			if i > 0 {
				if _, present := out.words[word[:i]]; !present {
					out.words[word[:i]] = 0
				}
			}
		}
	}
	if scan.Err() != nil || out.total == 0 {
		panic("could not load the embedded segmentation dictionary")
	}
	return out
})

func configuredDictionary(words []string) *segmentDictionary {
	root := baseDictionary()
	d := &segmentDictionary{words: root.words, configured: map[string]float64{}, total: root.total}
	for _, word := range words {
		cut := d.cut(word, false)
		frequency := 1.0
		for _, piece := range cut {
			count, present := d.frequency(piece)
			if !present {
				count = 1
			}
			frequency *= count / d.total
		}
		current, present := d.frequency(word)
		if !present {
			current = 1
		}
		frequency = max(current, math.Trunc(d.total*frequency)+1)
		d.configured[word] = frequency
		d.total += frequency
		for i := range word {
			if i == 0 {
				continue
			}
			if _, present := d.frequency(word[:i]); !present {
				d.configured[word[:i]] = 0
			}
		}
	}
	return d
}

func (d *segmentDictionary) frequency(word string) (float64, bool) {
	if count, present := d.configured[word]; present {
		return count, true
	}
	count, present := d.words[word]
	return count, present
}

func eligibleRune(r rune) bool {
	return r >= '\u4e00' && r <= '\u9fd5' || asciiAlnum(r) || strings.ContainsRune("+#&._%-", r)
}

func asciiAlnum(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}

func (d *segmentDictionary) cut(text string, hmm bool) []string {
	chars := []rune(text)
	words := []string{}
	for i := 0; i < len(chars); {
		if !eligibleRune(chars[i]) {
			words = append(words, string(chars[i]))
			i++
			continue
		}
		end := i + 1
		for end < len(chars) && eligibleRune(chars[end]) {
			end++
		}
		words = append(words, d.cutBlock(chars[i:end], hmm)...)
		i = end
	}
	return words
}

func (d *segmentDictionary) cutBlock(chars []rune, hmm bool) []string {
	score := make([]float64, len(chars)+1)
	ends := make([]int, len(chars))
	mass := math.Log(d.total)
	for i := len(chars) - 1; i >= 0; i-- {
		best, end := math.Inf(-1), i+1
		for j := i + 1; j <= len(chars); j++ {
			count, known := d.frequency(string(chars[i:j]))
			if !known {
				break
			}
			if count == 0 {
				continue
			}
			value := math.Log(count) - mass + score[j]
			if value >= best {
				best, end = value, j
			}
		}
		if math.IsInf(best, -1) {
			best = -mass + score[i+1]
		}
		score[i], ends[i] = best, end
	}
	result := []string{}
	var buffer []rune
	flush := func() {
		if len(buffer) == 0 {
			return
		}
		text := string(buffer)
		known, _ := d.frequency(text)
		switch {
		case !hmm || len(buffer) == 1:
			result = append(result, text)
		case known > 0:
			for _, letter := range buffer {
				result = append(result, string(letter))
			}
		default:
			for word := range finalseg.Cut(text) {
				result = append(result, word)
			}
		}
		buffer = buffer[:0]
	}
	for i := 0; i < len(chars); {
		end := ends[i]
		if end == i+1 && (hmm || asciiAlnum(chars[i])) {
			buffer = append(buffer, chars[i])
		} else {
			flush()
			result = append(result, string(chars[i:end]))
		}
		i = end
	}
	flush()
	return result
}

func (d *segmentDictionary) searchWords(text string) []string {
	result := []string{}
	for _, word := range d.cut(text, true) {
		chars := []rune(word)
		for size := 2; size <= 3 && size < len(chars); size++ {
			for i := 0; i+size <= len(chars); i++ {
				term := string(chars[i : i+size])
				if value, _ := d.frequency(term); value > 0 {
					result = append(result, term)
				}
			}
		}
		result = append(result, word)
	}
	return result
}
