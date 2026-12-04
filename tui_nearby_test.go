package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type fakeNearby struct {
	list          []bleNearby
	asked, hungUp []string
}

func (f *fakeNearby) Nearby() []bleNearby { return f.list }
func (f *fakeNearby) Request(k string)    { f.asked = append(f.asked, k) }
func (f *fakeNearby) Disconnect(k string) { f.hungUp = append(f.hungUp, k) }

func nearbyModel(t *testing.T, f *fakeNearby) tuiModel {
	m := testTUI(t)
	m.focusTo(focusInput)
	if f != nil {
		m.ble = f
	}
	m = typeText(m, "/nearby")
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	return m
}

func TestNearbyOverlayKeys(t *testing.T) {
	if !bleBuilt {
		t.Skip("needs the ble build")
	}
	f := &fakeNearby{list: []bleNearby{{Key: strings.Repeat("a", 64), RSSI: -60}, {Key: strings.Repeat("b", 64), RSSI: -80, Linked: true}}}
	m := nearbyModel(t, f)
	if m.ov != ovNearby {
		t.Fatalf("overlay not open, ov=%v flash=%q", m.ov, m.flash)
	}
	v := ansi.Strip(m.View())
	for _, want := range []string{"Nearby", "found", "linked", "~1 m"} {
		if !strings.Contains(v, want) {
			t.Fatalf("view lacks %q:\n%s", want, v)
		}
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEnter}) // first row, not linked: ask
	if len(f.asked) != 1 || f.asked[0] != f.list[0].Key {
		t.Fatalf("asked %v", f.asked)
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyEnter}) // linked row: hang up
	if len(f.hungUp) != 1 || f.hungUp[0] != f.list[1].Key {
		t.Fatalf("hung up %v", f.hungUp)
	}
	f.list[0], f.list[1] = f.list[1], f.list[0] // a re-sort keeps the selection on the same person
	if f.list[m.nearbyIndex(f.list)].Key != strings.Repeat("b", 64) {
		t.Fatal("selection moved with the sort")
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.ov != ovNone {
		t.Fatal("Esc did not close")
	}
}

func TestNearbyOverlayOff(t *testing.T) {
	m := nearbyModel(t, nil)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Bluetooth") {
		t.Fatalf("no Bluetooth line:\n%s", v)
	}
	if bleBuilt {
		if !strings.Contains(m.nearbyOff(), "-ble=false") {
			t.Fatal(m.nearbyOff())
		}
	} else if !strings.Contains(m.nearbyOff(), "no Bluetooth") {
		t.Fatal(m.nearbyOff())
	}
}

func TestNearbyDistanceAndDefault(t *testing.T) {
	for rssi, want := range map[int]string{-59: "~1 m", -45: "< 1 m", -80: "~9 m", -100: "", 0: ""} {
		if got := nearbyDistance(rssi); got != want {
			t.Errorf("rssi %d: %q, want %q", rssi, got, want)
		}
	}
	// on by default only in a ble build; bot mode stays off unless -ble was given; -ble=false always wins
	if got := bleWanted(bleBuilt, false, false); got != bleBuilt {
		t.Error("default")
	}
	if bleWanted(true, true, false) || !bleWanted(true, true, true) || bleWanted(false, false, true) {
		t.Error("bot / explicit off")
	}
}
