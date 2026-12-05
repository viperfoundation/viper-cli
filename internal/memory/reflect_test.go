package memory

import (
	"reflect"
	"strings"
	"testing"

	"github.com/viperfoundation/viper-cli/internal/aipack"
)

// Port of ViperTests/AIReflectTests.swift: a scripted model, no network.

const q = "Как обменяться публичными ключами без интернета?"

func hasPrefixAny(ids []string, p string) bool {
	for _, id := range ids {
		if strings.HasPrefix(id, p) {
			return true
		}
	}
	return false
}

func ids(ps []aipack.Page) (o []string) {
	for _, p := range ps {
		o = append(o, p.ID)
	}
	return
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestTheQuestionAloneMissesTheBluetoothPages(t *testing.T) {
	if got := ids(aipack.TopPages(q, 6)); hasPrefixAny(got, "bluetooth:") {
		t.Fatalf("question alone already finds %v", got)
	}
}

func TestOtherWordsFindThemAndAnInventedMenuIsCaught(t *testing.T) {
	var asked []string
	invented := "Откройте профиль → «Поделиться» → «Bluetooth».\nSources: publicKey:0"
	checked := "Без интернета — через Bluetooth рядом: нажмите «Connect» в ⚡ чата, собеседник нажмёт «Allow». " +
		"Потом откройте профиль и сравните ключ.\nSources: bluetooth:1, bluetooth:2"
	r, err := Run(q, func(p string, _ int) (string, error) {
		asked = append(asked, p)
		switch len(asked) {
		case 1:
			return "1. Bluetooth nearby\n- no internet needed\nphone to phone\nconnect nearby people\n«Люди рядом»\nбез интернета", nil
		case 2:
			return invented, nil
		}
		return checked, nil
	}, func(Result) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Phrases) != 6 || r.Phrases[0] != "Bluetooth nearby" {
		t.Fatalf("phrases %q", r.Phrases)
	}
	if !contains(r.Pages, "bluetooth:1") || !contains(r.Pages, "bluetooth:2") {
		t.Fatalf("pages %v", r.Pages)
	}
	if len(asked) != 3 || !strings.Contains(asked[2], "«Поделиться»") {
		t.Fatalf("asked %d, fix prompt must name the unsupported menu", len(asked))
	}
	if len(r.Unsupported) != 0 || !reflect.DeepEqual(r.Sources, []string{"bluetooth:1", "bluetooth:2"}) || !r.CanKeep() || strings.Contains(r.Answer, "Sources:") {
		t.Fatalf("result %+v", r)
	}
}

func scripted(think, answer string) func(string, int) (string, error) {
	return func(p string, _ int) (string, error) {
		if strings.Contains(p, "search phrases") {
			return think, nil
		}
		return answer, nil
	}
}

func TestAnAnswerThatStaysInventedCannotBeKept(t *testing.T) {
	r, _ := Run(q, scripted("Bluetooth nearby", "Нажмите «Поделиться» → «Bluetooth».\nSources: bluetooth:1"), func(Result) {})
	if !reflect.DeepEqual(r.Unsupported, []string{"Поделиться"}) || r.CanKeep() {
		t.Fatalf("%+v", r)
	}
}

func TestAnAnswerThatNamesNoStepCannotBeKept(t *testing.T) {
	r, _ := Run(q, scripted("share public key", "Публичный ключ — ваш адрес: показывайте кому угодно.\nSources: keys:0"), func(Result) {})
	if len(r.Unsupported) != 0 || r.CanKeep() {
		t.Fatalf("%+v", r)
	}
}

func TestTheNamedGuideComesFirstEvenWhenWordsPointElsewhere(t *testing.T) {
	thought := "Guides: Bluetooth: friends nearby, Public key\nExchange public keys via Bluetooth\nSend public key file offline"
	g := GuidesNamed(thought)
	if !reflect.DeepEqual(g, []string{"bluetooth", "publicKey"}) {
		t.Fatalf("guides %v", g)
	}
	for _, p := range Phrases(thought) {
		if strings.Contains(p, "Guides") {
			t.Fatal("the Guides line is not a phrase")
		}
	}
	got := ids(Pages(q, Phrases(thought), g))
	for _, id := range got[:2] {
		if !strings.HasPrefix(id, "bluetooth:") {
			t.Fatalf("pages %v", got)
		}
	}
	for _, id := range got[2:4] {
		if !strings.HasPrefix(id, "publicKey:") {
			t.Fatalf("pages %v", got)
		}
	}
}

func TestTheThinkStepSeesEveryGuide(t *testing.T) {
	if !strings.Contains(ThinkPrompt(q), "Chat with no internet") {
		t.Fatal("catalog missing")
	}
}

func TestNotInTheGuidesIsNotKept(t *testing.T) {
	r, _ := Run("Как заказать пиццу?", scripted("pizza", "NOT IN THE GUIDES"), func(Result) {})
	if !r.NotInGuides || r.CanKeep() {
		t.Fatalf("%+v", r)
	}
}

func TestClaimsReadQuotesAndPaths(t *testing.T) {
	if got := Claims("Нажмите «Настройки → Связь», затем \"Allow\".\nSources: x"); !reflect.DeepEqual(got, []string{"Настройки", "Связь", "Allow"}) {
		t.Fatalf("%q", got)
	}
	if got := Phrases("1) one\n• two\n\"three\""); !reflect.DeepEqual(got, []string{"one", "two", "three"}) {
		t.Fatalf("%q", got)
	}
}
