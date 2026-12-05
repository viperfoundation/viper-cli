package memory

import (
	"encoding/json"
	"github.com/viperfoundation/viper-cli/internal/aipack"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Port of ViperTests/AIMemoryBeforeAfterTests.swift plus export/import and the knowledge bank.

var questions = []string{"Как обменяться публичными ключами без интернета?", "обмен публичными ключами без интернета",
	"exchange public keys offline", "как поделиться ключом с другом рядом, если нет сети?"}
var unrelated = []string{"Как сменить тему оформления?", "How do I record a voice message?"}

func reflection() Result {
	return Result{Question: questions[0],
		Answer:  "Без интернета — через Bluetooth рядом: человек виден над чатами, нажмите «Connect», он нажмёт «Allow»; сообщения и файлы идут с телефона на телефон. Отправьте свой публичный ключ в этом чате.",
		Sources: []string{"bluetooth:2", "bluetooth:0", "bluetooth:1"},
		Phrases: []string{"exchange public keys offline", "share public key via Bluetooth", "share public key via file transfer",
			"add contact without internet", "обмен публичными ключами без интернета", "публичный ключ обмен через Bluetooth"}}
}

var now = time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)

func unitIDs(us []Unit) (o []string) {
	for _, u := range us {
		o = append(o, u.ID)
	}
	return
}

func TestLearnedOnlyAfterRememberInAnyWords(t *testing.T) {
	s := New()
	if n := len(s.Units()); n < 50 {
		t.Fatalf("bank has %d units, want the guide pages", n)
	}
	for _, x := range append(append([]string{}, questions...), unrelated...) {
		if got := s.Learned(x); len(got) != 0 {
			t.Fatalf("before Remember %q recalled %v", x, unitIDs(got))
		}
	}
	id := s.Retain(reflection(), now)
	var derived int
	for _, l := range s.Links() {
		if l.Source == id && l.Type == "derived" {
			derived++
		}
	}
	if derived != 3 {
		t.Fatalf("derived links %d", derived)
	}
	for _, x := range questions {
		if got := unitIDs(s.Learned(x)); !reflect.DeepEqual(got, []string{id}) {
			t.Errorf("after Remember %q recalled %v", x, got)
		}
		if !strings.HasPrefix(s.Block(x), "Learned (from earlier questions, checked against the guide pages):") {
			t.Errorf("block for %q lacks the Learned section first", x)
		}
	}
	for _, x := range unrelated {
		if got := s.Learned(x); len(got) != 0 {
			t.Errorf("unrelated %q recalled %v", x, unitIDs(got))
		}
	}
}

func TestRecallReportsTheWaysThatFoundIt(t *testing.T) {
	s := New()
	id := s.Retain(reflection(), now)
	var found *Hit
	for _, h := range s.Recall(questions[3], 5) {
		if h.Unit.ID == id {
			h := h
			found = &h
		}
	}
	if found == nil || !found.Ways["graph"] {
		t.Fatalf("learned memory should be reached through the graph: %+v", found)
	}
}

func TestForgetDeletesOneLearnedMemoryNotGuidePages(t *testing.T) {
	s := New()
	id := s.Retain(reflection(), now)
	if err := s.Forget("bluetooth:0"); err == nil {
		t.Fatal("a guide page must not be forgettable")
	}
	if err := s.Forget(id); err != nil {
		t.Fatal(err)
	}
	if len(s.Learned(questions[0])) != 0 || len(s.Links()) != 0 || s.Counts().Learned != 0 {
		t.Fatal("forget left traces")
	}
}

func TestExportImportRoundTripNeverExportsGuides(t *testing.T) {
	a := New()
	id := a.Retain(reflection(), now)
	b, err := a.Export("")
	if err != nil {
		t.Fatal(err)
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.Format != "viper-memory-bank" || f.Version != 1 || f.Bank.ID != "viper" || len(f.Documents) != 1 || len(f.Units) != 1 || len(f.Links) != 3 {
		t.Fatalf("envelope %s", b)
	}
	if f.Units[0].MentionedAt != "2026-12-05T15:00:00Z" || f.Units[0].DocumentID != id || f.Units[0].Kind != "experience" {
		t.Fatalf("unit %+v", f.Units[0])
	}
	c := New()
	r, err := c.Import(b)
	if err != nil || r.Units != 1 || r.Documents != 1 || r.Links != 3 || r.Skipped != 0 {
		t.Fatalf("import %+v %v", r, err)
	}
	if got := unitIDs(c.Learned(questions[2])); !reflect.DeepEqual(got, []string{id}) {
		t.Fatalf("imported memory not recalled: %v", got)
	}
	r, _ = c.Import(b) // merge: nothing new
	if r.Units != 0 || r.Documents != 0 || r.Links != 0 || r.Skipped != 5 {
		t.Fatalf("second import %+v", r)
	}
}

func TestOneDocumentExport(t *testing.T) {
	a := New()
	a.Retain(reflection(), now)
	r2 := reflection()
	r2.Question = "How do I look up a guide?"
	r2.Sources = []string{"bluetooth:1"}
	id2 := a.Retain(r2, now.Add(time.Hour))
	b, err := a.Export(id2)
	if err != nil {
		t.Fatal(err)
	}
	var f File
	json.Unmarshal(b, &f)
	if len(f.Documents) != 1 || f.Documents[0].ID != id2 || len(f.Units) != 1 || len(f.Links) != 1 {
		t.Fatalf("one document: %s", b)
	}
	if _, err := a.Export("nope"); err == nil {
		t.Fatal("unknown document must fail")
	}
}

func TestImportRefusesForeignAndCleansText(t *testing.T) {
	s := New()
	if _, err := s.Import([]byte(`{"format":"other","version":1}`)); err == nil {
		t.Fatal("wrong format accepted")
	}
	if _, err := s.Import([]byte(`{"format":"viper-memory-bank","version":9}`)); err == nil {
		t.Fatal("future version accepted")
	}
	evil := `{"format":"viper-memory-bank","version":1,"documents":[{"id":"d1","text":"x","tags":["learned"]}],
	 "units":[{"id":"u1","text":"hi\u001b[2Jthere","kind":"experience","document_id":"d1","tags":["learned"]},
	          {"id":"bluetooth:0","text":"hijack","kind":"world","document_id":"d1","tags":["guide"]}],
	 "links":[{"source":"u1","target":"nowhere:9","type":"derived","weight":1}]}`
	r, err := s.Import([]byte(evil))
	if err != nil || r.Units != 1 || r.Links != 0 || r.Skipped != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, u := range s.Units() {
		if u.ID == "u1" && strings.ContainsRune(u.Text, 0x1b) {
			t.Fatal("control characters survived import")
		}
		if u.ID == "bluetooth:0" && u.Text == "hijack" {
			t.Fatal("guide page overwritten")
		}
	}
}

func TestKnowledgeBankPassagesAndRoundTrip(t *testing.T) {
	s := New()
	note := "The standup is at nine on Tuesdays.\n\nThe relay password rotates monthly; ask Dana for the door code."
	id := s.AddKnowledge(note)
	if s.AddKnowledge(note) != id {
		t.Fatal("same text must be the same document")
	}
	hits := s.Passages("who has the door code", 3)
	if len(hits) != 1 || !strings.Contains(hits[0].Text, "Dana") {
		t.Fatalf("passages %+v", hits)
	}
	if got := s.Block("who has the door code"); !strings.Contains(got, "Your notes:") || !strings.Contains(got, "Dana") {
		t.Fatalf("block %q", got)
	}
	if len(s.Passages("unrelated pizza order", 3)) != 0 {
		t.Fatal("unrelated question got a note")
	}
	b, _ := s.ExportKnowledge()
	var f File
	json.Unmarshal(b, &f)
	if f.Format != "viper-knowledge-bank" || len(f.Documents) != 1 || len(f.Units) != 0 {
		t.Fatalf("%s", b)
	}
	c := New()
	if n, err := c.ImportKnowledge(b); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, _ := c.ImportKnowledge(b); n != 0 {
		t.Fatal("merge must skip known documents")
	}
	if len(c.Passages("door code Dana", 3)) != 1 {
		t.Fatal("passages are derived on import")
	}
}

func TestGraphIsATextTreeWithDegrees(t *testing.T) {
	s := New()
	id := s.Retain(reflection(), now)
	out, err := s.Graph(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{id, "derived", "bluetooth:2", "degree 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("graph lacks %q:\n%s", want, out)
		}
	}
	if _, err := s.Graph("zzz"); err == nil {
		t.Fatal("unknown node")
	}
}

func TestPersistRoundTrip(t *testing.T) {
	a := New()
	id := a.Retain(reflection(), now)
	a.AddKnowledge("note one")
	b, _ := a.Marshal()
	c := New()
	if err := c.Unmarshal(b); err != nil {
		t.Fatal(err)
	}
	if l := c.Learned(questions[2]); len(l) != 1 || l[0].ID != id || len(c.Knowledge()) != 1 {
		t.Fatal("state lost")
	}
}

func TestLayoutIsDeterministicAndLinkedNodesSitCloser(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	edges := [][2]string{{"a", "b"}, {"c", "d"}, {"e", "f"}, {"g", "h"}, {"a", "c"}}
	p1 := Layout(ids, edges, 7)
	p2 := Layout(ids, edges, 7)
	if !reflect.DeepEqual(p1, p2) {
		t.Fatal("same seed, different layout")
	}
	d := func(x, y string) float64 {
		return math.Hypot(p1[x][0]-p1[y][0], p1[x][1]-p1[y][1])
	}
	var linked, free, nl, nf float64
	isEdge := map[[2]string]bool{}
	for _, e := range edges {
		isEdge[e] = true
	}
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			if isEdge[[2]string{ids[i], ids[j]}] {
				linked += d(ids[i], ids[j])
				nl++
			} else {
				free += d(ids[i], ids[j])
				nf++
			}
		}
	}
	if linked/nl >= free/nf {
		t.Fatalf("linked %.2f apart on average, unlinked %.2f", linked/nl, free/nf)
	}
}

func TestNeighbourhoodWalksTwoHopsAndFiltersTypes(t *testing.T) {
	s := New()
	id := s.Retain(reflection(), now)
	nodes, links := s.Neighbourhood(id, nil, 200)
	if nodes[0] != id || len(nodes) != 4 || len(links) != 3 {
		t.Fatalf("%v %v", nodes, links)
	}
	if n, l := s.Neighbourhood(id, map[string]bool{"caused_by": true}, 200); len(n) != 1 || len(l) != 0 {
		t.Fatalf("type filter: %v %v", n, l)
	}
	if n, _ := s.Neighbourhood("", nil, 2); len(n) != 2 {
		t.Fatalf("cap: %v", n)
	}
	if got := s.LinkTypes(); !reflect.DeepEqual(got, []string{"derived"}) {
		t.Fatal(got)
	}
}

func TestBrowseAndDeleteForTheMemoryScreen(t *testing.T) {
	s := New()
	id := s.Retain(reflection(), now)
	if d := s.Documents(); d[0].ID != id || d[0].Units != 1 || d[0].Guide || !d[len(d)-1].Guide {
		t.Fatalf("documents: learned first, guides last: %+v", d[0])
	}
	if u := s.UnitsOfKind("experience"); len(u) != 1 || u[0].ID != id {
		t.Fatal(unitIDs(u))
	}
	if len(s.UnitsOfKind("world")) < 50 || len(s.UnitsOfKind("observation")) != 0 {
		t.Fatal("kinds")
	}
	nb := s.Neighbours(id)
	if len(nb) != 3 || nb[0].Type != "derived" || !nb[0].Out {
		t.Fatalf("%+v", nb)
	}
	if back := s.Neighbours("bluetooth:0"); len(back) != 1 || back[0].Out || back[0].ID != id {
		t.Fatalf("%+v", back)
	}
	if err := s.DeleteDocument("bluetooth:0"); err == nil {
		t.Fatal("a guide page must not be deletable")
	}
	if err := s.DeleteDocument(id); err != nil || len(s.Links()) != 0 || len(s.UnitsOfKind("experience")) != 0 {
		t.Fatal("delete left traces", err)
	}
	if err := s.DeleteDocument(id); err == nil {
		t.Fatal("deleting twice must fail")
	}
	k := s.AddKnowledge("one\n\ntwo")
	if b, err := s.ExportKnowledgeDoc(k); err != nil || len(b) == 0 || len(s.KnowledgePassages()) != len(guidePassages)+2 {
		t.Fatal(err)
	}
	if err := s.DeleteKnowledge(k); err != nil || len(s.Knowledge()) != 0 {
		t.Fatal(err)
	}
}

func TestImportOfTheServerCopyOfTheGuidesChangesNothing(t *testing.T) {
	var f File
	f.Format, f.Version = FormatMemory, Version
	for _, u := range guideUnits[:5] {
		f.Documents = append(f.Documents, Doc{u.ID, u.Text + "\n", []string{"guide"}})
		f.Units = append(f.Units, Unit{ID: u.ID, Text: u.Text, Kind: "world", DocumentID: u.ID, Tags: []string{"guide"}})
	}
	b, _ := json.Marshal(f)
	s := New()
	r, err := s.Import(b)
	if err != nil || r.Guides != 5 || r.Units != 0 || r.Documents != 0 || r.Skipped != 0 || len(s.Units()) != len(guideUnits) {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestKnowledgeBankOfGuidesAnswersInRussian(t *testing.T) {
	s := New()
	b := s.Block("как отправить файл другу?")
	if !strings.HasPrefix(b, "Guide pages:\n[") {
		t.Fatalf("a question about Viper gets guide pages: %q", b)
	}
	if strings.Count(b, "\n\n[") > 3 {
		t.Fatalf("more than 4 pages: %q", b)
	}
	for _, p := range s.AllPassages("как отправить файл другу?", 12) {
		if p.Guide && !aipack.HasCyrillic(p.Text) {
			t.Fatalf("an English half for a Russian question: %q", p.Text)
		}
	}
	s.Retain(reflection(), now)
	if got := s.Block(questions[1]); !strings.HasPrefix(got, "Learned (") || !strings.Contains(got, "Guide pages:") {
		t.Fatalf("learned memories first, then guide pages: %q", got)
	}
	// the server's viper-guides-kb is these same pages: importing it adds nothing, and it is never exported
	f := File{Format: FormatKnowledge, Version: Version, Documents: guideDocs}
	raw, _ := json.Marshal(f)
	n, g, err := s.ImportKnowledgeFull(raw)
	if err != nil || n != 0 || g != len(guideDocs) || len(s.Knowledge()) != 0 {
		t.Fatal(n, g, err)
	}
	if e, _ := s.ExportKnowledge(); strings.Contains(string(e), "bluetooth:0") {
		t.Fatal("guide pages exported")
	}
	if d := s.KnowledgeDocs(); len(d) != len(guideDocs) || d[0].ID != guideDocs[0].ID {
		t.Fatal("documents")
	}
}
