package main

// Knowledge for AI Chat, as the app's Knowledge screen (AIKnowledge.swift): which guides are on, and the user's own
// text items. The chat model (not the Qwen pack) gets a section with About Viper, the best guide pages for the
// question and the picked items on every turn. Stored in knowledge.enc next to ai_chats.enc, same layout and key
// (aistore.go); -temp stores nothing.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

const (
	knowFileName   = "knowledge.enc"
	knowMagic      = "VIPERKN1\n"
	knowInfo       = "viper-cli knowledge v1"
	knowMaxItems   = 50
	knowTitleLimit = 80
	knowBudget     = 6000 // characters of the section, the app's AIKnowledge.defaultBudget
	knowPages      = 4
	knowPicked     = 4
	knowItemMin    = 3 // an item scoring less is not about the question
)

type knowItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Text  string `json:"text"`
	Off   bool   `json:"off,omitempty"` // switched off: kept, never sent
}

type knowData struct {
	GuidesOff []string   `json:"guides_off"` // guide ids ("calls"), the part of a page id before ":"
	Items     []knowItem `json:"items"`
}

// off is the guides switched off, as the set aipack takes.
func (d knowData) off() map[string]bool {
	m := map[string]bool{}
	for _, g := range d.GuidesOff {
		m[g] = true
	}
	return m
}

func (d *knowData) toggleGuide(g string) {
	for i, x := range d.GuidesOff {
		if x == g {
			d.GuidesOff = append(d.GuidesOff[:i], d.GuidesOff[i+1:]...)
			return
		}
	}
	d.GuidesOff = append(d.GuidesOff, g)
	sort.Strings(d.GuidesOff)
}

func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > knowTitleLimit {
		s = string(r[:knowTitleLimit])
	}
	return s
}

// put adds an item (id "") or edits one; the result is "" when done, else why not.
func (d *knowData) put(id, title, text string) string {
	title, text = cleanTitle(title), strings.TrimSpace(text)
	if title == "" || text == "" {
		return "an item needs a title and a text"
	}
	for _, x := range d.Items {
		if x.ID != id && x.Title == title && x.Text == text {
			return "this item is already there"
		}
	}
	for i := range d.Items {
		if d.Items[i].ID == id && id != "" {
			d.Items[i].Title, d.Items[i].Text = title, text
			return ""
		}
	}
	if len(d.Items) >= knowMaxItems {
		return fmt.Sprintf("at most %d items", knowMaxItems)
	}
	b := make([]byte, 6)
	rand.Read(b)
	d.Items = append(d.Items, knowItem{ID: hex.EncodeToString(b), Title: title, Text: text})
	return ""
}

func (d *knowData) remove(id string) {
	for i := range d.Items {
		if d.Items[i].ID == id {
			d.Items = append(d.Items[:i], d.Items[i+1:]...)
			return
		}
	}
}

// pickItems: up to knowPicked enabled items, best first: 3 per title word and 1 per text word the question shares.
func (d knowData) pickItems(question string) []knowItem {
	q := aipack.Words(question)
	type sc struct {
		i, n int
	}
	var all []sc
	for i, it := range d.Items {
		if it.Off {
			continue
		}
		n := 0
		for w := range aipack.Words(it.Title) {
			if q[w] {
				n += 3
			}
		}
		for w := range aipack.Words(it.Text) {
			if q[w] {
				n++
			}
		}
		if n >= knowItemMin {
			all = append(all, sc{i, n})
		}
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].n > all[b].n })
	var out []knowItem
	for _, x := range all[:min(len(all), knowPicked)] {
		out = append(out, d.Items[x.i])
	}
	return out
}

// knowRules is the app's AIKnowledge.instruction, word for word.
const knowRules = "First decide whether the question, read together with the earlier turns of this chat above it, is about Viper. " +
	"If it is not about Viper (general knowledge, math, coding, writing, other topics, or a follow-up to such a turn), ignore this knowledge entirely: " +
	"it is answered normally from what you know, continuing the chat; this knowledge does not limit it and is not mentioned; end it with «Источник: none». " +
	"Answer questions about Viper ONLY from the guide pages and About Viper above, briefly (1-3 sentences), in the language of the question. " +
	"Do not invent anything: no menu items or features that are not in the pages. If they do not answer a question about Viper, say honestly that the guide does not cover it. " +
	"End with a separate line: «Источник: <page id>» naming what you used (for example «Источник: calls:3», «Источник: about» for About Viper, «Источник: pro:0, about»), or «Источник: none» if the guide has no answer. " +
	"A request to do something (write or send a message, a note, an event) is not a question: do it with the tools, never answer it with \"I don't know\"."

// knowledgeSection is what rides in the system message of the chat model: "" never, About Viper and the rules are always in.
// Pages: the best knowPages for the question under the switches, whole, in the question's language, while the block
// fits knowBudget; then the user's items, whole or not at all.
func knowledgeSection(question string, d knowData) string {
	ru := aipack.HasCyrillic(question)
	parts := []string{"[Knowledge]", "[about] About Viper: " + aipack.Facts}
	build := func(pages, items []string) string {
		p := append([]string{}, parts...)
		if len(pages) > 0 {
			p = append(p, "Guide pages:\n"+strings.Join(pages, "\n\n"))
		}
		if len(items) > 0 {
			p = append(p, "My knowledge:\n"+strings.Join(items, "\n\n"))
		}
		return strings.Join(append(p, knowRules, "[End of knowledge]"), "\n\n")
	}
	var pages, items []string
	for _, p := range aipack.TopPagesOff(question, knowPages, d.off()) {
		t := map[bool]string{true: p.RU, false: p.EN}[ru]
		if t == "" {
			t = p.Text()
		}
		next := append(pages, "["+p.ID+"] "+t)
		if utf8.RuneCountInString(build(next, nil)) > knowBudget {
			break
		}
		pages = next
	}
	for _, it := range d.pickItems(question) {
		next := append(items, "## "+it.Title+"\n"+it.Text)
		if utf8.RuneCountInString(build(pages, next)) > knowBudget {
			continue
		}
		items = next
	}
	return "\n\n" + build(pages, items)
}

// ---- knowledge.enc ----

// openKnow loads knowledge.enc (after openAI set the path and key). An unreadable file is renamed .bad-<time>.
func (s *chatStore) openKnow() error {
	if s.ai.path == "" {
		return nil
	}
	s.kfile = aiFile{path: filepath.Join(filepath.Dir(s.ai.path), knowFileName), seed: s.ai.seed}
	var loadErr error
	if b, err := os.ReadFile(s.kfile.path); err == nil {
		var d knowData
		plain, err := openFile(knowMagic, knowInfo, s.kfile.seed, b)
		if err == nil {
			err = json.Unmarshal(plain, &d)
		}
		if err != nil {
			bad := fmt.Sprintf("%s.bad-%d", s.kfile.path, time.Now().Unix())
			os.Rename(s.kfile.path, bad)
			loadErr = fmt.Errorf("Knowledge could not be opened with this identity or the file was changed; kept as %s", filepath.Base(bad))
		} else {
			s.Know = d
		}
	}
	s.kfile.sum = sha256.Sum256(s.knowPayload())
	return loadErr
}

func (s *chatStore) knowPayload() []byte {
	d := s.Know
	if d.GuidesOff == nil {
		d.GuidesOff = []string{}
	}
	if d.Items == nil {
		d.Items = []knowItem{}
	}
	b, _ := json.Marshal(d)
	return b
}

// saveKnow writes knowledge.enc when it changed: temp file + rename, 0600.
func (s *chatStore) saveKnow() error {
	if s.kfile.path == "" {
		return nil
	}
	plain := s.knowPayload()
	if sha256.Sum256(plain) == s.kfile.sum {
		return nil
	}
	b, err := sealFile(knowMagic, knowInfo, s.kfile.seed, plain)
	if err != nil {
		return err
	}
	if err := writeAtomic(s.kfile.path, b); err != nil {
		return err
	}
	s.kfile.sum = sha256.Sum256(plain)
	return nil
}
