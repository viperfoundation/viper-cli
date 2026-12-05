package main

import (
	"strings"
	"testing"
)

func TestKnowledgeScreen(t *testing.T) {
	m := testTUI(t)
	m, _ = press(m, rn('3'))
	m = typeText(m, "/")
	if v := m.View(); !strings.Contains(v, "/knowledge") {
		t.Fatal("palette lacks /knowledge")
	}
	m = typeText(m, "knowledge")
	m, _ = press(m, kEnter) // palette completes, Enter again runs
	if m.ov != ovKnow {
		m, _ = press(m, kEnter)
	}
	if m.ov != ovKnow || !strings.Contains(m.View(), "Viper guides") {
		t.Fatal("screen not open")
	}
	first := knowGuides()[0].ID
	m, _ = press(m, rn(' '))
	if len(m.st.Know.GuidesOff) != 1 || m.st.Know.GuidesOff[0] != first {
		t.Fatalf("space did not switch %s off: %v", first, m.st.Know.GuidesOff)
	}
	m, _ = press(m, rn('a'))
	m = typeText(m, "Pet")
	m, _ = press(m, kEnter)
	m = typeText(m, "My cat is called Tom")
	m, _ = press(m, kEnter)
	if len(m.st.Know.Items) != 1 || m.st.Know.Items[0].Title != "Pet" {
		t.Fatalf("item not added: %+v", m.st.Know.Items)
	}
	for range knowGuides() {
		m, _ = press(m, kDown)
	}
	m, _ = press(m, rn('e'))
	m, _ = press(m, kEnter) // title kept, to the text
	m = typeText(m, " today")
	m, _ = press(m, kEnter)
	if m.st.Know.Items[0].Text != "My cat is called Tom today" {
		t.Fatalf("edit: %+v", m.st.Know.Items)
	}
	m, _ = press(m, rn('d'), rn('y'))
	if len(m.st.Know.Items) != 0 {
		t.Fatal("delete failed")
	}
	m, _ = press(m, kEsc)
	if m.ov != ovNone {
		t.Fatal("Esc did not close")
	}
}
