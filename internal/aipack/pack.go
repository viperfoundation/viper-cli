package aipack

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Constants and prompts are AIQwenPack.swift's, verbatim.
const (
	Threshold     = 0.8
	RetellTokens  = 200
	Retold        = 3
	RetellChars   = 3_000
	ViperBar      = 0.3
	ChatBar       = 0.98
	TurnCap       = 600
	Pre           = "<|im_start|>system\nJudge whether the Document meets the requirements based on the Query and the Instruct provided. Note that the answer can only be \"yes\" or \"no\".<|im_end|>\n<|im_start|>user\n"
	Suf           = "<|im_end|>\n<|im_start|>assistant\n<think>\n\n</think>\n\n"
	Instruct      = "Given a user question about the Viper messenger app, judge whether this guide page answers it"
	RetellSystem  = "You help with the Viper messenger app. Answer only from the guide pages the user gives. Do not invent menus or features."
	chatInstruct  = "Judge whether the user's message asks about this conversation itself (its history), not about any other topic"
	ChatDocument  = "A question about this chat conversation itself: what we discussed, what the user asked before, a summary or recap of the chat history."
	RecapSystem   = "You summarize a chat between a user and an assistant. Use only the chat given. Do not add facts."
	GeneralSystem = "You are a helpful assistant. Answer correctly from what you know."
	GateSystem    = "You label a user's chat message. Reply with exactly one word:\n" +
		"VIPER  = it asks about the Viper messenger app itself (a feature, setting, guide, the price, Viper Pro, who made it, its link).\n" +
		"OTHER  = a greeting, thanks, small talk, or any question not about the Viper app (math, weather, general knowledge).\n" +
		"Examples:\n'hello' -> OTHER\n'thanks' -> OTHER\n'ok' -> OTHER\n'what is 2+2?' -> OTHER\n'tell me a joke' -> OTHER\n'give an example' -> OTHER\n" +
		"'what is viper?' -> VIPER\n'how much is pro?' -> VIPER\n'who made this app?' -> VIPER\n'how do I move my account?' -> VIPER\n" +
		"'give me the link' -> VIPER\n'do I need a phone number to sign up?' -> VIPER\n'is registration anonymous?' -> VIPER"
	ChatSystem = "You label the user's last message. Reply with exactly one word:\n" +
		"VIPER = it asks about the Viper messenger app (a feature, setting, guide, the price, Viper Pro, who made it, its link).\n" +
		"CHAT  = it asks about this conversation itself (what we discussed, what I asked before, summarize our chat).\n" +
		"OTHER = a greeting, thanks, small talk, or a question not about the Viper app (math, science, history, general knowledge).\n" +
		"Examples:\n'hello' -> OTHER\n'thanks' -> OTHER\n'what is 2+2?' -> OTHER\n'what is the poincare conjecture?' -> OTHER\n" +
		"'what is viper?' -> VIPER\n'how much is pro?' -> VIPER\n'who made this app?' -> VIPER\n'give me the link' -> VIPER\n" +
		"'do I need a phone number to sign up?' -> VIPER\n'what did we discuss?' -> CHAT\n'what did I ask before?' -> CHAT\n" +
		"'привет' -> OTHER\n'что такое фотосинтез?' -> OTHER\n'сколько стоит Pro?' -> VIPER\n'о чём мы говорили?' -> CHAT"
)

// Turn is one earlier exchange (AIKnowledge.ChatTurn): ID "chat:n", Text "User: q\nAssistant: a", Viper when its
// answer showed Viper sources.
type Turn struct {
	ID, Text, Question string
	Viper              bool
}

// Candidate is one thing the reranker may pick: its «Источник» id and the text both models read.
type Candidate struct {
	ID, Text, EN, RU string
}

// Retold is the text the retell reads: the question's language half of a page, else the whole text.
func (c Candidate) Retold(ru bool) string {
	if t := map[bool]string{true: c.RU, false: c.EN}[ru]; t != "" {
		return t
	}
	return c.Text
}

func pageCandidate(p Page) Candidate { return Candidate{ID: p.ID, Text: p.Text(), EN: p.EN, RU: p.RU} }

// Candidates is the BM25 top-8 guide pages for the (enriched) query, then About Viper.
func Candidates(query string) []Candidate { return CandidatesOff(query, nil) }

// CandidatesOff is Candidates without the guides switched off.
func CandidatesOff(query string, off map[string]bool) []Candidate {
	var out []Candidate
	for _, p := range TopPagesOff(query, 8, off) {
		out = append(out, pageCandidate(p))
	}
	return append(out, Candidate{ID: "about", Text: "About Viper: " + Facts})
}

// Result is the pack's answer: text with its «Источник: ids» line, the sources' ids and the best score (nil: none).
type Result struct {
	Text    string
	Sources []string
	Score   *float64
	Trace   []string // what was decided and why, for logs
}

func RerankPrompt(question, document string) string {
	return Pre + "<Instruct>: " + Instruct + "\n<Query>: " + question + "\n<Document>: " + document + Suf
}

func ChatPrompt(question string) string {
	return Pre + "<Instruct>: " + chatInstruct + "\n<Query>: " + question + "\n<Document>: " + ChatDocument + Suf
}

var (
	namesRE  = regexp.MustCompile(`(?i)\bviper\b|вайпер`)
	sourceRE = regexp.MustCompile(`(?s)\s*(Источник|Source):.*$`)
	sentRE   = regexp.MustCompile(`[.!?](\s|$)`)
)

// NamesViper: the question names the app.
func NamesViper(q string) bool { return namesRE.MatchString(q) }

// Clean: the reasoning and any «Источник»/Source line of the model's own taken off.
func Clean(raw string) string {
	if i := strings.LastIndex(raw, "</think>"); i >= 0 {
		raw = raw[i+len("</think>"):]
	}
	return strings.TrimSpace(sourceRE.ReplaceAllString(strings.TrimSpace(raw), ""))
}

// FirstLabel is the first of VIPER / CHAT / OTHER in the generator's reply ("" = none).
func FirstLabel(raw string) string {
	t := strings.ToUpper(Clean(raw))
	best, at := "", -1
	for _, w := range []string{"VIPER", "CHAT", "OTHER"} {
		if i := strings.Index(t, w); i >= 0 && (at < 0 || i < at) {
			best, at = w, i
		}
	}
	return best
}

// GateIsViper: VIPER before any OTHER.
func GateIsViper(raw string) bool {
	t := strings.ToUpper(Clean(raw))
	first, _, _ := strings.Cut(t, "OTHER")
	return strings.Contains(first, "VIPER") || strings.Contains(t, "ВИПЕР")
}

// GateInput is what the VIPER/OTHER gate reads (previous may be nil).
func GateInput(question string, previous *Turn) string {
	switch {
	case previous == nil:
		return question
	case previous.Viper:
		return "Previous message: " + previous.Question + "\nMessage to label: " + question
	}
	return "Previous turn:\n" + previous.Text + "\nMessage to label: " + question
}

func prefixRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// RecapTurn lists the last 8 turns as questions with each answer's first sentence.
func RecapTurn(question string, history []Turn) string {
	if len(history) > 8 {
		history = history[len(history)-8:]
	}
	var items []string
	for i, t := range history {
		parts := strings.Split(t.Text, "\nAssistant: ")
		a := ""
		if len(parts) > 1 {
			a = strings.TrimSpace(strings.Join(parts[1:], "\nAssistant: "))
		}
		first := a
		if loc := sentRE.FindStringIndex(a); loc != nil {
			first = a[:loc[0]+1]
		}
		line := fmt.Sprintf("%d. The user asked: %s", i+1, t.Question)
		if a != "" {
			line += " — the answer: " + prefixRunes(first, 200)
		}
		items = append(items, line)
	}
	return "This chat so far:\n" + strings.Join(items, "\n") + "\n\nNow the user asks: " + question + "\n\n" +
		"Answer from the list above: name every topic discussed, in order, in the language of the user's question. 1-3 short sentences."
}

// Context is AIRetrieval.context: the chain before the question.
func Context(question string, chat []Turn) string {
	if len(chat) == 0 {
		return question
	}
	var ts []string
	for _, t := range chat {
		ts = append(ts, t.Text)
	}
	return "Earlier in this chat (related turns):\n" + strings.Join(ts, "\n\n") + "\n\nNow: " + question
}

func GeneralTurn(question string, chat []Turn) string {
	return Context(question, chat) + "\n\nAnswer in 1-4 short sentences in the language of the question."
}

func RetellTurn(question string, pages []string, chat []Turn) string {
	head := "Question: " + question
	if len(chat) > 0 {
		head = Context(question, chat)
	}
	return head + "\n\nGuide pages:\n" + strings.Join(pages, "\n\n") +
		"\n\nAnswer the question in 1-3 short sentences in its language. Use the pages' own words and keep links, prices and menu paths exactly."
}

func Refusal(question string) string {
	if HasCyrillic(question) {
		return "В гайде этого нет."
	}
	return "The guide doesn't cover this."
}

// ChatChain is AIRetrieval.chat: the earlier turns tied to the question (k seeds + the last turn, then hops, up to 4).
func ChatChain(question string, turns []Turn) []Turn {
	const k, capN = 2, 4
	if len(turns) == 0 {
		return nil
	}
	last := len(turns) - 1
	docs := make([]map[string]bool, len(turns))
	for i, t := range turns {
		docs[i] = Words(t.Text)
		delete(docs[i], "user")
		delete(docs[i], "assis")
	}
	inter := func(a, b map[string]bool) int {
		n := 0
		for w := range a {
			if b[w] {
				n++
			}
		}
		return n
	}
	related := func(q map[string]bool, out []int) []int {
		var r []int
		sc := make([]int, len(turns))
		for i := range turns {
			sc[i] = inter(docs[i], q)
			if sc[i] > 0 && !contains(out, i) {
				r = append(r, i)
			}
		}
		sort.SliceStable(r, func(a, b int) bool {
			if sc[r[a]] != sc[r[b]] {
				return sc[r[a]] > sc[r[b]]
			}
			return r[a] > r[b]
		})
		return r
	}
	seeds := related(Words(question), []int{last})
	if len(seeds) > k {
		seeds = seeds[:k]
	}
	picked := append(append([]int{}, seeds...), last)
	everywhere := map[string]bool{}
	if len(docs) >= 3 {
		for w := range docs[0] {
			everywhere[w] = true
		}
		for _, d := range docs[1:] {
			for w := range everywhere {
				if !d[w] {
					delete(everywhere, w)
				}
			}
		}
	}
	for i := 0; i < len(picked) && len(picked) < capN; i++ {
		q := map[string]bool{}
		for w := range docs[picked[i]] {
			if !everywhere[w] {
				q[w] = true
			}
		}
		r := related(q, picked)
		if room := capN - len(picked); len(r) > room {
			r = r[:room]
		}
		picked = append(picked, r...)
	}
	sort.Ints(picked)
	out := make([]Turn, len(picked))
	for i, p := range picked {
		out[i] = turns[p]
	}
	return out
}

func contains(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Query is the question plus the chain's user questions, when tied to the chain or short.
func Query(question string, chat []Turn) string {
	q := Words(question)
	if len(chat) == 0 {
		return question
	}
	tied := len(q) <= 2
	for _, t := range chat {
		if inter := Words(t.Text); !tied {
			for w := range q {
				if inter[w] {
					tied = true
					break
				}
			}
		}
	}
	if !tied {
		return question
	}
	parts := []string{question}
	for _, t := range chat {
		parts = append(parts, t.Question)
	}
	return strings.Join(parts, "\n")
}

type scored struct {
	score float64
	c     Candidate
}

func group(id string) string { g, _, _ := strings.Cut(id, ":"); return g }

func runes(s string) int { return utf8.RuneCountInString(s) }

// RetellSet: the best, then others over Threshold (its own guide first, by score) up to Retold and RetellChars; a
// topic question that clears several pages of one guide, none an overview, gets that guide's :0 first.
func RetellSet(all []scored, best Candidate) []Candidate {
	g := group(best.ID)
	type o struct {
		c   Candidate
		s   float64
		off int
	}
	var others []o
	for i, x := range all {
		if x.score >= Threshold && x.c.ID != best.ID {
			others = append(others, o{x.c, x.score, i})
		}
	}
	sort.SliceStable(others, func(a, b int) bool {
		sa, sb := group(others[a].c.ID) == g, group(others[b].c.ID) == g
		if sa != sb {
			return sa
		}
		if others[a].s != others[b].s {
			return others[a].s > others[b].s
		}
		return others[a].off < others[b].off
	})
	set := []Candidate{best}
	if !strings.HasSuffix(best.ID, ":0") {
		same := false
		for _, x := range others {
			same = same || group(x.c.ID) == g
		}
		if p, ok := PageByID(g + ":0"); ok && same {
			set = append([]Candidate{pageCandidate(p)}, set...)
		}
	}
	chars := 0
	for _, c := range set {
		chars += runes(c.Text)
	}
	for _, x := range others {
		dup := false
		for _, s := range set {
			dup = dup || s.ID == x.c.ID
		}
		if len(set) < Retold && !dup && chars+runes(x.c.Text) <= RetellChars {
			set = append(set, x.c)
			chars += runes(x.c.Text)
		}
	}
	return set
}

func round3(x float64) float64 { return float64(int(x*1000+0.5)) / 1000 }

// Answer is AIQwenPack.answer: `score` reads a reranker prompt, `retell` gets the system prompt and the user turn and
// returns the generator's raw text. history is the whole chat so far (oldest first), chat the related chain.
func Answer(question string, chat, history []Turn, cands []Candidate,
	score func(prompt string) (float64, error), retell func(system, user string) (string, error)) (Result, error) {
	var all []scored
	var trace []string
	logf := func(f string, a ...any) { trace = append(trace, fmt.Sprintf(f, a...)) }
	query := Query(question, chat)
	best := func(cs []Candidate) (*scored, error) {
		var b *scored
		for _, c := range cs {
			s, err := score(RerankPrompt(query, c.Text))
			if err != nil {
				return nil, err
			}
			logf("score %s %v", c.ID, round3(s))
			all = append(all, scored{s, c})
			if b == nil || s > b.score {
				b = &scored{s, c}
			}
		}
		return b, nil
	}
	nonViper := func() (out []Turn) {
		for _, t := range chat {
			if !t.Viper {
				out = append(out, t)
			}
		}
		return
	}
	general := func(why string) (Result, error) {
		logf("chosen none (general answer): %s", why)
		raw, err := retell(GeneralSystem, GeneralTurn(question, nonViper()))
		if err != nil {
			return Result{}, err
		}
		return Result{Text: Clean(raw) + "\nИсточник: none", Trace: trace}, nil
	}
	filter := func(about bool) (out []Candidate) {
		for _, c := range cands {
			if (c.ID == "about") == about {
				out = append(out, c)
			}
		}
		return
	}
	chatScore, err := score(ChatPrompt(question))
	if err != nil {
		return Result{}, err
	}
	logf("chat score %v", round3(chatScore))
	if chatScore >= ChatBar {
		raw, err := retell(ChatSystem, question)
		if err != nil {
			return Result{}, err
		}
		if FirstLabel(raw) == "CHAT" {
			logf("chosen none (recap of %d turns)", len(history))
			raw, err := retell(RecapSystem, RecapTurn(question, history))
			if err != nil {
				return Result{}, err
			}
			return Result{Text: Clean(raw) + "\nИсточник: none", Trace: trace}, nil
		}
	}
	pick, err := best(filter(false))
	if err != nil {
		return Result{}, err
	}
	guideBest, pickScore := 0.0, -1.0
	if pick != nil {
		guideBest, pickScore = pick.score, pick.score
	}
	why := "guide/item >= 0.8"
	if guideBest < Threshold {
		named := NamesViper(question)
		viper := named
		if !viper {
			var prev *Turn
			if len(history) > 0 {
				prev = &history[len(history)-1]
			}
			raw, err := retell(GateSystem, GateInput(question, prev))
			if err != nil {
				return Result{}, err
			}
			viper = GateIsViper(raw)
		}
		logf("gate viper=%v named=%v", viper, named)
		if !viper {
			return general("not about Viper (gate OTHER)")
		}
		about, err := best(filter(true))
		if err != nil {
			return Result{}, err
		}
		if about != nil {
			why = "about fallback"
			if about.score >= Threshold || about.score > pickScore {
				pick = about
			}
		}
	}
	if pick == nil || pick.score < Threshold {
		if guideBest < ViperBar {
			r, err := general(fmt.Sprintf("best guide %v < %v", round3(guideBest), ViperBar))
			if pick != nil {
				s := pick.score
				r.Score = &s
			}
			return r, err
		}
		logf("refusal")
		r := Result{Text: Refusal(question) + "\nИсточник: none", Trace: trace}
		if pick != nil {
			s := pick.score
			r.Score = &s
		}
		return r, nil
	}
	logf("chosen %s %v (%s)", pick.c.ID, round3(pick.score), why)
	set := []Candidate{pick.c}
	if pick.c.ID != "about" {
		set = RetellSet(all, pick.c)
	}
	ru := HasCyrillic(question)
	var texts, ids []string
	for _, c := range set {
		texts, ids = append(texts, c.Retold(ru)), append(ids, c.ID)
	}
	var viperChain []Turn
	for _, t := range chat {
		if t.Viper {
			viperChain = append(viperChain, t)
		}
	}
	logf("retold %s", strings.Join(ids, ","))
	raw, err := retell(RetellSystem, RetellTurn(question, texts, viperChain))
	if err != nil {
		return Result{}, err
	}
	s := pick.score
	return Result{Text: Clean(raw) + "\nИсточник: " + strings.Join(ids, ", "), Sources: ids, Score: &s, Trace: trace}, nil
}
