// Package memory is the app's Hindsight flow (AIReflect, AIMemoryLearn, AIMemoryRecall, AIMemoryStore in Swift) in Go:
// reflect (think, find pages, answer, code check), remember (keep a checked answer as one linked memory), recall
// (words + graph, fused by reciprocal rank), and the shared bank file. The model is a passed-in function.
package memory

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

const (
	NotInGuidesMark = "NOT IN THE GUIDES"
	maxPages        = 6
)

// Result is one reflection.
type Result struct {
	Question    string
	Guides      []string // titles the model named
	Phrases     []string
	Pages       []string
	Answer      string
	Sources     []string
	Unsupported []string // named menus/buttons that no found page contains
	NotInGuides bool
}

// CanKeep: sources, nothing unsupported, not NOT-IN-THE-GUIDES, and at least one named menu or step.
func (r Result) CanKeep() bool {
	return !r.NotInGuides && len(r.Unsupported) == 0 && len(r.Sources) > 0 && len(Claims(r.Answer)) > 0
}

type guide struct{ id, en, ru string }

// guideList is derived from the pages: "Title › Page. text" names the guide of "<id>:<n>"; "guides" is the catalog.
var guideList = func() (out []guide) {
	seen := map[string]bool{}
	for _, p := range aipack.Pages() {
		id, _, _ := strings.Cut(p.ID, ":")
		if id == "guides" || seen[id] {
			continue
		}
		seen[id] = true
		en, _, _ := strings.Cut(p.EN, " › ")
		ru, _, _ := strings.Cut(p.RU, " › ")
		out = append(out, guide{id, en, ru})
	}
	return
}()

func ThinkPrompt(q string) string {
	cat, _ := aipack.PageByID("guides:0")
	return "A user of the Viper messenger app asks: " + q + "\n" +
		"The app's help guides may describe the answer in other words than the question uses (for example \"block someone\" " +
		"may be written as \"ignore list\"). These are all the guides:\n" + cat.EN + "\n\n" +
		"Think which of these features could solve it, even if its guide never names the user's goal. Write the first " +
		"line as: Guides: <1 or 2 guide names from the list>. Then write 6 short search phrases a guide page answering it " +
		"would contain: 4 in English, 2 in Russian. One per line, nothing else."
}

func AnswerPrompt(q string, pages []aipack.Page, ru bool) string {
	var b []string
	for _, p := range pages {
		t := p.EN
		if ru {
			t = p.RU
		}
		b = append(b, "["+p.ID+"] "+t)
	}
	return "Answer the question using ONLY the Viper guide pages below, in the language of the question. The pages may " +
		"never name the user's goal: if what they describe reaches it, put those facts together and explain how, step " +
		"by step. Name every menu, button and step exactly as the pages write them, in «» quotes. Do not add steps the " +
		"pages do not have. Only if nothing on the pages helps, write exactly: " + NotInGuidesMark + ". End with one line: " +
		"Sources: <the page ids you used>.\n\nQuestion: " + q + "\n\nGuide pages:\n" + strings.Join(b, "\n\n")
}

func FixPrompt(answer string, unsupported []string) string {
	var q []string
	for _, u := range unsupported {
		q = append(q, "«"+u+"»")
	}
	return "These are not in the guide pages: " + strings.Join(q, ", ") + ".\n" +
		"Rewrite your answer without them, using only what the pages say. Keep the last line: Sources: <page ids>.\n\nYour answer:\n" + answer
}

// GuidesNamed: the guide ids the think step names on its "Guides:" line, in the order named; a title or its head
// before ":" (4+ characters) matches.
func GuidesNamed(raw string) []string {
	var line string
	for _, l := range strings.Split(raw, "\n") {
		if strings.Contains(strings.ToLower(l), "guides:") {
			line = l
			break
		}
	}
	if line == "" {
		return nil
	}
	named := Norm(line)
	type at struct {
		id  string
		pos int
	}
	var found []at
	for _, g := range guideList {
		head, _, _ := strings.Cut(g.en, ":")
		pos := strings.Index(named, Norm(g.en))
		if pos < 0 && len([]rune(head)) >= 4 {
			pos = strings.Index(named, Norm(head))
		}
		if pos >= 0 {
			found = append(found, at{g.id, pos})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].pos < found[j].pos })
	var out []string
	for _, f := range found {
		out = append(out, f.id)
	}
	return out
}

var listMark = regexp.MustCompile(`^([-*•]|\d+[.)])\s*`)

// Phrases: one per line, list marks and quotes stripped, at most 8.
func Phrases(raw string) []string {
	var out []string
	for _, l := range strings.Split(raw, "\n") {
		if strings.Contains(strings.ToLower(l), "guides:") {
			continue
		}
		p := listMark.ReplaceAllString(strings.TrimSpace(l), "")
		p = strings.Trim(p, "\"'«»“” ")
		if p != "" && len([]rune(p)) <= 80 {
			out = append(out, p)
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// Pages: the 2 best pages of each (at most 2) guide the model named come first; then guide pages for the question and
// every phrase, fused by reciprocal rank (k = 60); at most 6.
func Pages(q string, phrases, guides []string) []aipack.Page {
	if len(guides) > 2 {
		guides = guides[:2]
	}
	ranked := aipack.TopPages(strings.Join(append([]string{q}, phrases...), " "), len(aipack.Pages()))
	var out []aipack.Page
	have := map[string]bool{}
	for _, g := range guides {
		n := 0
		for _, p := range ranked {
			if n < 2 && strings.HasPrefix(p.ID, g+":") {
				out = append(out, p)
				have[p.ID] = true
				n++
			}
		}
	}
	score := map[string]float64{}
	byID := map[string]aipack.Page{}
	for _, query := range append([]string{q}, phrases...) {
		for i, p := range aipack.TopPages(query, 8) {
			score[p.ID] += 1 / (60 + float64(i+1))
			byID[p.ID] = p
		}
	}
	var fused []string
	for id := range score {
		fused = append(fused, id)
	}
	sort.Slice(fused, func(i, j int) bool {
		if score[fused[i]] != score[fused[j]] {
			return score[fused[i]] > score[fused[j]]
		}
		return fused[i] < fused[j]
	})
	for _, id := range fused {
		if !have[id] {
			out = append(out, byID[id])
		}
	}
	if len(out) > maxPages {
		out = out[:maxPages]
	}
	return out
}

var claimREs = []*regexp.Regexp{regexp.MustCompile(`«([^»]{1,60})»`), regexp.MustCompile(`“([^”]{1,60})”`), regexp.MustCompile(`"([^"\n]{1,60})"`)}

// Claims: what the answer names as UI: «quoted», “quoted”, "quoted" text, each part of a → path.
func Claims(answer string) []string {
	body := WithoutSources(answer)
	var out []string
	seen := map[string]bool{}
	for _, re := range claimREs {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			for _, part := range strings.Split(m[1], "→") {
				part = strings.TrimFunc(part, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
				if part != "" && !seen[part] {
					seen[part] = true
					out = append(out, part)
				}
			}
		}
	}
	return out
}

// Unsupported: claims that appear in none of the pages (EN or RU, case and punctuation aside).
func Unsupported(claims []string, pages []aipack.Page) []string {
	var all []string
	for _, p := range pages {
		all = append(all, p.Text())
	}
	text := Norm(strings.Join(all, "\n"))
	var out []string
	for _, c := range claims {
		if !strings.Contains(text, Norm(c)) {
			out = append(out, c)
		}
	}
	return out
}

func isSourcesLine(l string) (bool, bool) {
	l = strings.ToLower(l)
	return strings.HasPrefix(l, "sources:") || strings.HasPrefix(l, "источник"), strings.Contains(l, "sources:") || strings.Contains(l, "источник")
}

func Sources(answer string, pages []aipack.Page) []string {
	lines := strings.Split(answer, "\n")
	line := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if _, has := isSourcesLine(lines[i]); has {
			line = lines[i]
			break
		}
	}
	ok := map[string]bool{}
	for _, p := range pages {
		ok[p.ID] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(" ,;[]", r) }) {
		if ok[f] && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

func WithoutSources(answer string) string {
	var keep []string
	for _, l := range strings.Split(answer, "\n") {
		if starts, _ := isSourcesLine(l); !starts {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// Norm: lower case, ё = е, letters and digits only, one space between words.
func Norm(s string) string {
	s = strings.ReplaceAll(strings.ToLower(s), "ё", "е")
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

var thinkRE = regexp.MustCompile(`(?s)<think>.*?</think>`)

// shortcut: the app's AIChatText.clean also strips channel markers of other models; only <think> blocks here.
func clean(s string) string { return strings.TrimSpace(thinkRE.ReplaceAllString(s, "")) }

// Run is the whole reflection. ask runs the loaded model on a fresh context; progress gets each step as it lands.
func Run(question string, ask func(prompt string, maxTokens int) (string, error), progress func(Result)) (Result, error) {
	r := Result{Question: question}
	thought, err := ask(ThinkPrompt(question), 400)
	if err != nil {
		return r, err
	}
	thought = clean(thought)
	named := GuidesNamed(thought)
	ru := aipack.HasCyrillic(question)
	for _, id := range named {
		for _, g := range guideList {
			if g.id == id {
				t := g.en
				if ru {
					t = g.ru
				}
				r.Guides = append(r.Guides, t)
			}
		}
	}
	r.Phrases = Phrases(thought)
	progress(r)
	found := Pages(question, r.Phrases, named)
	for _, p := range found {
		r.Pages = append(r.Pages, p.ID)
	}
	progress(r)
	a, err := ask(AnswerPrompt(question, found, ru), 900)
	if err != nil {
		return r, err
	}
	answer := clean(a)
	bad := Unsupported(Claims(answer), found)
	if len(bad) > 0 && !strings.Contains(answer, NotInGuidesMark) {
		a, err = ask(AnswerPrompt(question, found, ru)+"\n\n"+FixPrompt(answer, bad), 900)
		if err != nil {
			return r, err
		}
		answer = clean(a)
		bad = Unsupported(Claims(answer), found)
	}
	r.NotInGuides = strings.Contains(answer, NotInGuidesMark)
	r.Answer = WithoutSources(answer)
	r.Sources = Sources(answer, found)
	r.Unsupported = bad
	progress(r)
	return r, nil
}

// Item is the memory a kept reflection becomes: the question as its title, the checked answer, its pages, and the
// think step's phrases ("Also asked as") so the same question in other words or the other language finds it.
func Item(r Result) (title, text string) {
	t := r.Answer + "\n\nSources: " + strings.Join(r.Sources, ", ") + " (checked against the guides)"
	if len(r.Phrases) > 0 {
		t += "\nAlso asked as: " + strings.Join(r.Phrases, "; ")
	}
	return r.Question, t
}
