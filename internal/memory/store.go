package memory

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

// The shared bank file (the Viper app reads and writes exactly this; keep the field names).
const (
	FormatMemory    = "viper-memory-bank"
	FormatKnowledge = "viper-knowledge-bank"
	Version         = 1
	BankID          = "viper"
	LearnedTop      = 5 // a learned memory rides along only when recall puts it this high among all memories
)

type BankInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Mission string `json:"mission"`
}
type Doc struct {
	ID   string   `json:"id"`
	Text string   `json:"text"`
	Tags []string `json:"tags"`
}
type Unit struct {
	ID          string   `json:"id"`
	Text        string   `json:"text"`
	Kind        string   `json:"kind"` // world | experience | observation
	DocumentID  string   `json:"document_id"`
	Tags        []string `json:"tags"`
	Entities    []string `json:"entities"`
	MentionedAt string   `json:"mentioned_at,omitempty"`
}
type Entity struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Mentions int    `json:"mentions"`
}
type Link struct {
	Source string  `json:"source"`
	Target string  `json:"target"`
	Type   string  `json:"type"`
	Weight float64 `json:"weight"`
}
type File struct {
	Format    string   `json:"format"`
	Version   int      `json:"version"`
	Bank      BankInfo `json:"bank"`
	Documents []Doc    `json:"documents"`
	Units     []Unit   `json:"units"`
	Entities  []Entity `json:"entities"`
	Links     []Link   `json:"links"`
}

// Store is the bank "viper": the guide pages (world units, built from the pack, never stored or exported) plus what
// was learned and imported, and the knowledge bank of the user's own documents.
type Store struct {
	docs  []Doc
	units []Unit
	ents  []Entity
	links []Link
	know  []Doc
}

func New() *Store { return &Store{} }

func hasTag(t []string, x string) bool {
	for _, y := range t {
		if y == x {
			return true
		}
	}
	return false
}

var guideUnits = func() (us []Unit) {
	for _, p := range aipack.Pages() {
		us = append(us, Unit{ID: p.ID, Text: p.Text(), Kind: "world", DocumentID: p.ID, Tags: []string{"guide"}, Entities: []string{}})
	}
	return
}()

var guideIDs = func() map[string]bool {
	m := map[string]bool{}
	for _, u := range guideUnits {
		m[u.ID] = true
	}
	return m
}()

// Units is the whole bank: guide pages first, then the learned and imported ones.
func (s *Store) Units() []Unit { return append(append([]Unit{}, guideUnits...), s.units...) }
func (s *Store) Links() []Link { return append([]Link{}, s.links...) }
func (s *Store) Knowledge() []Doc {
	return append([]Doc{}, s.know...)
}

func (s *Store) unit(id string) (Unit, bool) {
	for _, u := range s.Units() {
		if u.ID == id {
			return u, true
		}
	}
	return Unit{}, false
}

type Counts struct {
	World, Experience, Observation, Learned, Documents, Links, Entities, Knowledge int
}

func (s *Store) Counts() Counts {
	c := Counts{Documents: len(guideUnits) + len(s.docs), Links: len(s.links), Entities: len(s.ents), Knowledge: len(s.know)}
	for _, u := range s.Units() {
		switch u.Kind {
		case "world":
			c.World++
		case "experience":
			c.Experience++
		default:
			c.Observation++
		}
		if hasTag(u.Tags, "learned") {
			c.Learned++
		}
	}
	return c
}

// Retain keeps a checked reflection as one experience memory, linked ("derived") to every page it was checked against.
func (s *Store) Retain(r Result, now time.Time) string {
	b := make([]byte, 4)
	rand.Read(b)
	id := "learned:" + hex.EncodeToString(b)
	title, text := Item(r)
	t := title + "\n" + text
	s.docs = append(s.docs, Doc{ID: id, Text: t, Tags: []string{"learned"}})
	s.units = append(s.units, Unit{ID: id, Text: t, Kind: "experience", DocumentID: id, Tags: []string{"learned"}, Entities: []string{},
		MentionedAt: now.UTC().Format(time.RFC3339)})
	for _, src := range r.Sources {
		s.links = append(s.links, Link{Source: id, Target: src, Type: "derived", Weight: 1})
	}
	return id
}

// Forget deletes one learned memory with its document and links. Guide pages cannot be forgotten.
func (s *Store) Forget(id string) error {
	i := -1
	for j, u := range s.units {
		if u.ID == id && hasTag(u.Tags, "learned") {
			i = j
		}
	}
	if i < 0 {
		return fmt.Errorf("%q is not a learned memory (see /memory, /recall)", id)
	}
	doc := s.units[i].DocumentID
	s.units = append(s.units[:i], s.units[i+1:]...)
	s.docs = filterDocs(s.docs, func(d Doc) bool { return d.ID != doc })
	kept := s.links[:0]
	for _, l := range s.links {
		if l.Source != id && l.Target != id {
			kept = append(kept, l)
		}
	}
	s.links = kept
	return nil
}

func filterDocs(d []Doc, keep func(Doc) bool) (out []Doc) {
	for _, x := range d {
		if keep(x) {
			out = append(out, x)
		}
	}
	return
}

// ---- recall: words + graph, fused by reciprocal rank (k = 60) ----

type Hit struct {
	Unit  Unit
	Score float64
	Ways  map[string]bool
}

// GraphLinks are the link types the graph way spreads over.
var GraphLinks = map[string]bool{"semantic": true, "entity": true, "caused_by": true, "derived": true}

// Recall ranks the whole bank for a question.
// shortcut: no meaning (embedding) or rerank way in the CLI; the app has them as optional closures. Add them when a pack ships an embedder.
func (s *Store) Recall(q string, limit int) []Hit {
	units := s.Units()
	texts := make([]string, len(units))
	for i, u := range units {
		texts[i] = u.Text
	}
	var words []string
	for _, i := range aipack.NewIndex(texts).Rank(q) {
		if len(words) < 50 {
			words = append(words, units[i].ID)
		}
	}
	nb := map[string][]struct {
		id string
		w  float64
	}{}
	for _, l := range s.links {
		if GraphLinks[l.Type] {
			nb[l.Source] = append(nb[l.Source], struct {
				id string
				w  float64
			}{l.Target, l.Weight})
			nb[l.Target] = append(nb[l.Target], struct {
				id string
				w  float64
			}{l.Source, l.Weight})
		}
	}
	seeds := words
	if len(seeds) > 10 {
		seeds = seeds[:10]
	}
	isSeed := map[string]bool{}
	for _, x := range seeds {
		isSeed[x] = true
	}
	gs := map[string]float64{}
	for rank, sd := range seeds {
		for _, n := range nb[sd] {
			if !isSeed[n.id] {
				gs[n.id] += max(n.w, 0.1) / float64(rank+1)
			}
		}
	}
	graph := topKeys(gs, 50)
	fused := map[string]float64{}
	ways := map[string]map[string]bool{}
	for _, w := range []struct {
		name string
		list []string
	}{{"words", words}, {"graph", graph}} {
		for i, id := range w.list {
			fused[id] += 1 / (60 + float64(i+1))
			if ways[id] == nil {
				ways[id] = map[string]bool{}
			}
			ways[id][w.name] = true
		}
	}
	byID := map[string]Unit{}
	for _, u := range units {
		byID[u.ID] = u
	}
	var out []Hit
	for _, id := range topKeys(fused, limit) {
		if u, ok := byID[id]; ok {
			out = append(out, Hit{u, fused[id], ways[id]})
		}
	}
	return out
}

func topKeys(m map[string]float64, k int) []string {
	keys := make([]string, 0, len(m))
	for id := range m {
		keys = append(keys, id)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > k {
		keys = keys[:k]
	}
	return keys
}

// Learned: the learned memories that recall ranks within the top LearnedTop of the whole bank.
func (s *Store) Learned(q string) (out []Unit) {
	for _, h := range s.Recall(q, LearnedTop) {
		if h.Unit.Kind == "experience" {
			out = append(out, h.Unit)
		}
	}
	return
}

// ---- knowledge bank: the user's own documents, searched by passage ----

// Passage is one paragraph of a knowledge document; Guide = of the built-in guide pages (kb "viper-guides-kb").
type Passage struct {
	ID, Text string
	Guide    bool
}

func passages(docs []Doc) (out []Passage) {
	for _, d := range docs {
		n := 0
		for _, p := range strings.Split(strings.ReplaceAll(d.Text, "\r\n", "\n"), "\n\n") {
			if p = strings.TrimSpace(p); p != "" {
				n++
				out = append(out, Passage{ID: fmt.Sprintf("%s#%d", d.ID, n), Text: p})
			}
		}
	}
	return
}

// AddKnowledge keeps a text verbatim as one document (same text, same id); returns the id.
func (s *Store) AddKnowledge(text string) string {
	sum := sha256.Sum256([]byte(text))
	id := "note:" + hex.EncodeToString(sum[:4])
	for _, d := range s.know {
		if d.ID == id {
			return id
		}
	}
	s.know = append(s.know, Doc{ID: id, Text: text, Tags: []string{"knowledge"}})
	return id
}

// Passages: the k best passages of the knowledge documents for a question (BM25; a passage must share a word).
func (s *Store) Passages(q string, k int) []Passage {
	ps := passages(s.know)
	texts := make([]string, len(ps))
	for i, p := range ps {
		texts[i] = p.Text
	}
	var out []Passage
	for _, i := range aipack.NewIndex(texts).Rank(q) {
		if len(out) < k {
			out = append(out, ps[i])
		}
	}
	return out
}

// Display names of the two banks, as the app shows them: the memory bank (id "viper" in files) and the knowledge bank.
const (
	MemoryBankName    = "viper-guides"
	KnowledgeBankName = "viper-guides-kb"
)

// guideDocs are the knowledge bank's built-in documents: every guide page, English then Russian paragraph (the same
// documents as the server's viper-guides-kb). Never stored, never exported.
var guideDocs = func() (out []Doc) {
	for _, p := range aipack.Pages() {
		out = append(out, Doc{ID: p.ID, Text: p.EN + "\n\n" + p.RU, Tags: []string{"guide"}})
	}
	return
}()

var guidePassages = func() (out []Passage) {
	for _, p := range passages(guideDocs) {
		p.Guide = true
		out = append(out, p)
	}
	return
}()

// KnowledgeDocs: your documents first (newest first), then the guide pages.
func (s *Store) KnowledgeDocs() []Doc {
	var out []Doc
	for i := len(s.know) - 1; i >= 0; i-- {
		out = append(out, s.know[i])
	}
	return append(out, guideDocs...)
}

// AllPassages: the k best passages of the whole knowledge bank (guide pages and your documents) for a question. A
// Russian question gets Russian passages only (the English halves of the guide pages are left out).
func (s *Store) AllPassages(q string, k int) []Passage {
	ps := append(append([]Passage{}, passages(s.know)...), guidePassages...)
	texts := make([]string, len(ps))
	for i, p := range ps {
		texts[i] = p.Text
	}
	ru := aipack.HasCyrillic(q)
	var out []Passage
	for _, i := range aipack.NewIndex(texts).Rank(q) {
		if len(out) < k && (!ru || !ps[i].Guide || aipack.HasCyrillic(ps[i].Text)) {
			out = append(out, ps[i])
		}
	}
	return out
}

// Block is the knowledge an answer gets, as the app builds it: learned memories first, then the best guide pages of
// the knowledge bank, then your own notes. "" when there is none.
func (s *Store) Block(q string) string {
	var parts []string
	if l := s.Learned(q); len(l) > 0 {
		var t []string
		for _, u := range l {
			t = append(t, u.Text)
		}
		parts = append(parts, "Learned (from earlier questions, checked against the guide pages):\n"+strings.Join(t, "\n\n"))
	}
	var guides, notes []string
	for _, p := range s.AllPassages(q, 12) {
		if id, _, _ := strings.Cut(p.ID, "#"); p.Guide && len(guides) < 4 {
			guides = append(guides, "["+id+"] "+firstRunes(p.Text, 1200))
		} else if !p.Guide && len(notes) < 3 {
			notes = append(notes, firstRunes(p.Text, 1200))
		}
	}
	if len(guides) > 0 {
		parts = append(parts, "Guide pages:\n"+strings.Join(guides, "\n\n"))
	}
	if len(notes) > 0 {
		parts = append(parts, "Your notes:\n"+strings.Join(notes, "\n\n"))
	}
	return strings.Join(parts, "\n\n")
}

func firstRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---- export / import ----

func notNil[T any](x []T) []T {
	if x == nil {
		return []T{}
	}
	return x
}

func (s *Store) file() File {
	f := File{Format: FormatMemory, Version: Version,
		Bank: BankInfo{BankID, "Viper", "What AI Chat knows and has learned"}}
	f.Documents, f.Units, f.Entities, f.Links = notNil(s.docs), notNil(s.units), notNil(s.ents), notNil(s.links)
	return f
}

// Export is the whole bank (guide pages left out: every client has them), or one document with its units and their links.
func (s *Store) Export(docID string) ([]byte, error) {
	f := s.file()
	if docID != "" {
		var one File = File{Format: f.Format, Version: f.Version, Bank: f.Bank, Documents: []Doc{}, Units: []Unit{}, Entities: []Entity{}, Links: []Link{}}
		for _, d := range f.Documents {
			if d.ID == docID {
				one.Documents = append(one.Documents, d)
			}
		}
		if len(one.Documents) == 0 {
			return nil, fmt.Errorf("no document %q in the bank (guide pages are not exported)", docID)
		}
		in := map[string]bool{}
		for _, u := range f.Units {
			if u.DocumentID == docID {
				one.Units = append(one.Units, u)
				in[u.ID] = true
			}
		}
		for _, l := range f.Links {
			if in[l.Source] || in[l.Target] {
				one.Links = append(one.Links, l)
			}
		}
		f = one
	}
	return json.MarshalIndent(f, "", " ")
}

// ImportResult: what a merge added; Guides = guide pages in the file that are the same as this client's own (not an import).
type ImportResult struct{ Documents, Units, Entities, Links, Skipped, Guides int }

const maxText = 20000

// clean drops control characters (a terminal would act on them) and caps the length: imported files are not trusted.
func clean1(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, s)
	return firstRunes(s, n)
}

func cleanTags(t []string) []string {
	out := []string{}
	for _, x := range t {
		out = append(out, clean1(x, 40))
	}
	return out
}

func parse(b []byte, format string) (File, error) {
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("not a bank file: %v", err)
	}
	if f.Format != format {
		return f, fmt.Errorf("format %q, want %q", f.Format, format)
	}
	if f.Version != Version {
		return f, fmt.Errorf("version %d is not supported (this client reads %d)", f.Version, Version)
	}
	return f, nil
}

// Import merges a memory bank file: documents, units, entities and links with new ids are added, known ones skipped.
func (s *Store) Import(b []byte) (ImportResult, error) {
	var r ImportResult
	f, err := parse(b, FormatMemory)
	if err != nil {
		return r, err
	}
	docs := map[string]bool{}
	for _, d := range s.docs {
		docs[d.ID] = true
	}
	for id := range guideIDs {
		docs[id] = true
	}
	for _, d := range f.Documents {
		d.ID = clean1(d.ID, 80)
		if hasTag(d.Tags, "guide") && sameGuide(d.ID, d.Text) {
			r.Guides++ // the bank starts from this client's own guide pages: the same ones in a file change nothing
			continue
		}
		if d.ID == "" || docs[d.ID] || hasTag(d.Tags, "guide") {
			r.Skipped++
			continue
		}
		docs[d.ID] = true
		s.docs = append(s.docs, Doc{d.ID, clean1(d.Text, maxText), cleanTags(d.Tags)})
		r.Documents++
	}
	for _, u := range f.Units {
		u.ID = clean1(u.ID, 80)
		if hasTag(u.Tags, "guide") && sameGuide(u.ID, u.Text) {
			continue
		}
		_, known := s.unit(u.ID)
		if u.ID == "" || known || hasTag(u.Tags, "guide") || !docs[u.DocumentID] || !hasTag([]string{"world", "experience", "observation"}, u.Kind) {
			r.Skipped++
			continue
		}
		s.units = append(s.units, Unit{u.ID, clean1(u.Text, maxText), u.Kind, u.DocumentID, cleanTags(u.Tags), cleanTags(u.Entities), clean1(u.MentionedAt, 40)})
		r.Units++
	}
	haveE := map[string]bool{}
	for _, e := range s.ents {
		haveE[e.ID] = true
	}
	for _, e := range f.Entities {
		e.ID = clean1(e.ID, 80)
		if e.ID == "" || haveE[e.ID] {
			r.Skipped++
			continue
		}
		haveE[e.ID] = true
		s.ents = append(s.ents, Entity{e.ID, clean1(e.Name, 200), e.Mentions})
		r.Entities++
	}
	haveL := map[Link]bool{}
	for _, l := range s.links {
		l.Weight = 0
		haveL[l] = true
	}
	for _, l := range f.Links {
		l.Source, l.Target, l.Type = clean1(l.Source, 80), clean1(l.Target, 80), clean1(l.Type, 40)
		key := Link{l.Source, l.Target, l.Type, 0}
		_, a := s.unit(l.Source)
		_, c := s.unit(l.Target)
		if haveL[key] || !a || !c {
			r.Skipped++
			continue
		}
		haveL[key] = true
		s.links = append(s.links, l)
		r.Links++
	}
	return r, nil
}

func (s *Store) ExportKnowledge() ([]byte, error) {
	f := File{Format: FormatKnowledge, Version: Version, Bank: BankInfo{"knowledge", "Knowledge", "The user's own documents"},
		Documents: notNil(s.know), Units: []Unit{}, Entities: []Entity{}, Links: []Link{}}
	return json.MarshalIndent(f, "", " ")
}

// ImportKnowledge adds the documents with new ids (passages are derived, not stored); returns how many were added.
func (s *Store) ImportKnowledge(b []byte) (int, error) {
	n, _, err := s.ImportKnowledgeFull(b)
	return n, err
}

// ImportKnowledgeFull is ImportKnowledge that also says how many documents were this client's own guide pages
// (the server's viper-guides-kb is those: nothing to add).
func (s *Store) ImportKnowledgeFull(b []byte) (added, guides int, err error) {
	f, err := parse(b, FormatKnowledge)
	if err != nil {
		return 0, 0, err
	}
	have := map[string]bool{}
	for _, d := range s.know {
		have[d.ID] = true
	}
	for _, d := range f.Documents {
		d.ID = clean1(d.ID, 80)
		if sameGuide(d.ID, d.Text) {
			guides++
			continue
		}
		if d.ID == "" || have[d.ID] || guideIDs[d.ID] {
			continue
		}
		have[d.ID] = true
		s.know = append(s.know, Doc{d.ID, clean1(d.Text, 200000), cleanTags(d.Tags)})
		added++
	}
	return added, guides, nil
}

// ---- persistence (the caller encrypts) ----

type saved struct {
	Memory    File  `json:"memory"`
	Knowledge []Doc `json:"knowledge"`
}

func (s *Store) Marshal() ([]byte, error) { return json.Marshal(saved{s.file(), notNil(s.know)}) }

func (s *Store) Unmarshal(b []byte) error {
	var v saved
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Memory.Format != FormatMemory {
		return errors.New("not a memory file")
	}
	s.docs, s.units, s.ents, s.links, s.know = v.Memory.Documents, v.Memory.Units, v.Memory.Entities, v.Memory.Links, v.Knowledge
	return nil
}

// sameGuide: id is one of this client's guide pages and text is its text (white space aside).
func sameGuide(id, text string) bool {
	if !guideIDs[id] {
		return false
	}
	for _, u := range guideUnits {
		if u.ID == id {
			return strings.Join(strings.Fields(u.Text), " ") == strings.Join(strings.Fields(text), " ")
		}
	}
	return false
}
