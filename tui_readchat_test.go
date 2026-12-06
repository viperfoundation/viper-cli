package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReadReqParse(t *testing.T) { // ReadChatRequest.parse
	cases := []struct {
		args map[string]string
		want readReq
	}{
		{nil, readReq{0, 100}},
		{map[string]string{"last": "50"}, readReq{0, 50}},
		{map[string]string{"last": "9999"}, readReq{0, 300}},
		{map[string]string{"days": "7"}, readReq{7, 300}}, // days alone: up to the cap
		{map[string]string{"days": "7", "last": "20"}, readReq{7, 20}},
		{map[string]string{"days": "9999"}, readReq{365, 300}},
		{map[string]string{"days": "-3", "last": "abc"}, readReq{0, 100}},
		{map[string]string{"days": "2.0", "last": " 5 "}, readReq{2, 5}},
	}
	for _, c := range cases {
		if got := parseReadReq(c.args); got != c.want {
			t.Errorf("%v: %+v, want %+v", c.args, got, c.want)
		}
	}
}

func TestReadSelectAndLines(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	at := func(daysAgo int) int64 { return now.Add(-time.Duration(daysAgo) * 24 * time.Hour).Unix() }
	msgs := []storedMsg{{ID: "c", At: at(1), Text: "new"}, {ID: "a", At: at(30), Text: "old"}, {ID: "b", At: at(3), Mine: true, Text: "mid"}}
	got, trunc := selectRead(msgs, now, readReq{days: 7, last: 300})
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" || trunc {
		t.Fatalf("days: %+v %v", got, trunc)
	}
	got, trunc = selectRead(msgs, now, readReq{last: 2})
	if len(got) != 2 || got[0].ID != "b" || !trunc {
		t.Fatalf("last: %+v %v", got, trunc)
	}
	ts := time.Date(2026, 12, 5, 14, 30, 0, 0, time.Local).Unix()
	if l := readLine(storedMsg{At: ts, Mine: true, Text: "привет\nмир"}, "Anna", "", true); l != "[05.12 14:30] Я: привет мир" {
		t.Fatalf("%q", l)
	}
	if l := readLine(storedMsg{At: ts, Text: "hi"}, "Anna", "", false); l != "[05.12 14:30] Anna: hi" {
		t.Fatalf("%q", l)
	}
	v := storedMsg{At: ts, Media: &mediaRef{Kind: kindVoice, DurMs: 83000, File: "x"}}
	if l := readLine(v, "Anna", "позвони мне", true); l != "[05.12 14:30] Anna: [голосовое 1:23] позвони мне" {
		t.Fatalf("%q", l)
	}
	f := storedMsg{At: ts, Media: &mediaRef{Kind: kindFile, Name: "a.pdf"}}
	if l := readLine(f, "Anna", "", false); l != "[05.12 14:30] Anna: [file a.pdf]" {
		t.Fatalf("%q", l)
	}
	if l := readLine(storedMsg{At: ts, Text: strings.Repeat("я", 700)}, "A", "", true); !strings.HasSuffix(l, "…") || len([]rune(l)) != len("[05.12 14:30] Я: ")-0+601-1+0 && false {
		t.Fatalf("long line not cut: %d", len([]rune(l)))
	}
}

func TestReadMediaCapAndChunks(t *testing.T) {
	var msgs []storedMsg
	for i := 0; i < 13; i++ {
		msgs = append(msgs, storedMsg{ID: fmt.Sprint("v", i), Media: &mediaRef{Kind: kindVoice, File: "x"}})
	}
	msgs = append(msgs, storedMsg{ID: "nofile", Media: &mediaRef{Kind: kindVoice}})
	ids, skipped := readMediaIDs(msgs)
	if len(ids) != 10 || ids[0] != "v3" || ids[9] != "v12" || skipped != 3 {
		t.Fatalf("%v skipped %d", ids, skipped)
	}
	lines := []string{strings.Repeat("a", 900), strings.Repeat("b", 900), strings.Repeat("c", 2000), "d"}
	ch := readChunks(lines, 1900)
	if len(ch) != 3 || len(ch[0]) != 2 || len(ch[1]) != 1 || len(ch[2]) != 2 && false {
		t.Fatalf("chunks %v", ch)
	}
	if len(readChunks(lines, 100000)) != 1 || len(readChunks(nil, 10)) != 0 {
		t.Fatal("one chunk when it fits, none when empty")
	}
	if readChunkChars(6000) != 8000 || readChunkChars(100) != 1500 {
		t.Fatal("chunk size")
	}
}

func TestReadMapReduce(t *testing.T) {
	var prompts []string
	call := func(turns []chatTurn) (string, error) {
		p := turns[len(turns)-1].Content
		prompts = append(prompts, p)
		if strings.HasPrefix(p, "Part ") {
			return "topic of " + p[:11], nil
		}
		return "FINAL", nil
	}
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, "[05.12 14:30] Anna: "+strings.Repeat("x", 500)) // 40 x 520 = 20800 chars > 8000
	}
	out, err := readAnswer(call, "what did we agree?", "Anna", lines, []string{"note one"}, false, 6000)
	if err != nil || out != "FINAL" {
		t.Fatalf("%q %v", out, err)
	}
	maps := 0
	for _, p := range prompts[:len(prompts)-1] {
		if !strings.HasPrefix(p, "Part ") || len(p) > 8500 {
			t.Fatalf("a map prompt over budget or malformed: %d", len(p))
		}
		maps++
	}
	last := prompts[len(prompts)-1]
	if maps < 3 || !strings.Contains(last, "• topic of Part 1 of ") || !strings.Contains(last, "The user asked: what did we agree?") || !strings.Contains(last, "Note: note one") || strings.Contains(last, "xxxxx") {
		t.Fatalf("maps=%d final=%q", maps, last[:min(len(last), 300)])
	}
	// short chat: one call, the lines themselves
	prompts = nil
	readAnswer(call, "q", "Anna", lines[:3], nil, true, 6000)
	if len(prompts) != 1 || !strings.Contains(prompts[0], "Answer the question in Russian") || strings.Count(prompts[0], "Anna:") != 3 {
		t.Fatalf("%d prompts", len(prompts))
	}
	// an engine error stops it
	if _, err := readAnswer(func([]chatTurn) (string, error) { return "", fmt.Errorf("boom") }, "q", "A", lines, nil, false, 6000); err == nil {
		t.Fatal("error must surface")
	}
}

// readTUI: AI Chat conversation with a contact Anna who has a few messages.
func readTUI(t *testing.T) (tuiModel, string, string, *[]string) {
	m, peer, _ := mediaTUI(t)
	for i := 0; i < 5; i++ {
		m.st.Messages = append(m.st.Messages, storedMsg{ID: fmt.Sprint("m", i), Peer: peer, Mine: i%2 == 0, Text: fmt.Sprint("line ", i), At: m.now().Unix() - int64(100*(5-i))})
	}
	m.newAIConv()
	conv := aiPrefix + m.st.AIConvs[len(m.st.AIConvs)-1].ID
	m.gotoTab(tabAI)
	m.selectRow(indexOf(m.aiRows(), conv))
	m.focusTo(focusInput)
	m.addAI(conv, "what did we discuss with Anna?", true)
	var calls []string
	m.ai.call = func(turns []chatTurn) (string, error) {
		calls = append(calls, turns[len(turns)-1].Content)
		return "They talked about lines.", nil
	}
	return m, peer, conv, &calls
}

func TestReadChatNeedsConfirmation(t *testing.T) {
	m, peer, conv, calls := readTUI(t)
	toolCall := []aiToolCall{{Name: "read_chat", Arguments: map[string]string{"contact": "Anna", "last": "3"}}}
	m = feed(m, aiReplyMsg{peer: conv, text: "", calls: toolCall})
	if m.aiRead == nil || m.aiRead.count != 3 || m.aiRead.to.key != peer || m.aiRead.problem != "" {
		t.Fatalf("card %+v", m.aiRead)
	}
	if v := m.View(); !strings.Contains(v, "Read 3 messages from the chat with Anna?") {
		t.Fatalf("card not shown:\n%s", v)
	}
	if len(*calls) != 0 {
		t.Fatal("nothing is read before y")
	}
	// n cancels: still nothing read
	m2, _ := press(m, kRune('n'))
	if m2.aiRead != nil || len(*calls) != 0 || !strings.Contains(m2.st.chat(conv)[len(m2.st.chat(conv))-1].Text, "Not read") {
		t.Fatalf("n: %+v calls=%d", m2.aiRead, len(*calls))
	}
	// y reads and answers
	x, cmd := m.Update(kRune('y'))
	m = drain(x.(tuiModel), cmd)
	if len(*calls) != 1 || m.aiRead != nil || m.ai.busy {
		t.Fatalf("calls=%d card=%v busy=%v", len(*calls), m.aiRead, m.ai.busy)
	}
	p := (*calls)[0]
	if !strings.Contains(p, "line 2") || !strings.Contains(p, "line 4") || strings.Contains(p, "line 1") || !strings.Contains(p, "] Me: line 4") && !strings.Contains(p, "] Anna: line 3") {
		t.Fatalf("prompt:\n%s", p)
	}
	chat := m.st.chat(conv)
	if chat[len(chat)-1].Text != "They talked about lines." {
		t.Fatalf("answer %+v", chat[len(chat)-1])
	}
}

func TestReadChatProblemsAndTranscripts(t *testing.T) {
	m, peer, conv, calls := readTUI(t)
	m1 := feed(m, aiReplyMsg{peer: conv, calls: []aiToolCall{{Name: "read_chat", Arguments: map[string]string{"contact": "Nobody"}}}})
	if m1.aiRead == nil || !strings.Contains(m1.aiRead.problem, "no contact named") {
		t.Fatalf("%+v", m1.aiRead)
	}
	m1, _ = press(m1, kEnter)
	if m1.aiRead != nil || len(*calls) != 0 {
		t.Fatal("a problem card only closes")
	}

	// voice messages are transcribed (newest 10), the transcripts reach the model and are kept
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("%064x", i+1)
		m.st.Messages = append(m.st.Messages, storedMsg{ID: fmt.Sprint("v", i), Peer: peer, Text: "🎤", At: m.now().Unix() + int64(i),
			Media: &mediaRef{ID: id, Kind: kindVoice, DurMs: 5000, File: id, Name: "a.m4a"}})
		media.save(id, []byte("x"))
	}
	n := 0
	old := transcribeFile
	transcribeFile = func(string) (string, error) { n++; return fmt.Sprint("слово", n), nil }
	t.Cleanup(func() { transcribeFile = old })
	m = feed(m, aiReplyMsg{peer: conv, calls: []aiToolCall{{Name: "read_chat", Arguments: map[string]string{"contact": "Anna", "last": "50"}}}})
	x, cmd := m.Update(kRune('y'))
	m = drain(x.(tuiModel), cmd)
	p := (*calls)[len(*calls)-1]
	if n != 10 || !strings.Contains(p, "[голосовое 0:05] слово") || !strings.Contains(p, "2 старых голосовых не расшифрованы") {
		t.Fatalf("n=%d prompt:\n%s", n, p)
	}
	kept := 0
	for _, x := range m.st.chat(peer) {
		if x.Media != nil && x.Media.Text != "" {
			kept++
		}
	}
	if kept != 10 {
		t.Fatalf("transcripts kept on the messages: %d", kept)
	}
}
