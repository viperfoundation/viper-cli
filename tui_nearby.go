package main

// The Nearby overlay (/nearby in a chat), as the app's People Nearby sheet: the Viper people in Bluetooth range with a
// distance hint and their link state; Enter asks for a link or hangs up. Data: the same bleEngine as /nearby and /ble.

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// nearbySource is what the overlay needs of the Bluetooth engine (*bleEngine; a fake in tests).
type nearbySource interface {
	Nearby() []bleNearby
	Request(key string)
	Disconnect(key string)
}

type nearbyTick struct{}

var nearbyEvery = time.Second

func nearbyTickCmd() tea.Cmd {
	return tea.Tick(nearbyEvery, func(time.Time) tea.Msg { return nearbyTick{} })
}

// nearbyDistance is the app's NearbyDistance.label: RSSI at 1 m -59 dBm, path loss 2.2; "" = no reading.
func nearbyDistance(rssi int) string {
	if rssi >= 0 || rssi <= -100 {
		return ""
	}
	d := math.Min(math.Max(math.Pow(10, float64(-59-rssi)/22), 0.1), 99)
	switch {
	case d < 1:
		return "< 1 m"
	case d < 10:
		return fmt.Sprintf("~%d m", int(math.Round(d)))
	case d < 30:
		return fmt.Sprintf("~%d m", int(math.Round(d/5))*5)
	}
	return "30+ m"
}

// nearbyOff is the line shown instead of the list when there is no engine, "" when there is one.
func (m tuiModel) nearbyOff() string {
	switch {
	case !bleBuilt:
		return "This build has no Bluetooth (build with -tags ble)."
	case m.ble == nil:
		return "Bluetooth is off: start without -ble=false to use it."
	}
	return ""
}

func (m tuiModel) openNearby() (tea.Model, tea.Cmd) {
	m.ov = ovNearby
	m.nsel = ""
	return m, nearbyTickCmd()
}

// nearbyList is the engine's list; the selection follows the key, so a re-sort by signal does not move it.
func (m tuiModel) nearbyList() []bleNearby {
	if m.ble == nil {
		return nil
	}
	return m.ble.Nearby()
}

func (m tuiModel) nearbyIndex(list []bleNearby) int {
	for i, n := range list {
		if n.Key == m.nsel {
			return i
		}
	}
	return 0
}

func (m tuiModel) nearbyKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	list := m.nearbyList()
	i := m.nearbyIndex(list)
	switch k.String() {
	case "esc", "q":
		m.ov = ovNone
	case "up":
		if i > 0 {
			m.nsel = list[i-1].Key
		}
	case "down":
		if i+1 < len(list) {
			m.nsel = list[i+1].Key
		}
	case "enter":
		if len(list) == 0 {
			return m, nil
		}
		n := list[i]
		m.nsel = n.Key
		if n.Linked || n.Asked { // a link, or a request still open: hang up / withdraw
			m.ble.Disconnect(n.Key)
			m.flash = tr("Bluetooth: disconnected from ") + m.name(n.Key)
		} else {
			m.ble.Request(n.Key)
			m.flash = tr("Bluetooth: asked ") + m.name(n.Key) + tr(" for a link; they have to tap Allow (up to 60 s)")
		}
	}
	return m, nil
}

func (m tuiModel) nearbyView() string {
	hint := dim.Render(tr("↑↓ choose · Enter connect / disconnect · Esc close"))
	if off := m.nearbyOff(); off != "" {
		return card(tr("Nearby"), warn.Render(off), "", dim.Render(tr("Esc close")))
	}
	list := m.nearbyList()
	if len(list) == 0 {
		return card(tr("Nearby"), dim.Render(tr("Nobody in range. They must be visible (Settings, Visible to people nearby).")), "", dim.Render(tr("Esc close")))
	}
	sel := m.nearbyIndex(list)
	var rows []string
	for i, n := range list {
		state, st := "found", dim
		switch {
		case n.Linked:
			state, st = "linked", lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
		case n.Asked:
			state = "waiting for them to allow"
		}
		sig := nearbyDistance(n.RSSI)
		if sig == "" {
			sig = "distance unknown"
		}
		l := fmt.Sprintf("%-18s %-16s %s", snip(m.name(n.Key), 18), sig, st.Render(state))
		if i == sel {
			l = lipgloss.NewStyle().Background(lipgloss.Color("23")).Render(l)
		}
		rows = append(rows, l)
	}
	return card(tr("Nearby"), strings.Join(rows, "\n"), "", hint)
}
