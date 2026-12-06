package main

// The old TUI's Wallet window and "/" command palette (same cards, colours and key hints as the Profile window).
// The wallet is the identity key's TON wallet (wallet.go); every money move needs an explicit `y` in a confirm step.
// Network calls run as tea.Cmds, so the screen never waits for a liteserver.

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"io"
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
	bal, active string // the selected wallet's balance and status (active|uninit|frozen|nonexist)
	rows        []verRow
	loading     bool
}

type walletInfoMsg struct {
	bal, active string
	rows        []verRow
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
	a.Placeholder = tr("amount in TON, e.g. 0.1")
	a.Prompt = ""
	a.CharLimit = 24
	t := textinput.New()
	t.Placeholder = tr("recipient: public key (64 hex) or TON address")
	t.Prompt = ""
	t.CharLimit = 80
	return walletWin{amt: a, to: t, bal: "…", active: "…"}
}

// openWallet shows the window and starts a balance refresh.
func (m *tuiModel) openWallet() tea.Cmd {
	m.tab, m.ov = tabWallet, ovNone
	if m.wallet == nil {
		return nil
	}
	m.wal.state, m.wal.do, m.wal.msg, m.wal.msgErr = wsMain, nil, "", false
	return m.refreshWallet()
}

func (m *tuiModel) refreshWallet() tea.Cmd {
	m.wal.loading = true
	w := m.wallet
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rows, err := w.overview(ctx)
		if err != nil {
			return walletInfoMsg{err: err}
		}
		r, err := selectedRow(rows)
		return walletInfoMsg{r.Info.Balance.String(), r.Info.Status, rows, err}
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

// theirAddr is the wallet address of the open chat's person (their key is their wallet key); "" in Saved Messages.
func (m tuiModel) theirAddr() string {
	if m.wallet == nil || m.current() == m.me {
		return ""
	}
	raw, err := hex.DecodeString(m.current())
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return ""
	}
	a, err := walletAddress(ed25519.PublicKey(raw), m.wallet.net)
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
	if isPeerKey(peer) { // only a hex key is case-free; a friendly address is base64 and keeps its case
		peer = strings.ToLower(peer)
	}
	to, err := m.wallet.sendTarget(peer)
	if err != nil {
		m.walletErr(err)
		return
	}
	w := m.wallet
	m.wal.state, m.wal.msg, m.wal.msgErr = wsConfirm, "", false
	m.wal.prompt = fmt.Sprintf("Send %s TON to %s (%s)?", amt.String(), to, w.net)
	if isPeerKey(peer) { // a person: name the wallet the key gives
		m.wal.prompt = fmt.Sprintf("Send %s TON to %s · V3R2 · %s (%s)?", amt.String(), m.name(peer), to, w.net)
	}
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
	if m.wallet == nil { // only the way out
		if k.String() == "esc" || k.String() == "q" {
			m.tab = tabChats
		}
		return m, nil
	}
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
			m.askSend(strings.TrimSpace(w.to.Value()), amt)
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
		m.tab = tabChats
	case "c":
		if err := m.copy(m.walletAddr()); err != nil {
			m.flash = tr("copy failed; select the address with the mouse")
		} else {
			m.flash = tr("Wallet address is copied")
		}
	case "t":
		if a := m.theirAddr(); a != "" {
			if err := m.copy(a); err != nil {
				m.flash = tr("copy failed; select the address with the mouse")
			} else {
				m.flash = tr("Their wallet address is copied")
			}
		}
	case "r":
		return m, m.refreshWallet()
	case "v", "down", "up": // V3R2 -> V4R2 -> V5R1 (up goes back)
		step := 1
		if k.String() == "up" {
			step = len(walletVersions) - 1
		}
		next := walletVersions[0]
		for i, v := range walletVersions {
			if v == m.wallet.ver {
				next = walletVersions[(i+step)%len(walletVersions)]
			}
		}
		if err := m.wallet.setVersion(next); err != nil {
			m.walletErr(err)
			return m, nil
		}
		w.bal, w.active, w.msg, w.msgErr = "…", "…", "", false
		return m, m.refreshWallet()
	case "a":
		m.askActivate()
	case "s", "enter":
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

func (m tuiModel) walletView(tw, th int) string {
	if m.wallet == nil {
		return centerTab(tw, th, "💎", "", tr("The wallet is not available in this session."), "", dim.Render(tr("Esc back to Chats")))
	}
	w := m.wal
	bal := w.bal
	if bal == "…" || bal == "" {
		bal = "…"
	}
	var status string
	i := acctInfo{Status: w.active}
	if n, err := tlb.FromTON(bal); err == nil {
		i.Balance = n
	}
	switch w.active {
	case "active":
		status = green.Render(statusLine(i))
	case "uninit", "nonexist", "frozen":
		status = warn.Render(statusLine(i))
	default:
		status = dim.Render("…")
	}
	if w.loading {
		status += dim.Render(tr("  refreshing…"))
	}
	var lines []string
	if w.state == wsMain {
		lines = append(lines, bigBalance(bal, tw-6, th-2)...)
	} else {
		lines = append(lines, bold.Render("💎 "+bal+" TON"))
	}
	lines = append(lines, status, "")
	addr := m.walletAddr()
	info := []string{dim.Render(tr("Network        ")) + m.wallet.net + " · " + strings.ToUpper(m.wallet.ver)}
	if len(w.rows) == 0 { // before the first read: the address alone
		info = append(info, dim.Render(tr("Address        "))+bold.Render(middle(addr, 8, 6)))
	}
	for _, r := range w.rows {
		mark, st := "  ", dim.Render(r.Info.Status)
		if r.Selected {
			mark = green.Render("▸ ")
		}
		if r.Err != nil {
			st = red.Render(tr("error"))
		}
		info = append(info, mark+dim.Render(fmt.Sprintf("%-5s", strings.ToUpper(r.Ver)))+bold.Render(middle(r.Addr, 8, 6))+" "+st+" "+r.Info.Balance.String())
	}
	actions := "↑↓ version · Enter send · a activate · r refresh · c copy · Esc"
	if t := m.theirAddr(); t != "" {
		info = append(info, dim.Render(fmt.Sprintf("%-15s", "Their wallet"))+bold.Render(middle(t, 8, 6)))
		actions = "↑↓ ver · Enter send · a activate · t theirs · r refresh · c copy"
	}
	lines = append(lines, block(info...))
	field := func(i int, label string, in textinput.Model) string {
		in.Width = 50
		c := lipgloss.Color("240")
		if w.field == i {
			c = accent
		}
		return label + "\n" + lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c).Width(52).Render(in.View())
	}
	lines = append(lines, "")
	switch w.state {
	case wsForm:
		lines = append(lines, field(0, "Amount (TON)", w.amt), field(1, "To (public key; default: the open chat)", w.to))
		actions = "Enter next / review · Tab switch field · Esc back"
	case wsConfirm:
		lines = append(lines, bold.Render(w.prompt), "", warn.Render(tr("Press y to confirm. Any other key cancels.")))
		actions = "y confirm · any other key cancels"
	default:
		if th < 20 { // small screen: the key hints matter more
			break
		}
		lines = append(lines, dim.Render(tr("Activate sends a small amount to the first bouncer (it is returned).")))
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
	return centerTab(tw, th, append(lines, "", dim.Render(actions))...)
}

// ---- "/" command palette ----

// tuiCmds are the in-chat commands, exactly these (Saved Messages: only /wallet). The chat supplies the key.
func (m tuiModel) tuiCmds() []cmdSpec {
	if isAIPeer(m.current()) { // AI Chat: local only, no wallet, P2P or contact
		return []cmdSpec{{Name: "/knowledge", Usage: "/knowledge", Help: "guides on/off and your own knowledge items the model may use"},
			{Name: "/model", Usage: "/model", Help: "choose the model (and download it from Hugging Face)"},
			{Name: "/voice", Usage: "/voice", Help: "talk to the model: Whisper listens, macOS speaks (on this Mac)"},
			{Name: "/settings", Usage: "/settings", Help: "open Settings: language (English / Русский)"}}
	}
	cs := []cmdSpec{{Name: "/wallet", Usage: "/wallet", Help: "open the Wallet window (Ctrl+W); /wallet send <amount> pays this chat's person"},
		{Name: "/password", Usage: "/password", Help: "change the password of the encrypted key and chats"},
		{Name: "/nearby", Usage: "/nearby", Help: "Viper people in Bluetooth range: connect or disconnect"},
		{Name: "/settings", Usage: "/settings", Help: "open Settings: language (English / Русский)"}}
	cs = append(cs,
		cmdSpec{Name: "/voice", Usage: "/voice", Help: "record a voice message from the microphone: Enter sends, Esc cancels"},
		cmdSpec{Name: "/play", Usage: "/play", Help: "play the selected (or newest) voice message, circle or video; Enter on it does the same"},
		cmdSpec{Name: "/transcribe", Usage: "/transcribe", Help: "voice message or video to text (Whisper, on this Mac)"},
		cmdSpec{Name: "/analyze", Usage: "/analyze", Help: "transcript + a short analysis by the AI Chat model (opens in AI Chat)"})
	if m.current() != m.me {
		cs = append(cs,
			cmdSpec{Name: "/p2p", Usage: "/p2p", Help: "toggle the direct P2P link with this person (green bubbles while it is up)"},
			cmdSpec{Name: "/contact", Usage: "/contact [name]", Help: "toggle this person as a contact (removing asks y; messages stay)"})
	}
	return cs
}

// palette: the in-chat commands matching what is typed after a leading "/" (empty once a space is typed).
func (m tuiModel) palette() []cmdSpec {
	v := m.input.Value()
	if m.focus != focusInput || m.ov != ovNone || !strings.HasPrefix(v, "/") || strings.Contains(v, " ") {
		return nil
	}
	var out []cmdSpec
	for _, c := range m.tuiCmds() {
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
		l := lipgloss.NewStyle().Foreground(accent).Render(c.Usage) + dim.Render("  "+tr(c.Help))
		l = ansi.Truncate(l, w-2, "…")
		if i == m.palSel {
			l = lipgloss.NewStyle().Background(lipgloss.Color("23")).Width(w - 2).Render(ansi.Strip(l))
		}
		ls = append(ls, l)
	}
	ls = append(ls, dim.Render(tr("Tab/Enter complete · ↑↓ choose")))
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

// command runs one "/…" line typed in the open chat. It never becomes a chat message, and the key always
// comes from the chat: a key typed after the command is ignored.
func (m tuiModel) command(line string) (tea.Model, tea.Cmd) {
	name, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)
	known := false
	for _, c := range m.tuiCmds() {
		known = known || c.Name == name
	}
	if !known {
		m.flash = tr("unknown command ") + name + tr(" (type / to list them)")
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
			if args.to != "" { // an explicit key or address wins over the open chat
				peer = args.to
			}
			if peer == m.me {
				m.walletErr(fmt.Errorf("open a chat with a person first, or: /wallet send %s to <public_key | address>", args.amount.String()))
			} else if m.wallet != nil {
				m.askSend(peer, args.amount)
			}
		case "activate":
			if m.wallet != nil {
				m.askActivate()
			}
		}
		return m, cmd
	case "/settings":
		return m, m.gotoTab(tabSettings)
	case "/voice":
		return m.startRecording()
	case "/play", "/transcribe", "/analyze":
		return m.mediaCommand(name)
	case "/nearby":
		return m.openNearby()
	case "/password":
		if vlt == nil {
			m.flash = tr("no encrypted identity in -temp mode")
			return m, nil
		}
		return m, tea.Exec(&passwordExec{}, func(err error) tea.Msg { return passwordDoneMsg{err} })
	case "/p2p":
		if rest != "" {
			m.flash = tr("/p2p takes no key: it uses this chat's person")
			return m, nil
		}
		if m.p2p == nil || m.p2pConnect == nil {
			m.flash = tr("not connected to the relay yet")
			return m, nil
		}
		if m.p2p.status(peer) != "" {
			m.p2p.forget(peer)
			m.flash = tr("P2P off for ") + m.name(peer)
			return m, nil
		}
		connect := m.p2pConnect
		m.flash = tr("P2P: asking for a link to ") + m.name(peer) + "…"
		return m, func() tea.Msg { a, err := connect(peer); return p2pDone{peer, a, err} }
	case "/contact":
		if m.st.isContact(peer) {
			m.rmPeer = peer
			return m, nil
		}
		if rest == "" {
			m.openNaming()
			return m, nil
		}
		if _, isKey := normP2PKey(rest); isKey {
			m.flash = tr("/contact takes a name, not a key: it uses this chat's person")
			return m, nil
		}
		m.st.addContact(peer, rest)
		m.save()
		m.flash = rest + " added to contacts"
		return m, m.subscribe()
	}
	return m, nil
}

// passwordExec hands the terminal to the password prompts (tea.Exec pauses the UI), then gives it back.
type passwordExec struct {
	out io.Writer
	err error
}

type passwordDoneMsg struct{ err error }

func (p *passwordExec) SetStdin(io.Reader)    {}
func (p *passwordExec) SetStderr(io.Writer)   {}
func (p *passwordExec) SetStdout(w io.Writer) { p.out = w }
func (p *passwordExec) Run() error {
	err := askChangePassword(termAsker(p.out))
	if err == nil {
		fmt.Fprintln(p.out, tag("ok")+" password changed; key and chats re-encrypted. Back to chats...")
	} else {
		fmt.Fprintln(p.out, tag("warn")+" "+err.Error())
	}
	return err
}
