package aipack

import (
	"strings"
	"testing"
)

func turn(n int, q, a string, viper bool) Turn {
	return Turn{ID: "chat:" + string(rune('0'+n)), Text: "User: " + q + "\nAssistant: " + a, Question: q, Viper: viper}
}

var (
	hello = turn(1, "Hello", "Hello! How can I assist you today?", false)
	pro   = turn(3, "Viper Pro", "Viper Pro is a monthly App Store subscription that costs 449.00 RUB. It includes full chat backup.", true)
	about = turn(4, "About Viper Messenger", "Viper Messenger is a privacy-first, decentralized messaging app built on TON. It needs no phone number.", true)
	cands = []Candidate{{ID: "notifications:0", Text: "NOTIF"}, {ID: "about", Text: "ABOUT"}}
)

// device is the reranker as on the founder's Mac: About answers anything (0.999), pages score `page`, the chat prompt `chat`.
func device(chat, page float64, aboutScored *bool) func(string) (float64, error) {
	return func(p string) (float64, error) {
		switch {
		case strings.Contains(p, ChatDocument):
			return chat, nil
		case strings.Contains(p, "<Document>: ABOUT<"):
			if aboutScored != nil {
				*aboutScored = true
			}
			return 0.999, nil
		}
		return page, nil
	}
}

func TestWhatIsViperMessengerAfterHelloIsAboutAndDoesNotEchoHello(t *testing.T) {
	q := "What is Viper Messenger"
	var told string
	r, err := Answer(q, ChatChain(q, []Turn{hello}), []Turn{hello}, cands, device(0.19, 0.39, nil), func(s, u string) (string, error) {
		if s == GateSystem {
			t.Error("it names Viper: no gate call")
		}
		told = u
		return "Viper Messenger is a privacy-first, decentralized messaging app.", nil
	})
	if err != nil || len(r.Sources) != 1 || r.Sources[0] != "about" || !strings.HasSuffix(r.Text, "\nИсточник: about") {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(told, "Hello! How can I assist") {
		t.Fatal("the guide answer reads only Viper turns")
	}
}

func TestChatHistoryQuestionGetsARecapOfTheWholeChat(t *testing.T) {
	q := "What’s chat history here what we discussed"
	history := []Turn{hello, turn(2, "What is Viper Messenger", "Viper Messenger is a messaging app. It is private.", true), pro, about}
	var aboutScored bool
	var recap string
	r, err := Answer(q, ChatChain(q, history), history, cands, device(0.994, 0.39, &aboutScored), func(s, u string) (string, error) {
		if s == ChatSystem {
			return "CHAT", nil
		}
		if s != RecapSystem {
			t.Errorf("system %q", s)
		}
		recap = u
		return "We talked about Viper Messenger and Viper Pro.", nil
	})
	if err != nil || r.Text != "We talked about Viper Messenger and Viper Pro.\nИсточник: none" || len(r.Sources) != 0 || aboutScored {
		t.Fatalf("%+v %v", r, err)
	}
	for _, want := range []string{"1. The user asked: Hello — the answer: Hello!",
		"3. The user asked: Viper Pro — the answer: Viper Pro is a monthly App Store subscription that costs 449.00 RUB.",
		"Now the user asks: " + q} {
		if !strings.Contains(recap, want) {
			t.Errorf("recap lacks %q:\n%s", want, recap)
		}
	}
	if strings.Contains(recap, "It includes full chat backup") || !strings.HasSuffix(recap, "1-3 short sentences.") {
		t.Errorf("recap: %s", recap)
	}
}

func TestARecapNeedsBothTheRerankerAndTheGenerator(t *testing.T) {
	var labels []string
	r, _ := Answer("hw mch?", []Turn{pro}, []Turn{pro}, cands, device(0.963, 0.39, nil), func(s, _ string) (string, error) {
		labels = append(labels, s)
		switch s {
		case GateSystem:
			return "VIPER", nil
		case ChatSystem:
			return "CHAT", nil
		}
		return "449.00 RUB.", nil
	})
	for _, l := range labels {
		if l == ChatSystem {
			t.Fatal("under the bar the generator is not asked")
		}
	}
	if len(r.Sources) != 1 || r.Sources[0] != "about" {
		t.Fatalf("%+v", r)
	}
	r2, _ := Answer("what did we discuss?", []Turn{pro}, []Turn{pro}, cands, device(0.996, 0.39, nil), func(s, _ string) (string, error) {
		if s == ChatSystem || s == GateSystem {
			return "VIPER", nil
		}
		return "x", nil
	})
	if len(r2.Sources) != 1 || r2.Sources[0] != "about" {
		t.Fatalf("generator says VIPER: not a recap: %+v", r2)
	}
}

func TestPoincareAfterViperTurnsIsAGeneralAnswerThatDoesNotReadThem(t *testing.T) {
	q := "What’s poincare conjecture"
	recapT := turn(5, "What’s chat history here what we discussed", "We talked about Viper Pro and what Viper Messenger is.", false)
	history := []Turn{pro, about, recapT}
	var aboutScored bool
	var gate, told string
	r, _ := Answer(q, ChatChain(q, history), history, cands, device(0.453, 0.788, &aboutScored), func(s, u string) (string, error) {
		if s == GateSystem {
			gate = u
			return "OTHER", nil
		}
		told = u
		return "A theorem of topology.", nil
	})
	if len(r.Sources) != 0 || !strings.HasSuffix(r.Text, "\nИсточник: none") || aboutScored {
		t.Fatalf("the gate runs even after Viper turns: %+v", r)
	}
	if gate != "Previous turn:\n"+recapT.Text+"\nMessage to label: "+q {
		t.Fatalf("gate %q", gate)
	}
	if strings.Contains(told, "Viper Pro is a monthly") {
		t.Fatal("a general answer reads only the chain's non-Viper turns")
	}
}

func TestFollowUpToAViperTurnIsLabelledWithThePreviousQuestion(t *testing.T) {
	var gate string
	r, _ := Answer("hw mch?", []Turn{pro}, []Turn{pro}, cands, device(0.963, 0.5, nil), func(s, u string) (string, error) {
		if s == GateSystem {
			gate = u
			return "VIPER", nil
		}
		return "449.00 RUB a month.", nil
	})
	if gate != "Previous message: Viper Pro\nMessage to label: hw mch?" || r.Sources[0] != "about" {
		t.Fatalf("%q %+v", gate, r)
	}
}

func TestHelloAloneStillGetsAGeneralAnswer(t *testing.T) {
	var gate string
	r, _ := Answer("Hello", nil, nil, cands, device(0.622, 0.004, nil), func(s, u string) (string, error) {
		if s == GateSystem {
			gate = u
			return "OTHER", nil
		}
		return "Hello! How can I help?", nil
	})
	if gate != "Hello" || r.Text != "Hello! How can I help?\nИсточник: none" || len(r.Sources) != 0 {
		t.Fatalf("%q %+v", gate, r)
	}
}

func TestLabelsAndNames(t *testing.T) {
	if !NamesViper("What is Viper Messenger") || !NamesViper("что такое вайпер?") || !NamesViper("Viper's link") ||
		NamesViper("What’s poincare conjecture") || NamesViper("vipers in the zoo") {
		t.Fatal("namesViper")
	}
	if FirstLabel("CHAT") != "CHAT" || FirstLabel("Viper (not CHAT)") != "VIPER" || FirstLabel("hi") != "" {
		t.Fatal("firstLabel")
	}
}

// The refusal and the viperBar split: a page under 0.8 but over 0.3 and the About fallback also under it.
func TestRefusalUnderThresholdAndGeneralUnderViperBar(t *testing.T) {
	noAbout := []Candidate{{ID: "notifications:0", Text: "NOTIF"}}
	retell := func(s, _ string) (string, error) {
		if s == GateSystem {
			return "VIPER", nil
		}
		return "general", nil
	}
	r, _ := Answer("how do I fly?", nil, nil, noAbout, device(0.1, 0.5, nil), retell)
	if r.Text != "The guide doesn't cover this.\nИсточник: none" || r.Score == nil || *r.Score != 0.5 {
		t.Fatalf("%+v", r)
	}
	r, _ = Answer("как летать?", nil, nil, noAbout, device(0.1, 0.5, nil), retell)
	if r.Text != "В гайде этого нет.\nИсточник: none" {
		t.Fatalf("%+v", r)
	}
	r, _ = Answer("how do I fly?", nil, nil, noAbout, device(0.1, 0.2, nil), retell)
	if r.Text != "general\nИсточник: none" {
		t.Fatalf("viperBar: %+v", r)
	}
}

func TestRetellSetLeadsWithTheGuideIntroAndKeepsCaps(t *testing.T) {
	c := func(id string) Candidate { p, _ := PageByID(id); return pageCandidate(p) }
	all := []scored{{0.9, c("calls:2")}, {0.85, c("calls:3")}, {0.95, c("keys:1")}, {0.5, c("files:0")}}
	set := RetellSet(all, c("calls:2"))
	var ids []string
	for _, x := range set {
		ids = append(ids, x.ID)
	}
	if got := strings.Join(ids, ","); got != "calls:0,calls:2,calls:3,keys:1" && got != "calls:0,calls:2,calls:3" {
		t.Fatalf("set %s", got)
	}
	if set[0].ID != "calls:0" || len(set) > Retold {
		t.Fatalf("%v", ids)
	}
}

func TestCleanStripsThinkAndSourceLines(t *testing.T) {
	if got := Clean("<think>x</think>\n Answer. \nИсточник: keys:1"); got != "Answer." {
		t.Fatalf("%q", got)
	}
}

func TestGuidesEmbedded(t *testing.T) {
	if n := len(Pages()); n != 148 {
		t.Fatalf("%d pages", n)
	}
	for _, id := range []string{"keys:0", "calls:0", "guides:0", "pro:price"} {
		if p, ok := PageByID(id); !ok || p.EN == "" || p.RU == "" {
			t.Fatalf("page %s missing or half empty", id)
		}
	}
	if !strings.Contains(Pages()[0].ID, ":") {
		t.Fatal("ids are guide:n")
	}
}

func TestBM25FindsThePageForAQuestion(t *testing.T) {
	top := TopPages("how do I turn on P2P?", 8)
	if len(top) != 8 {
		t.Fatal(len(top))
	}
	if r := TopPages("звонки идут напрямую или через сервер?", 3); !strings.HasPrefix(r[0].ID, "calls") && !strings.HasPrefix(r[0].ID, "network") && !strings.HasPrefix(r[0].ID, "route") {
		t.Fatalf("calls question hit %s", r[0].ID)
	}
}

func TestRerankPromptIsTheAppsRawFormat(t *testing.T) {
	want := "<|im_start|>system\nJudge whether the Document meets the requirements based on the Query and the Instruct provided. Note that the answer can only be \"yes\" or \"no\".<|im_end|>\n<|im_start|>user\n" +
		"<Instruct>: Given a user question about the Viper messenger app, judge whether this guide page answers it\n<Query>: Q\n<Document>: D<|im_end|>\n<|im_start|>assistant\n<think>\n\n</think>\n\n"
	if got := RerankPrompt("Q", "D"); got != want {
		t.Fatalf("%q", got)
	}
}
