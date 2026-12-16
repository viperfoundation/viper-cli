//go:build shots

package main

// Bot tab screenshots from REAL data: BOT_SHOTS=<out dir> VIPER_BOT_DIR=<viper-cli-bot>; BOT_SHOTS_BUY=1 also places ONE $10 OKX DEMO
// market buy through the tab (o, y) and shoots the dialog and the result.
//
//	BOT_SHOTS=/dir VIPER_BOT_DIR=~/Desktop/viper-quant go test -tags shots -run TestBotShots .

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func TestBotShots(t *testing.T) {
	out := os.Getenv("BOT_SHOTS")
	if out == "" {
		t.Skip("BOT_SHOTS not set")
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	write := func(name string, m tuiModel) {
		if err := os.WriteFile(filepath.Join(out, name+".ansi"), []byte(m.View()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := testTUI(t)
	m.w, m.h, m.relay = 118, 29, "online"
	m = feed(m, m.openBot()().(botLoadedMsg))
	prefix := os.Getenv("BOT_PREFIX")
	write(prefix+"overview", m)
	for _, k := range []rune{'k', 't', 'f'} {
		m, _ = press(m, runeKey(k))
		write(prefix+"confirm-"+string(k), m)
		m, _ = press(m, runeKey('n'))
	}
	if os.Getenv("BOT_SHOTS_BUY") == "" {
		return
	}
	if f := os.Getenv("BOT_REPLAY"); f != "" { // shoot a buy that was already placed: its saved answer, no new order
		b, _ := os.ReadFile(f)
		m = feed(m, botDoneMsg{title: "buy $10 BTC on OKX demo trading", out: string(b)})
		m = feed(m, m.refreshBot()().(botLoadedMsg))
		write(prefix+"bought", m)
		return
	}
	m, _ = press(m, runeKey('o'))
	write(prefix+"confirm-o", m)
	m, cmd := press(m, runeKey('y'))
	write(prefix+"running", m)
	for _, c := range cmd().(tea.BatchMsg) {
		if d, ok := c().(botDoneMsg); ok {
			m = feed(m, d)
			m = feed(m, m.refreshBot()().(botLoadedMsg))
		}
	}
	write(prefix+"bought", m)
}
