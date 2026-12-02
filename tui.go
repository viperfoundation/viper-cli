package main

// TUI (-tui): the full-screen interface for people. Raw mode (main.go, commands.go) stays the default for scripts
// and AI agents. The TUI is a thin layer: commands run through the same registry (session.dispatch), incoming
// messages come from the same handler (ClientRelay.onIncoming, no second decryption), and everything the handlers
// print is captured and shown inline as the status line. Tabs: Chats and Wallet.

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Messages into the model.
type (
	incomingMsg struct{ from, text string }
	logMsg      string // a line a handler printed
	cmdDone     struct{ quit bool }
	confirmAsk  struct {
		prompt string
		reply  chan bool
	}
	balanceMsg struct {
		bal, active string
		err         error
	}
)

type tuiLine struct {
	mine bool
	text string
	at   time.Time
}

type tuiChat struct {
	key    string
	msgs   []tuiLine
	unread int
}

const (
	tabChats = iota
	tabWallet
	listWidth = 30
)

// tuiExtra are commands only the TUI knows (the registry is raw mode's).
var tuiExtra = []cmdSpec{{Name: "/chat", Usage: "/chat <public_key>", Help: "open a new chat with this key"}}

type tuiModel struct {
	sess   *session
	send   func(tea.Msg) // program.Send: lets the command goroutine ask for a confirmation
	me     string
	w, h   int
	tab    int
	chats  []*tuiChat // [0] is Saved Messages (my own key)
	sel    int
	in     textinput.Model
	pal    int // selected palette row
	status []string

	confirm *confirmAsk

	addr, bal, active string
	form              bool // wallet send form
	amt, to           textinput.Model
	formFocus         int
}

func newTUIModel(s *session, send func(tea.Msg)) *tuiModel {
	me := publicKeyToHex(s.c.publicKey)
	m := &tuiModel{sess: s, send: send, me: me, w: 100, h: 30, chats: []*tuiChat{{key: me}}, bal: "-", active: "unknown"}
	m.in = textinput.New()
	m.in.Prompt = "> "
	m.in.Placeholder = "message, or / for commands"
	m.in.Focus()
	m.amt, m.to = textinput.New(), textinput.New()
	m.amt.Prompt, m.to.Prompt = "Amount (TON): ", "To (public key): "
	m.to.CharLimit = 64
	if s.wallet != nil {
		if a, err := s.wallet.myAddress(); err == nil {
			m.addr = a.String()
		}
	}
	s.confirm = func(prompt string) bool {
		ask := confirmAsk{prompt, make(chan bool, 1)}
		m.send(ask)
		return <-ask.reply
	}
	return m
}

func (m *tuiModel) Init() tea.Cmd { return nil }

func (m *tuiModel) peer() string { return m.chats[m.sel].key }

func (m *tuiModel) chatFor(key string) *tuiChat {
	for _, c := range m.chats {
		if c.key == key {
			return c
		}
	}
	c := &tuiChat{key: key}
	m.chats = append(m.chats, c)
	return c
}

func (m *tuiModel) note(s string) {
	m.status = append(m.status, strings.TrimSpace(ansi.Strip(s)))
	if len(m.status) > 2 {
		m.status = m.status[1:]
	}
}

// exec runs one line through the registry off the UI goroutine (wallet commands use the network).
func (m *tuiModel) exec(line string) tea.Cmd {
	s := m.sess
	return func() tea.Msg {
		s.dispatch(line)
		return cmdDone{s.quit}
	}
}

type paletteItem struct{ name, usage, help string }

// palette: every command (registry + TUI extras) whose name starts with what is typed after "/".
func (m *tuiModel) palette() []paletteItem {
	v := m.in.Value()
	if !strings.HasPrefix(v, "/") || strings.Contains(v, " ") {
		return nil
	}
	var out []paletteItem
	for _, c := range append(append([]cmdSpec{}, registry...), tuiExtra...) {
		if strings.HasPrefix(c.Name, v) && strings.HasPrefix(c.Name, "/") {
			out = append(out, paletteItem{c.Name, c.Usage, c.Help})
		}
	}
	return out
}

func validKey(k string) bool {
	_, err := hexToPublicKey(k)
	return err == nil
}

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.in.Width = m.w - 4
		return m, nil
	case incomingMsg:
		c := m.chatFor(msg.from)
		c.msgs = append(c.msgs, tuiLine{false, msg.text, time.Now()})
		if c != m.chats[m.sel] {
			c.unread++
		}
		return m, nil
	case logMsg:
		if strings.TrimSpace(string(msg)) != "" {
			m.note(string(msg))
		}
		return m, nil
	case cmdDone:
		if msg.quit {
			return m, tea.Quit
		}
		return m, nil
	case confirmAsk:
		m.confirm = &msg
		return m, nil
	case balanceMsg:
		if msg.err != nil {
			m.note("[warn] balance unavailable: " + msg.err.Error())
			return m, nil
		}
		m.bal, m.active = msg.bal, msg.active
		return m, nil
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *tuiModel) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	if s == "ctrl+c" {
		return m, tea.Quit
	}
	if m.confirm != nil { // explicit confirmation: only "y" sends
		m.confirm.reply <- (s == "y" || s == "Y")
		m.confirm = nil
		return m, nil
	}
	switch s {
	case "ctrl+1", "f1":
		m.tab = tabChats
		return m, nil
	case "ctrl+2", "f2":
		m.tab = tabWallet
		return m, nil
	}
	if m.tab == tabWallet {
		return m.walletKey(k)
	}
	pal := m.palette()
	switch s {
	case "tab":
		if len(pal) == 0 {
			m.tab = tabWallet
			return m, nil
		}
		m.complete(pal)
		return m, nil
	case "up", "down":
		d := map[string]int{"up": -1, "down": 1}[s]
		if len(pal) > 0 {
			m.pal = (m.pal + d + len(pal)) % len(pal)
		} else if n := m.sel + d; n >= 0 && n < len(m.chats) {
			m.sel, m.chats[n].unread = n, 0
		}
		return m, nil
	case "esc":
		m.in.SetValue("")
		return m, nil
	case "enter":
		if len(pal) > 0 && m.in.Value() != pal[m.pal%len(pal)].name {
			m.complete(pal)
			return m, nil
		}
		line := strings.TrimSpace(m.in.Value())
		m.in.SetValue("")
		m.pal = 0
		return m, m.submit(line)
	}
	var cmd tea.Cmd
	m.in, cmd = m.in.Update(k)
	m.pal = 0
	return m, cmd
}

func (m *tuiModel) complete(pal []paletteItem) {
	m.in.SetValue(pal[m.pal%len(pal)].name + " ")
	m.in.CursorEnd()
	m.pal = 0
}

// submit handles a line from the input: a command (registry) or a chat message to the open chat's peer.
func (m *tuiModel) submit(line string) tea.Cmd {
	if line == "" {
		return nil
	}
	peer := m.peer()
	if !strings.HasPrefix(line, "/") && line != "exit" {
		if peer != m.me { // a message to myself comes back from the relay and is shown then
			c := m.chats[m.sel]
			c.msgs = append(c.msgs, tuiLine{true, line, time.Now()})
		}
		return m.exec("/msg " + peer + " " + line)
	}
	f := strings.Fields(line)
	switch {
	case f[0] == "/chat":
		if len(f) != 2 || !validKey(f[1]) {
			m.note("[warn] Usage: /chat <public_key> (64 hex characters)")
			return nil
		}
		m.chatFor(f[1])
		for i, c := range m.chats {
			if c.key == f[1] {
				m.sel = i
			}
		}
		return nil
	case f[0] == "/wallet" && len(f) == 3 && f[1] == "send": // the open chat's peer is the recipient; never a chat message
		line += " to " + peer
	case (f[0] == "/history" || f[0] == "/online") && len(f) == 1:
		line += " " + peer
	case f[0] == "/msg" && len(f) > 2 && validKey(f[1]) && f[1] != m.me:
		c := m.chatFor(f[1])
		c.msgs = append(c.msgs, tuiLine{true, strings.SplitN(line, " ", 3)[2], time.Now()})
	}
	return m.exec(line)
}

func (m *tuiModel) walletKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	if m.form {
		switch s {
		case "esc":
			m.form = false
		case "tab", "shift+tab", "up", "down":
			m.formFocus = 1 - m.formFocus
			m.focusForm()
		case "enter":
			amt, to := strings.TrimSpace(m.amt.Value()), strings.TrimSpace(m.to.Value())
			if amt == "" || to == "" {
				m.note("[warn] amount and recipient key are both needed")
				return m, nil
			}
			m.form = false
			return m, m.exec("/wallet send " + amt + " to " + to) // the handler asks for the confirmation
		default:
			var cmd tea.Cmd
			if m.formFocus == 0 {
				m.amt, cmd = m.amt.Update(k)
			} else {
				m.to, cmd = m.to.Update(k)
			}
			return m, cmd
		}
		return m, nil
	}
	switch s {
	case "tab":
		m.tab = tabChats
	case "r":
		return m, m.refresh()
	case "a":
		return m, m.exec("/wallet activate")
	case "s":
		m.form, m.formFocus = true, 0
		m.amt.SetValue("")
		m.to.SetValue(m.peer()) // default: the selected chat's peer
		m.focusForm()
	}
	return m, nil
}

func (m *tuiModel) focusForm() {
	m.amt.Blur()
	m.to.Blur()
	if m.formFocus == 0 {
		m.amt.Focus()
	} else {
		m.to.Focus()
	}
}

// refresh reads balance and activation off the UI goroutine.
func (m *tuiModel) refresh() tea.Cmd {
	w := m.sess.wallet
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		ch, err := w.connect(ctx)
		if err != nil {
			return balanceMsg{err: err}
		}
		bal, err := ch.Balance(ctx)
		if err != nil {
			return balanceMsg{err: err}
		}
		act := "unknown"
		if ac, ok := ch.(activeChecker); ok {
			if a, err := w.myAddress(); err == nil {
				if on, err := ac.Active(ctx, a); err == nil {
					act = map[bool]string{true: "yes", false: "no (use Activate)"}[on]
				}
			}
		}
		return balanceMsg{bal: bal.String() + " TON", active: act}
	}
}

// ---- view ----

var (
	hdr   = lipgloss.NewStyle().Bold(true)
	tabOn = lipgloss.NewStyle().Reverse(true).Bold(true)
	dim   = lipgloss.NewStyle().Faint(true)
	rev   = lipgloss.NewStyle().Reverse(true)
)

// fit cuts every line to w columns, pads to w, and pads/cuts the block to h lines.
func padLines(lines []string, w, h int) []string {
	out := make([]string, 0, h)
	for _, l := range lines {
		for _, p := range strings.Split(ansi.Hardwrap(l, w, true), "\n") {
			out = append(out, p)
		}
	}
	if len(out) > h {
		out = out[len(out)-h:]
	}
	for len(out) < h {
		out = append(out, "")
	}
	for i, l := range out {
		out[i] = l + strings.Repeat(" ", max(0, w-ansi.StringWidth(l)))
	}
	return out
}

// overlay puts ov over the last lines of base.
func overlay(base, ov []string) []string {
	if len(ov) > len(base) {
		ov = ov[len(ov)-len(base):]
	}
	return append(append([]string{}, base[:len(base)-len(ov)]...), ov...)
}

func short(k string) string {
	if len(k) > 17 {
		return k[:8] + "…" + k[len(k)-8:]
	}
	return k
}

func (m *tuiModel) View() string {
	bh := m.h - 3
	tabs := []string{" Chats ", " Wallet "}
	tabs[m.tab] = tabOn.Render(tabs[m.tab])
	head := hdr.Render(" Viper ") + strings.Join(tabs, " ") + dim.Render("  Tab/F1/F2 switch · Ctrl+C quit · you "+short(m.me))
	var body []string
	if m.tab == tabChats {
		body = m.chatsBody(bh)
	} else {
		body = padLines(m.walletBody(), m.w, bh)
	}
	if m.confirm != nil {
		p := strings.TrimSpace(m.confirm.prompt)
		p = strings.TrimSpace(strings.TrimSuffix(p, "[y/N]"))
		ov := strings.Split(ansi.Hardwrap("CONFIRM: "+p+"  [y = yes, any other key = cancel]", m.w, true), "\n")
		for i := range ov {
			ov[i] = rev.Render(ov[i] + strings.Repeat(" ", max(0, m.w-ansi.StringWidth(ov[i]))))
		}
		body = overlay(body, ov)
	}
	st := ""
	if n := len(m.status); n > 0 {
		st = m.status[n-1]
	}
	bottom := m.in.View()
	if m.tab == tabWallet {
		bottom = dim.Render(" r refresh · a activate · s send")
		if m.form {
			bottom = dim.Render(" Tab next field · Enter continue (confirmation follows) · Esc cancel")
		}
	}
	return strings.Join(append(append([]string{head}, body...), padLines([]string{st}, m.w, 1)[0], bottom), "\n")
}

func (m *tuiModel) chatsBody(bh int) []string {
	var left []string
	for i, c := range m.chats {
		name := short(c.key)
		if i == 0 {
			name = "Saved Messages"
		}
		if c.unread > 0 {
			name += fmt.Sprintf(" (%d)", c.unread)
		}
		l := "  " + name
		if i == m.sel {
			l = rev.Render(padLines([]string{"> " + name}, listWidth, 1)[0])
		}
		left = append(left, l)
	}
	rw := m.w - listWidth - 1
	c := m.chats[m.sel]
	title := "Saved Messages"
	if m.sel > 0 {
		title = c.key
	}
	right := []string{hdr.Render(title), ""}
	for _, l := range c.msgs {
		who := "them"
		if l.mine {
			who = "you "
		}
		right = append(right, fmt.Sprintf("%s %s  %s", dim.Render(l.at.Format("15:04")), who, l.text))
	}
	rightLines := padLines(right[2:], rw, max(0, bh-2))
	rightLines = append(padLines(right[:2], rw, 2), rightLines...)
	if pal := m.palette(); len(pal) > 0 {
		var ov []string
		for i, p := range pal {
			l := ansi.Truncate(fmt.Sprintf("%-10s %s", p.name, p.help), rw, "…")
			if i == m.pal%len(pal) {
				l = rev.Render(ansi.Strip(padLines([]string{l}, rw, 1)[0]))
			}
			ov = append(ov, l)
		}
		sel := pal[m.pal%len(pal)]
		ov = append(ov, dim.Render(ansi.Truncate("usage: "+sel.usage, rw, "…")))
		rightLines = overlay(padLines(rightLines, rw, bh), padLines(ov, rw, len(ov)))
	}
	left = padLines(left, listWidth, bh)
	var rows []string
	for i := 0; i < bh; i++ {
		rows = append(rows, left[i]+"│"+rightLines[i])
	}
	return rows
}

func (m *tuiModel) walletBody() []string {
	net := "testnet"
	if m.sess.wallet != nil {
		net = m.sess.wallet.net
	}
	l := []string{
		hdr.Render("TON wallet") + dim.Render("  (your identity key is the wallet key)"),
		"",
		"Network:  " + net + dim.Render("   (-net testnet|mainnet at start)"),
		"Address:  " + m.addr,
		"Balance:  " + m.bal,
		"Active:   " + m.active,
		"",
		"[r] Refresh   [a] Activate (via the first bouncer)   [s] Send",
	}
	if m.form {
		l = append(l, "", "Send TON", m.amt.View(), m.to.View())
	}
	return l
}

// ---- entry point ----

// runTUI takes over the terminal. Everything handlers print (stdout, log) goes into the status line instead.
func runTUI(c *ClientRelay, w *walletCtl) {
	realOut := os.Stdout
	r, wr, err := os.Pipe()
	if err != nil {
		log.Fatal(err)
	}
	os.Stdout = wr
	log.SetOutput(wr)
	m := newTUIModel(&session{c: c, wallet: w}, nil)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithOutput(realOut))
	m.send = p.Send
	c.onIncoming = func(from, text string) { p.Send(incomingMsg{from, text}) }
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			if t := strings.TrimSpace(sc.Text()); t != "" {
				p.Send(logMsg(t))
			}
		}
	}()
	_, err = p.Run()
	c.onIncoming = nil
	os.Stdout = realOut
	log.SetOutput(os.Stderr)
	wr.Close()
	if err != nil {
		fmt.Println(tag("warn"), err)
	}
}
