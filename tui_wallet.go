package main

// The old TUI's Wallet window and "/" command palette (same cards, colours and key hints as the Profile window).
// The wallet is the identity key's TON wallet (wallet.go); every money move needs an explicit `y` in a confirm step.
// Network calls run as tea.Cmds, so the screen never waits for a liteserver.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
)

type walletState int

const (
	wsMain walletState = iota
	wsForm
	wsConfirm
)

type walletWin struct {
	state       walletState
	amt, to     textinput.Model
	field       int
	prompt      string
	do          func() tea.Cmd // runs only after `y`
	msg         string
	msgErr      bool
	bal, active string
	loading     bool
}

type walletInfoMsg struct {
	bal, active string
	err         error
}
type walletTxMsg struct {
	what string
	hash []byte
	err  error
}
type cmdDone struct{ line, out string }

func newWalletWin() walletWin {
	a := textinput.New()
	a.Placeholder = "amount in TON, e.g. 0.1"
	a.Prompt = ""
	a.CharLimit = 24
	t := textinput.New()
	t.Placeholder = "recipient public key (64 hex)"
	t.Prompt = ""
	t.CharLimit = 64
	return walletWin{amt: a, to: t, bal: "…", active: "…"}
}

// openWallet shows the window and starts a balance refresh.
func (m *tuiModel) openWallet() tea.Cmd {
	if m.wallet == nil {
		m.flash = "wallet is not available"
		return nil
	}
	m.ov = ovWallet
	m.wal.state, m.wal.do, m.wal.msg, m.wal.msgErr = wsMain, nil, "", false
	return m.refreshWallet()
}

func (m *tuiModel) refreshWallet() tea.Cmd {
	m.wal.loading = true
	w := m.wallet
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		bal, active, err := w.info(ctx)
		return walletInfoMsg{bal.String(), active, err}
	}
}

func (m tuiModel) walletAddr() string {
	if m.wallet == nil {
		return ""
	}
	a, err := m.wallet.myAddress()
	if err != nil {
		return ""
	}
	return a.String()
}

func (m *tuiModel) walletErr(err error) {
	m.wal.msg, m.wal.msgErr, m.wal.state = err.Error(), true, wsMain
}

// askSend prepares the confirm step for sending amt to a peer's wallet.
func (m *tuiModel) askSend(peer string, amt tlb.Coins) {
	to, err := m.wallet.sendTarget(peer)
	if err != nil {
		m.walletErr(err)
		return
	}
	w := m.wallet
	m.wal.state, m.wal.msg, m.wal.msgErr = wsConfirm, "", false
	m.wal.prompt = fmt.Sprintf("Send %s TON to %s (peer %s) on %s?", amt.String(), to, shortKey(peer), w.net)
	m.wal.do = m.transferCmd("Sent "+amt.String()+" TON", to, amt, false)
}

func (m *tuiModel) askActivate() {
	to, coins, err := m.wallet.activateTarget()
	if err != nil {
		m.walletErr(err)
		return
	}
	m.wal.state, m.wal.msg, m.wal.msgErr = wsConfirm, "", false
	m.wal.prompt = fmt.Sprintf("Activate: send %s TON to bouncer %s on %s (it is returned)?", coins.String(), to, m.wallet.net)
	m.wal.do = m.transferCmd("Activation sent", to, coins, true)
}

func (m *tuiModel) transferCmd(what string, to *address.Address, amt tlb.Coins, bounce bool) func() tea.Cmd {
	w := m.wallet
	return func() tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			h, err := w.doTransfer(ctx, to, amt, bounce)
			return walletTxMsg{what, h, err}
		}
	}
}

func (m tuiModel) walletKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	w := &m.wal
	switch w.state {
	case wsConfirm:
		if k.String() == "y" { // only a plain y moves money
			do := w.do
			w.state, w.do, w.msg, w.msgErr = wsMain, nil, "sending…", false
			return m, do()
		}
		w.state, w.do, w.msg, w.msgErr = wsMain, nil, "cancelled, nothing sent", false
		return m, nil
	case wsForm:
		switch k.String() {
		case "esc":
			w.state = wsMain
		case "tab", "shift+tab", "up", "down":
			m.walletField(1 - w.field)
		case "enter":
			if w.field == 0 {
				m.walletField(1)
				break
			}
			amt, err := parseAmount(strings.TrimSpace(w.amt.Value()))
			if err != nil {
				m.walletErr(err)
				w.state = wsForm
				m.walletField(0)
				break
			}
			m.askSend(strings.ToLower(strings.TrimSpace(w.to.Value())), amt)
		default:
			var cmd tea.Cmd
			if w.field == 0 {
				w.amt, cmd = w.amt.Update(k)
			} else {
				w.to, cmd = w.to.Update(k)
			}
			return m, cmd
		}
		return m, nil
	}
	switch k.String() {
	case "esc", "q":
		m.ov = ovNone
	case "c", "enter":
		if err := m.copy(m.walletAddr()); err != nil {
			m.flash = "copy failed; select the address with the mouse"
		} else {
			m.flash = "Wallet address is copied"
		}
	case "r":
		return m, m.refreshWallet()
	case "a":
		m.askActivate()
	case "s":
		w.state, w.msg, w.msgErr = wsForm, "", false
		w.amt.SetValue("")
		w.to.SetValue("")
		if p := m.current(); p != m.me { // the open chat's peer is the default recipient
			w.to.SetValue(p)
		}
		m.walletField(0)
	}
	return m, nil
}

func (m *tuiModel) walletField(f int) {
	m.wal.field = f
	if f == 0 {
		m.wal.amt.Focus()
		m.wal.to.Blur()
	} else {
		m.wal.to.Focus()
		m.wal.amt.Blur()
	}
}

func (m tuiModel) walletView() string {
	w := m.wal
	row := func(k, v string) string { return lipgloss.NewStyle().Foreground(accent).Width(10).Render(k) + v }
	status := map[string]string{"yes": green.Render("active"), "no": warn.Render("not active (press a to activate)"),
		"unknown": dim.Render("unknown"), "…": dim.Render("…")}[w.active]
	bal := w.bal
	if w.loading {
		bal += dim.Render("  refreshing…")
	} else if bal != "…" {
		bal += " TON"
	}
	lines := []string{
		row("Network", m.wallet.net),
		row("Address", bold.Render(m.walletAddr())),
		row("Balance", bal),
		row("Status", status),
		"",
	}
	hint := "a activate · s send · r refresh · c copy address · Esc close"
	field := func(i int, label string, in textinput.Model) string {
		in.Width = 62
		c := lipgloss.Color("240")
		if w.field == i {
			c = accent
		}
		return label + "\n" + lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c).Width(64).Render(in.View())
	}
	switch w.state {
	case wsForm:
		lines = append(lines, field(0, "Amount (TON)", w.amt), field(1, "To (public key; default: the open chat)", w.to))
		hint = "Enter next / review · Tab switch field · Esc back"
	case wsConfirm:
		lines = append(lines, bold.Render(w.prompt), "", warn.Render("Press y to confirm. Any other key cancels."))
		hint = "y confirm · any other key cancels"
	default:
		lines = append(lines, "Activate sends a small amount to the first bouncer in wallet.json (it is returned).", "Send pays the person in the open chat, or any key you type.")
	}
	if w.msg != "" {
		st := green
		if w.msgErr {
			st = red
		}
		lines = append(lines, "", st.Render(w.msg))
	}
	if m.flash != "" {
		lines = append(lines, green.Render(m.flash))
	}
	return card("Wallet", append(lines, "", dim.Render(hint))...)
}

// ---- "/" command palette ----

// palette: the registry commands matching what is typed after a leading "/" (empty once a space is typed).
func (m tuiModel) palette() []cmdSpec {
	v := m.input.Value()
	if m.focus != focusInput || m.ov != ovNone || !strings.HasPrefix(v, "/") || strings.Contains(v, " ") {
		return nil
	}
	var out []cmdSpec
	for _, c := range registry {
		if strings.HasPrefix(c.Name, v) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m tuiModel) paletteView(items []cmdSpec, w int) string {
	var ls []string
	for i, c := range items {
		l := lipgloss.NewStyle().Foreground(accent).Render(c.Usage) + dim.Render("  "+c.Help)
		l = ansi.Truncate(l, w-2, "…")
		if i == m.palSel {
			l = lipgloss.NewStyle().Background(lipgloss.Color("23")).Width(w - 2).Render(ansi.Strip(l))
		}
		ls = append(ls, l)
	}
	ls = append(ls, dim.Render("Tab/Enter complete · ↑↓ choose"))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Width(w - 2).Render(strings.Join(ls, "\n"))
}

// placeAt draws fg over bg with its top-left corner at (x, y).
func placeAt(bg, fg string, x, y, w int) string {
	bl := strings.Split(bg, "\n")
	fw := lipgloss.Width(fg)
	for i, l := range strings.Split(fg, "\n") {
		j := y + i
		if j < 0 || j >= len(bl) {
			continue
		}
		left := ansi.Truncate(bl[j], x, "")
		left += strings.Repeat(" ", max(0, x-lipgloss.Width(left)))
		bl[j] = ansi.Truncate(left+l+ansi.TruncateLeft(bl[j], x+fw, ""), w, "")
	}
	return strings.Join(bl, "\n")
}

// paletteKey handles the keys the open palette takes; ok=false lets the key through to the input.
func (m tuiModel) paletteKey(k tea.KeyMsg, items []cmdSpec) (tuiModel, bool) {
	m.palSel = min(m.palSel, len(items)-1)
	switch k.String() {
	case "up":
		m.palSel = max(0, m.palSel-1)
	case "down":
		m.palSel = min(len(items)-1, m.palSel+1)
	case "tab", "enter":
		if k.String() == "enter" && m.input.Value() == items[m.palSel].Name {
			return m, false // the full name is typed: run it
		}
		m.input.SetValue(items[m.palSel].Name + " ")
		m.input.CursorEnd()
	default:
		return m, false
	}
	return m, true
}

// command runs one "/…" line typed in the open chat. It never becomes a chat message.
func (m tuiModel) command(line string) (tea.Model, tea.Cmd) {
	name, _, _ := strings.Cut(line, " ")
	known := false
	for _, c := range registry {
		known = known || c.Name == name
	}
	if !known {
		m.flash = "unknown command " + name + " (type / to list them)"
		return m, nil
	}
	peer := m.current()
	switch name {
	case "/wallet":
		args, err := parseWalletArgs(line)
		if err != nil {
			m.flash = err.Error()
			return m, nil
		}
		cmd := m.openWallet()
		switch args.sub {
		case "send":
			to := args.to
			if to == "" {
				to = peer
			}
			if to == m.me && args.to == "" {
				m.walletErr(fmt.Errorf("open a chat with a person first, or: /wallet send %s to <public_key>", args.amount.String()))
			} else if m.ov == ovWallet {
				m.askSend(strings.ToLower(to), args.amount)
			}
		case "activate":
			if m.ov == ovWallet {
				m.askActivate()
			}
		}
		return m, cmd
	case "/p2p":
		if line == "/p2p" {
			if peer == m.me {
				m.flash = "open a chat with a person first, or: /p2p <public_key>"
				return m, nil
			}
			line += " " + peer
		}
	case "exit":
		return m, tea.Quit
	}
	if m.run == nil {
		m.flash = "not connected to the relay yet"
		return m, nil
	}
	run := m.run
	return m, func() tea.Msg { return cmdDone{line, run(line)} }
}
