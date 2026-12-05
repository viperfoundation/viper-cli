// Package aipack is the Viper app's Qwen Pack Light (AIQwenPack.swift, AIViperGuides.swift, AIRetrieval) in Go:
// BM25 over the guide pages, a reranker score per page, the generator's retell; the models are passed in.
package aipack

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

//go:embed guides.json
var guidesJSON []byte

// Page is one guide page: id "<guide>:<n>", English and Russian text (the app's AIViperGuides.GuidePage).
type Page struct {
	ID, EN, RU string
	index      string // what BM25 reads; "" = Text()
}

// Text is what the reranker and BM25 read: both languages.
func (p Page) Text() string { return p.EN + "\n" + p.RU }

// Facts is the app's About Viper text, verbatim (AIViperGuides.facts).
const Facts = "Viper Messenger is a privacy-first, decentralized messaging app built on TON (The Open Network, formerly Telegram Open Network) technologies. " +
	"Viper Messenger was created by Maksim Chernyshov (по-русски: «Viper Messenger создал Максим Чернышов»). " +
	"It requires no phone number or email, uses a cryptographic key as your identity, supports end-to-end encryption, " +
	"P2P file sharing, and even works over Bluetooth when there is no internet access. " +
	"Messages and files travel over QUIC, through the relay or directly between phones. " +
	"It is on the App Store: https://apps.apple.com/us/app/viper-messenger/id6754181968"

var (
	pages   []Page
	byID    map[string]Page
	bm      bm25
	stopSet = map[string]bool{}
)

func init() {
	var g struct {
		Pages json.RawMessage   `json:"pages"`
		RU    map[string]string `json:"pages_ru"`
		Index map[string]string `json:"index"`
	}
	if err := json.Unmarshal(guidesJSON, &g); err != nil {
		panic("aipack: guides.json: " + err.Error())
	}
	for _, w := range strings.Fields("can make list будет сколько что как где the and for with viper какой можно ли или это are does how what my мой мои is in на по to of a") {
		stopSet[w] = true
	}
	en := map[string]string{}
	if err := json.Unmarshal(g.Pages, &en); err != nil {
		panic("aipack: guides.json: " + err.Error())
	}
	ids := orderedKeys(g.Pages) // the export's order is the app's: BM25 ties go to the earlier page
	byID = map[string]Page{}
	var docs [][]string
	for _, id := range ids {
		p := Page{ID: id, EN: en[id], RU: g.RU[id], index: g.Index[id]}
		pages = append(pages, p)
		byID[id] = p
		d := p.index
		if d == "" {
			d = p.Text()
		}
		docs = append(docs, tokens(d))
	}
	bm = newBM25(docs)
}

// Pages is every guide page in the pack's data.
func Pages() []Page { return pages }

// PageByID finds a page ("keys:0").
func PageByID(id string) (Page, bool) { p, ok := byID[id]; return p, ok }

// HasCyrillic: the question is Russian.
func HasCyrillic(s string) bool {
	for _, r := range strings.ToLower(s) {
		if (r >= 'а' && r <= 'я') || r == 'ё' {
			return true
		}
	}
	return false
}

// Words is AIViperGuides.words: content words (stop words out), each cut to 5 characters.
func Words(text string) map[string]bool {
	out := map[string]bool{}
	var cur []rune
	flush := func() {
		if w := string(cur); (len(cur) > 2 || w == "ai") && !stopSet[w] {
			if len(cur) > 5 {
				w = string(cur[:5])
			}
			out[w] = true
		}
		cur = cur[:0]
	}
	for _, r := range strings.ToLower(text) {
		if r == '@' || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'а' && r <= 'я') || r == 'ё' {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

var wordRE = regexp.MustCompile(`[\p{L}\p{M}\p{N}_]+`)

// tokens is langchain-gpt `tok`: \w+ lowercased, each cut to 5 characters.
func tokens(s string) []string {
	var out []string
	for _, w := range wordRE.FindAllString(strings.ToLower(s), -1) {
		if utf8.RuneCountInString(w) > 5 {
			w = string([]rune(w)[:5])
		}
		out = append(out, w)
	}
	return out
}

// bm25 is rank_bm25's BM25Okapi (k1 1.5, b 0.75, epsilon 0.25).
type bm25 struct {
	tf  []map[string]int
	ln  []float64
	avg float64
	idf map[string]float64
}

func newBM25(docs [][]string) bm25 {
	b := bm25{idf: map[string]float64{}}
	df := map[string]int{}
	var total float64
	for _, d := range docs {
		m := map[string]int{}
		for _, w := range d {
			m[w]++
		}
		b.tf = append(b.tf, m)
		b.ln = append(b.ln, float64(len(d)))
		total += float64(len(d))
		for w := range m {
			df[w]++
		}
	}
	b.avg = total / math.Max(1, float64(len(docs)))
	words := make([]string, 0, len(df))
	for w := range df {
		words = append(words, w)
	}
	sort.Strings(words) // a fixed summation order
	n, sum := float64(len(docs)), 0.0
	var neg []string
	for _, w := range words {
		v := math.Log((n - float64(df[w]) + 0.5) / (float64(df[w]) + 0.5))
		b.idf[w] = v
		sum += v
		if v < 0 {
			neg = append(neg, w)
		}
	}
	floor := 0.25 * sum / math.Max(1, float64(len(b.idf)))
	for _, w := range neg {
		b.idf[w] = floor
	}
	return b
}

func (b bm25) scores(q []string) []float64 {
	out := make([]float64, len(b.tf))
	for i := range b.tf {
		for _, w := range q {
			f := float64(b.tf[i][w])
			out[i] += b.idf[w] * f * 2.5 / (f + 1.5*(1-0.75+0.75*b.ln[i]/b.avg))
		}
	}
	return out
}

// TopPages is the `k` best pages for a question (BM25 top-8 in the app), ties to the earlier page.
func TopPages(question string, k int) []Page {
	s := bm.scores(tokens(question))
	idx := make([]int, len(pages))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return s[idx[a]] > s[idx[b]] })
	if k > len(idx) {
		k = len(idx)
	}
	out := make([]Page, k)
	for i := 0; i < k; i++ {
		out[i] = pages[idx[i]]
	}
	return out
}

// orderedKeys lists a JSON object's keys in file order.
func orderedKeys(raw json.RawMessage) []string {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.Token() // {
	var keys []string
	for d.More() {
		k, _ := d.Token()
		keys = append(keys, k.(string))
		var skip json.RawMessage
		d.Decode(&skip)
	}
	return keys
}

// Index is BM25 over any texts (the memory bank, user notes), content words only (stop words out).
type Index struct{ b bm25 }

func content(s string) []string {
	var out []string
	for _, w := range tokens(s) {
		if !stopSet[w] {
			out = append(out, w)
		}
	}
	return out
}

func NewIndex(texts []string) *Index {
	docs := make([][]string, len(texts))
	for i, t := range texts {
		docs[i] = content(t)
	}
	return &Index{newBM25(docs)}
}

// Rank lists the indexes of the texts that contain a word of q, best first, ties to the earlier text.
func (x *Index) Rank(q string) []int {
	qt := content(q)
	s := x.b.scores(qt)
	var idx []int
	for i := range s {
		for _, w := range qt { // a word in common counts even when its idf is 0 (a tiny corpus)
			if x.b.tf[i][w] > 0 {
				idx = append(idx, i)
				break
			}
		}
	}
	sort.SliceStable(idx, func(a, b int) bool { return s[idx[a]] > s[idx[b]] })
	return idx
}
