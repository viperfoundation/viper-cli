package main

// Full-screen terminal UI (the default for a person at a terminal), modelled on the Viper app: chat list on the left
// with Saved Messages pinned on top, the open chat on the right with bubbles (mine right, theirs left; green border = P2P),
// delivery marks, an input bar, and overlays for a new chat, my profile and help. -plain / -bot / pipes keep the
// line interface (main.go). Chats live in viper_chats.json (store.go), because the relay forgets delivered messages.

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// useTUI: the full-screen UI only for a person at a terminal; -plain, -bot and pipes get the line interface.
func useTUI(plain, bot, stdinTTY, stdoutTTY bool) bool {
	return !plain && !bot && stdinTTY && stdoutTTY
}

type focusArea int

const (
	focusList focusArea = iota
	focusInput
)

type overlayKind int

const (
	ovNone overlayKind = iota
	ovNewChat
	ovHelp
	ovReact  // reactions picker (tui_react.go)
	ovModels // AI Chat model picker (tui_ai_picker.go)
	ovNearby // Bluetooth people in range (tui_nearby.go)
	ovKnow   // AI Chat Knowledge screen (tui_knowledge.go)
)

// Messages into the model.
// pinMsg: a peer was pinned as v3-capable (vcap.go).
type pinMsg struct {
	peer      string
	announced bool // else a v3 pin
}

type incomingMsg struct {
	from, text string
	id         string // the relay message id hex; "" when the wire gave none
	at         time.Time
}
type sentMsg struct {
	id  string
	err error
}
type retryMsg struct{ id string }
type relayMsg struct {
	status string                            // "online", "connecting", or an error text
	send   func(peer, text, id string) error // id: the stored message id (sendChat)
	ping   func() error
	watch  func(peers []string) (map[string]presenceStatus, error) // presence.subscribe (main.go Presence)
	lookup func(ref string) (string, error)                        // @name → key (username.go)
	check  func(storeID string) (bool, error)                      // delivery_check of a stored message (checkDelivered)
}
type lookupMsg struct {
	ref, key string
	err      error
}
type presenceMsg struct {
	key    string
	online bool
}
type presenceSnapshot struct {
	st  map[string]presenceStatus
	err error
}
type pingTick struct{}

var pingEvery = 5 * time.Second // tests shorten it

// Delivery polling, as the app (deliverywatch.go): first check 2 s after the accept, doubling to 60 s; after 90 s
// without a yes it parks until the next reconnect. The payload is never resent by polling.
var (
	deliveryFirst    = 2 * time.Second
	deliveryMax      = 60 * time.Second
	deliveryLifetime = 90 * time.Second
)

type pollState struct {
	n     int           // checks so far
	spent time.Duration // waited so far
}
type pollMsg struct{ id string }
type deliveredMsg struct {
	id  string
	ok  bool
	err error
}

type tuiModel struct {
	st              *chatStore
	me, relayKey    string
	relay           string
	w, h            int
	sel, aiSel      int // selected row of the Chats list and of the AI Chat list
	scroll          int
	focus           focusArea
	ov              overlayKind
	input           textinput.Model
	newKey, newName textinput.Model
	newField        int
	newErr, flash   string
	newPending      bool   // a @name lookup is on the wire
	newFound        string // key the relay gave for newFoundFor
	newFoundFor     string
	lookup          func(ref string) (string, error)
	online          map[string]bool
	check           func(storeID string) (bool, error)
	polls           map[string]pollState // delivery_check polling per sent message (see deliveredMsg)
	inflight        map[string]bool      // message ids on the wire now
	tries           map[string]int       // transport failures per message id (backoff)
	send            func(peer, text, id string) error
	ping            func() error
	watch           func(peers []string) (map[string]presenceStatus, error)
	copy            func(string) error
	now             func() time.Time
	seq             int
	wallet          *walletCtl               // nil = no wallet window
	run             func(line string) string // runs a registry command, returns its output (blocks: call in a Cmd)
	wal             walletWin
	mkt             marketWin // the Market tab (tui_market.go)
	bot             botWin    // the Bot tab (tui_bot.go)
	palSel          int
	p2p             *p2pState                                    // nil = no client
	p2pConnect      func(peer string) (*P2PConnectAnswer, error) // blocks: call in a Cmd
	delAI, renAI    string                                       // AI Chat: a conversation waiting for the y of a delete, or being renamed (tui_ai.go)
	rmPeer          string                                       // /contact asked to remove this contact; waits for y
	ai              aiChat                                       // AI Chat: the local model (tui_ai.go)
	msel            msgSel                                       // message selection, its menu, reply and edit (tui_select.go)
	react           func(peer, id, emoji string) error           // sends a reaction (main.go SendReaction, in a Cmd)
	rx              reactPicker                                  // the reactions picker (tui_react.go)
	am              *aiModels                                    // AI Chat model catalogue and downloads (tui_ai_models.go)
	mp              modelPicker                                  // the model picker (tui_ai_picker.go)
	kn              knowScreen                                   // the Knowledge screen (tui_knowledge.go)
	ble             nearbySource                                 // nil = Bluetooth off (tui_nearby.go)
	nsel            string                                       // key selected in the Nearby overlay
	hits            *hitMap                                      // what the last View drew that can be clicked (tui_mouse.go)
	mediaPut        mediaPutFn                                   // uploads a file for a peer (tui_media.go)
	rec             *recState                                    // a voice message being recorded (tui_media.go)
	mediaGet        mediaGetFn                                   // downloads a RELAY_FILE transfer (tui_media.go)
	voice           *voiceState                                  // AI Chat voice mode, nil when off (tui_voice.go)
	aiRead          *aiRead                                      // a read_chat request waiting for y or n (tui_readchat.go)
	aiDraft         *aiDraft                                     // a message the model proposed, waiting for Enter (tui_ai_tools.go)
	tab             tabID                                        // Contacts, Chats or AI Chat (tui_tabs.go); Wallet and Profile follow m.ov
	csel            int                                          // selected row of the Contacts tab
	username        string                                       // my @username on the relay ("" = none)
	myName          func() (string, error)                       // reads it (username.go MyUsername)
	setName         func(name string) error                      // sets it (username.go SetUsername); blocks: call in a Cmd
	nameIn          textinput.Model                              // the Profile's username field
	nameEdit        bool
	namePending     bool
	nameErr         string
}

// p2pDone is the result of a /p2p connect run in the background.
type p2pDone struct {
	peer string
	ans  *P2PConnectAnswer
	err  error
}

func newTUI(st *chatStore, me, relayKey string) tuiModel {
	in := textinput.New()
	in.Placeholder = tr("Message")
	in.Prompt = ""
	in.CharLimit = 4000
	k := textinput.New()
	k.Placeholder = tr("public key or @username")
	k.Prompt = ""
	k.CharLimit = 64
	n := textinput.New()
	n.Placeholder = "optional, stays on this computer"
	n.Prompt = ""
	n.CharLimit = 64
	nm := textinput.New()
	nm.Placeholder = "4-32 letters, digits, _ . -; empty removes"
	nm.Prompt = "@"
	nm.CharLimit = 32
	return tuiModel{hits: &hitMap{}, tab: tabChats, nameIn: nm, st: st, me: me, relayKey: relayKey, relay: "connecting", w: 100, h: 30, input: in, newKey: k,
		newName: n, online: map[string]bool{}, polls: map[string]pollState{}, inflight: map[string]bool{}, tries: map[string]int{}, copy: clipboard.WriteAll, now: time.Now, wal: newWalletWin(), am: newAIModels()}
}

func (m tuiModel) Init() tea.Cmd { return nil }

// rows: Saved Messages first (like the app), then chats by their last message, newest first.
func (m tuiModel) rows() []string {
	if m.tab == tabAI {
		return m.aiRows() // tui_ai.go: the conversations
	}
	return m.chatRows()
}

func (m tuiModel) chatRows() []string {
	last := map[string]int64{}
	for _, msg := range m.st.Messages {
		last[msg.Peer] = msg.At
	}
	var keys []string
	seen := map[string]bool{m.me: true, aiPeer: true}
	for _, c := range m.st.Contacts {
		if !seen[c.Key] {
			seen[c.Key] = true
			keys = append(keys, c.Key)
		}
	}
	for _, msg := range m.st.Messages { // a chat with messages stays listed even when it is not a contact
		if !seen[msg.Peer] && !isAIPeer(msg.Peer) {
			seen[msg.Peer] = true
			keys = append(keys, msg.Peer)
		}
	}
	sort.SliceStable(keys, func(i, j int) bool { return last[keys[i]] > last[keys[j]] })
	return append([]string{m.me}, keys...)
}

func (m tuiModel) current() string {
	r := m.rows()
	if len(r) == 0 {
		return ""
	}
	return r[min(*m.sp(), len(r)-1)]
}

// sp: the selected row of the open list (Chats and AI Chat each keep their own).
func (m *tuiModel) sp() *int {
	if m.tab == tabAI {
		return &m.aiSel
	}
	return &m.sel
}

// chatCur: the open chat of the Chats list, whatever tab is showing.
func (m tuiModel) chatCur() string {
	r := m.chatRows()
	return r[min(m.sel, len(r)-1)]
}

func shortKey(k string) string {
	if len(k) <= 12 {
		return k
	}
	return k[:6] + "…" + k[len(k)-4:]
}

func (m tuiModel) name(key string) string {
	if key == m.me {
		return tr("Saved Messages")
	}
	if isAIPeer(key) {
		return m.aiTitle(key)
	}
	if c := m.st.contact(key); c != nil && c.Name != "" {
		return c.Name
	}
	return shortKey(key)
}

func (m *tuiModel) selectRow(i int) {
	n := len(m.rows())
	*m.sp() = max(0, min(i, n-1))
	m.scroll = 0
	if m.st.Unread[m.current()] > 0 {
		delete(m.st.Unread, m.current())
		m.save()
	}
}

func (m *tuiModel) save() {
	if err := m.st.save(); err != nil {
		m.flash = "could not save chats: " + err.Error()
	}
}

func (m *tuiModel) focusTo(f focusArea) {
	m.focus = f
	if f == focusInput {
		m.input.Focus()
	} else {
		m.input.Blur()
	}
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if nm, cmd, ok := m.modelMsg(msg); ok { // model downloads (tui_ai_picker.go)
		return nm, cmd
	}
	if nm, cmd, ok := m.voiceMsg(msg); ok { // voice mode (tui_voice.go); it also takes aiReplyMsg
		return nm, cmd
	}
	if nm, ok := m.nameMsgs(msg); ok { // username answers (tui_tabs.go)
		return nm, nil
	}
	if nm, cmd, ok := m.mediaMsgs(msg); ok { // voice messages and files (tui_media.go)
		return nm, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case passwordDoneMsg:
		if msg.err != nil {
			m.flash = "password not changed: " + msg.err.Error()
		} else {
			m.flash = "password changed"
		}
		return m, nil
	case relayMsg:
		was := m.relay
		m.relay = msg.status
		if msg.send != nil {
			m.send, m.ping, m.watch, m.lookup, m.check = msg.send, msg.ping, msg.watch, msg.lookup, msg.check
			tick := tea.Tick(pingEvery, func(time.Time) tea.Msg { return pingTick{} })
			if msg.status == "online" && was != "online" { // (re)connected: the relay forgot the watch list; queued sends go now
				cmds := []tea.Cmd{tick, m.subscribe()}
				for _, s := range m.st.Messages {
					if s.Media != nil && !s.Mine && s.Media.File == "" && !s.Media.Gone { // a file that did not land yet
						cmds = append(cmds, m.fetchCmd(s.ID))
					}
					if s.Mine && s.State == statePending {
						cmds = append(cmds, m.resend(s.ID))
					}
					if s.Mine && s.State == stateSent { // the relay may have a stored message for us to confirm now
						delete(m.polls, s.ID)
						cmds = append(cmds, m.poll(s.ID))
					}
				}
				return m, tea.Batch(cmds...)
			}
			return m, tick
		}
		return m, nil
	case presenceSnapshot:
		if msg.err == nil {
			for k := range m.online {
				m.online[k] = false
			}
			for k, p := range msg.st {
				m.online[k] = p.online
			}
		}
		return m, nil
	case nearbyTick: // redraws the list while the overlay is open
		if m.ov == ovNearby {
			return m, nearbyTickCmd()
		}
		return m, nil
	case pingTick:
		ping := m.ping
		return m, func() tea.Msg {
			if err := ping(); err != nil {
				return relayMsg{status: "reconnecting", send: m.send, ping: ping, watch: m.watch, lookup: m.lookup}
			}
			return relayMsg{status: "online", send: m.send, ping: ping, watch: m.watch, lookup: m.lookup}
		}
	case presenceMsg:
		m.online[msg.key] = msg.online
		return m, nil
	case lookupMsg:
		m.newPending = false
		if strings.TrimSpace(m.newKey.Value()) != msg.ref {
			return m, nil // typed on since: the answer is stale
		}
		if msg.err == nil {
			msg.err = validPeerKey(msg.key)
		}
		if msg.err != nil {
			m.newErr, m.newFound, m.newFoundFor = msg.err.Error(), "", ""
			return m, nil
		}
		m.newFound, m.newFoundFor = msg.key, msg.ref
		return m, nil
	case pinMsg: // vcap.go: keep the pin in the encrypted store
		set := &m.st.V3Peers
		if msg.announced {
			set = &m.st.Announced
		}
		if *set == nil {
			*set = map[string]bool{}
		}
		(*set)[msg.peer] = true
		m.save()
		return m, nil
	case incomingMsg:
		added := m.receive(msg)
		var cmds []tea.Cmd
		if n := len(m.st.Messages); n > 0 && !m.st.Messages[n-1].Mine && m.st.Messages[n-1].Peer == msg.from { // a media offer just stored
			cmds = append(cmds, m.fetchCmd(m.st.Messages[n-1].ID))
		}
		if added {
			cmds = append(cmds, m.subscribe())
		}
		return m, tea.Batch(cmds...)
	case sentMsg:
		delete(m.inflight, msg.id)
		if errors.Is(msg.err, errTransient) { // the connection, not the message: stays pending, retried with backoff
			n := m.tries[msg.id]
			m.tries[msg.id] = n + 1
			return m, tea.Tick(retryDelay(n), func(time.Time) tea.Msg { return retryMsg{id: msg.id} })
		}
		delete(m.tries, msg.id)
		state := stateSent
		direct := m.p2p != nil && m.p2p.isDirect(msg.id)
		if direct { // the peer answered Success on the link: that answer is the delivery ack, nothing to poll
			state = stateDelivered
		}
		if msg.err != nil {
			state = stateFailed
			m.flash = tr("not sent: ") + msg.err.Error()
		}
		m.st.setBLE(msg.id, bleCarried(msg.id)) // ble_client.go
		m.st.setState(msg.id, state)
		m.st.setP2P(msg.id, direct) // green was a guess while the link was up; a relay fallback turns it grey
		m.save()
		if state == stateSent {
			return m, pollAfter(msg.id, deliveryFirst)
		}
		return m, nil
	case mktLoadedMsg, mktStepMsg, mktDoneMsg, mktTickMsg:
		return m, m.marketMsg(msg)
	case botLoadedMsg, botDoneMsg, botSpinMsg:
		return m, m.botMsg(msg)
	case walletInfoMsg:
		m.wal.loading = false
		if msg.err != nil {
			m.wal.bal, m.wal.active = "…", "…"
			m.wal.msg, m.wal.msgErr = "balance unavailable: "+msg.err.Error(), true
		} else {
			m.wal.bal, m.wal.active, m.wal.rows = msg.bal, msg.active, msg.rows
		}
		return m, nil
	case walletTxMsg:
		if msg.err != nil {
			m.wal.msg, m.wal.msgErr = "send failed: "+msg.err.Error(), true
			return m, nil
		}
		m.wal.msg, m.wal.msgErr = fmt.Sprintf("%s. tx hash: %x", msg.what, msg.hash), false
		return m, m.refreshWallet()
	case p2pDone:
		switch {
		case msg.err != nil:
			m.flash = "P2P not started: " + msg.err.Error()
		case !msg.ans.Success:
			m.p2p.forget(msg.peer)
			m.flash = "P2P refused by " + m.name(msg.peer) + ": " + msg.ans.Message
		default:
			m.flash = "P2P on for " + m.name(msg.peer) + " (signalling only, no direct link yet)"
		}
		return m, nil
	case cmdDone:
		out := strings.TrimSpace(ansi.Strip(msg.out))
		if out == "" {
			out = msg.line + ": done"
		}
		m.flash = strings.ReplaceAll(out, "\n", " · ")
		return m, nil
	case retryMsg:
		return m, m.resend(msg.id)
	case pollMsg:
		return m, m.poll(msg.id)
	case deliveredMsg:
		if msg.err == nil && msg.ok {
			for i := range m.st.Messages {
				if m.st.Messages[i].ID == msg.id && m.st.Messages[i].State == stateSent {
					m.st.setState(msg.id, stateDelivered)
					m.save()
				}
			}
			delete(m.polls, msg.id)
			return m, nil
		}
		// not yet, or the check failed (transient): poll again with the backoff, until the lifetime is used up
		st := m.polls[msg.id]
		if st.spent >= deliveryLifetime {
			return m, nil
		}
		d := deliveryDelay(st.n)
		st.n, st.spent = st.n+1, st.spent+d
		m.polls[msg.id] = st
		return m, pollAfter(msg.id, d)
	case aiReplyMsg:
		return m.aiReply(msg)
	case reactionMsg, reactDone:
		return m.reactMsg(msg) // tui_react.go
	case tea.MouseMsg:
		return m.mouse(msg)
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

// poll asks the relay (delivery_check) whether the sent message id has reached the recipient; nil if not sent.
func (m tuiModel) poll(id string) tea.Cmd {
	check := m.check
	if check == nil {
		return nil
	}
	for _, s := range m.st.Messages {
		if s.ID == id && s.Mine && s.State == stateSent {
			return func() tea.Msg {
				ok, err := check(id)
				return deliveredMsg{id: id, ok: ok, err: err}
			}
		}
	}
	return nil
}

func pollAfter(id string, d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return pollMsg{id: id} })
}

// deliveryDelay: the n-th wait between checks: deliveryFirst doubling up to deliveryMax.
func deliveryDelay(n int) time.Duration {
	d := deliveryFirst
	for i := 0; i < n && d < deliveryMax; i++ {
		d *= 2
	}
	return min(d, deliveryMax)
}

// resend sends the pending message id once more (queued before connect, or after a transport error); nil if it cannot go now.
func (m tuiModel) resend(id string) tea.Cmd {
	for _, s := range m.st.Messages {
		if s.ID == id && s.Mine && s.State == statePending && m.send != nil && !m.inflight[id] {
			if s.Media != nil && s.Media.Offer == "" { // my voice message: the file goes up first, then its offer
				msg := s
				return m.uploadCmd(msg)
			}
			m.inflight[id] = true
			send, peer, text := m.send, s.Peer, s.Text
			if s.Media != nil {
				text = s.Media.Offer // what the peer receives is the offer, never the chat line
			}
			return func() tea.Msg { return sentMsg{id: id, err: send(peer, text, id)} }
		}
	}
	return nil
}

// retryDelay: 200 ms doubling to 3 s, plus up to a quarter of jitter, so queued sends do not come back in lockstep.
func retryDelay(n int) time.Duration {
	d := min(200*time.Millisecond<<min(n, 4), 3*time.Second)
	return d + time.Duration(rand.Int63n(int64(d)/4+1))
}

// subscribe asks the relay for the presence of every contact (one list: a subscribe replaces the previous one).
func (m tuiModel) subscribe() tea.Cmd {
	var keys []string
	for _, c := range m.st.Contacts {
		if c.Key != m.me {
			keys = append(keys, c.Key)
		}
	}
	watch := m.watch
	if watch == nil || len(keys) == 0 {
		return nil
	}
	return func() tea.Msg {
		st, err := watch(keys)
		return presenceSnapshot{st: st, err: err}
	}
}

// receive stores an incoming message and reports whether it opened a new chat.
func (m *tuiModel) receive(in incomingMsg) bool {
	if controlPrefix(in.text) != "" { // app control, not a chat line
		if in.from != m.me && controlPrefix(in.text) == readUpTo {
			m.markRead(in.from, in.text)
		}
		return false
	}
	if in.id != "" { // a duplicate of a message already shown (same peer, same wire id) is dropped
		for _, s := range m.st.Messages {
			if !s.Mine && s.Peer == in.from && s.ID == in.id {
				return false
			}
		}
	}
	var ref *mediaRef
	if o, ok := parseRelayOffer(strings.TrimSpace(in.text)); ok { // a voice message, circle or file (relayfile.go)
		for _, s := range m.st.Messages {
			if s.Media != nil && s.Media.ID == o.ID && s.Peer == in.from {
				return false // the same offer again
			}
		}
		ref = refFromOffer(o)
		in.text = ref.line()
	}
	cur := m.chatCur()
	added := m.st.addIncoming(in.from)
	m.seq++
	id := in.id // the wire id, so reactions can name it; in-<ns>-<seq> only when the wire gave none
	if id == "" {
		id = fmt.Sprintf("in-%d-%d", in.at.UnixNano(), m.seq)
	}
	m.st.Messages = append(m.st.Messages, storedMsg{ID: id, Peer: in.from, Text: in.text, At: in.at.Unix(), P2P: m.p2p != nil && m.p2p.isDirect(id), BLE: bleCarried(id), Media: ref})
	if in.from != cur || m.ov != ovNone || m.tab == tabAI {
		m.st.Unread[in.from]++
	}
	m.sel = indexOf(m.chatRows(), cur)
	m.save()
	return added
}

// markRead: the peer's READ_UP_TO:<ms> marks my sent messages in that chat, sent at or before ms, as read.
func (m *tuiModel) markRead(peer, text string) {
	ms, err := strconv.ParseInt(strings.TrimPrefix(text, readUpTo), 10, 64)
	if err != nil {
		return
	}
	changed := false
	for i := range m.st.Messages {
		if msg := &m.st.Messages[i]; msg.Peer == peer && msg.Mine && (msg.State == stateSent || msg.State == stateDelivered) && msg.At*1000 <= ms {
			msg.State, changed = stateRead, true
		}
	}
	if changed {
		m.save()
	}
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return 0
}

// openNaming opens New Chat; in someone's chat the key is filled in and the cursor is on the name, so a stranger
// who wrote first can be saved as a contact without copying a key the chat shows only shortened.
func (m *tuiModel) openNaming() {
	m.ov, m.newField, m.newErr = ovNewChat, 0, ""
	m.newKey.SetValue("")
	m.newName.SetValue("")
	m.newPending, m.newFound, m.newFoundFor = false, "", ""
	m.newKey.Focus()
	m.newName.Blur()
	if cur := m.current(); cur != m.me {
		m.newKey.SetValue(cur)
		if c := m.st.contact(cur); c != nil {
			m.newName.SetValue(c.Name)
		}
		m.switchNewField(1)
	}
}

func (m tuiModel) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.flash = ""
	if m.rec != nil { // recording takes every key (tui_media.go)
		return m.recKey(k)
	}
	if k.String() == "esc" && player.stop() {
		m.flash = "stopped"
		return m, nil
	}
	if m.voice != nil { // voice mode takes every key (tui_voice.go)
		return m.voiceKey(k)
	}
	if m.aiRead != nil && m.current() == m.aiRead.conv { // the AI's read_chat request (tui_readchat.go)
		if nm, cmd, ok := m.readKey(k); ok {
			return nm, cmd
		}
	}
	if m.aiDraft != nil && m.current() == m.aiDraft.conv { // the AI's draft message (tui_ai_tools.go)
		if nm, cmd, ok := m.draftKey(k); ok {
			return nm, cmd
		}
	}
	if m.noTyping() && m.delAI == "" { // a confirm (delete, remove, send) still needs a plain Latin y
		k = latinKey(k) // command letters work in the Russian layout too
	}
	if nm, cmd, ok := m.aiKey(k); ok { // AI Chat conversations: n, d, r (tui_ai.go)
		return nm, cmd
	}
	if m.rmPeer != "" && k.String() != "ctrl+c" { // /contact remove: only a plain y confirms
		peer := m.rmPeer
		m.rmPeer = ""
		if k.String() == "y" {
			m.st.removeContact(peer)
			m.save()
			m.sel = indexOf(m.chatRows(), peer) // the chat stays listed if it has messages, else the list shifts
			m.flash = "Removed " + m.name(peer) + " from contacts (chat kept)"
			return m, m.subscribe()
		}
		m.flash = "Contact kept"
		return m, nil
	}
	switch k.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "ctrl+n":
		if m.tab == tabAI {
			m.newAIConv()
			return m, nil
		}
		m.openNaming()
		return m, nil
	case "ctrl+p":
		return m, m.gotoTab(tabProfile)
	case "ctrl+w":
		return m, m.gotoTab(tabWallet)
	case "ctrl+s":
		return m, m.gotoTab(tabSettings)
	case "ctrl+r": // react to the last message from them (tui_react.go)
		return m.reactLast()
	}
	if nm, cmd, ok := m.tabKey(k); ok { // tab switching (tui_tabs.go)
		return nm, cmd
	}
	switch m.ov {
	case ovHelp:
		if k.String() == "esc" || k.String() == "?" || k.String() == "q" {
			m.ov = ovNone
		}
		return m, nil
	case ovNewChat:
		return m.newChatKey(k)
	case ovReact:
		return m.reactKey(k)
	case ovModels:
		return m.modelsKey(k)
	case ovNearby:
		return m.nearbyKey(k)
	case ovKnow:
		return m.knowKey(k)
	}

	switch m.tab {
	case tabContacts:
		return m.contactsKey(k)
	case tabWallet:
		return m.walletKey(k)
	case tabProfile:
		return m.profileKey(k)
	case tabSettings:
		return m.settingsKey(k)
	case tabMarket:
		return m.marketKey(k)
	case tabBot:
		return m.botKey(k)
	}
	if nm, cmd, ok := m.selKey(k); ok { // message selection (tui_select.go)
		return nm, cmd
	}
	if items := m.palette(); len(items) > 0 {
		if nm, ok := m.paletteKey(k, items); ok {
			return nm, nil
		}
	}
	switch k.String() {
	case "up", "down":
		if m.tab == tabChats || m.tab == tabAI { // the other tabs show one thing
			m.selectRow(*m.sp() + map[string]int{"up": -1, "down": 1}[k.String()])
		}
		return m, nil
	case "pgup":
		m.scroll += 5
		return m, nil
	case "pgdown":
		m.scroll = max(0, m.scroll-5)
		return m, nil
	case "tab":
		m.focusTo(1 - m.focus)
		return m, nil
	}
	if k.String() == "left" && m.focus == focusInput && m.input.Position() == 0 { // back to the chats, the same chat
		m.focusTo(focusList)
		return m, nil
	}
	if m.focus == focusList {
		switch k.String() {
		case "enter", "right":
			m.focusTo(focusInput)
			return m, nil
		case "?":
			m.ov = ovHelp
			return m, nil
		}
		if k.Type != tea.KeyRunes && k.Type != tea.KeySpace {
			return m, nil
		}
		m.focusTo(focusInput) // typing in the list starts a message in the open chat
	}
	switch k.String() {
	case "esc":
		m.focusTo(focusList)
		return m, nil
	case "enter":
		return m.sendInput()
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	m.palSel = 0
	return m, cmd
}

func (m tuiModel) sendInput() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		return m, nil
	}
	m.input.SetValue("")
	if m.renAI != "" { // r on a conversation: the input held its new title
		m.st.renameAI(m.renAI, text)
		m.renAI = ""
		m.save()
		m.focusTo(focusList)
		return m, nil
	}
	if isAIPeer(m.current()) { // AI Chat never reaches m.send, the relay or commands
		if text == "/model" {
			return m.openModels()
		}
		if text == "/voice" {
			return m.openVoice()
		}
		if text == "/knowledge" {
			return m.openKnow()
		}
		return m.askAI(text)
	}
	if nm, cmd, ok := m.selSend(text); ok { // reply quote, edit (tui_select.go)
		return nm, cmd
	}
	if strings.HasPrefix(text, "/") {
		return m.command(text)
	}
	peer := m.current()
	m, cmd := m.sendTextTo(peer, text)
	m.scroll = 0
	m.sel = indexOf(m.chatRows(), peer)
	return m, cmd
}

// sendTextTo stores a text to peer as pending and sends it (typed, or an AI draft the user confirmed).
func (m tuiModel) sendTextTo(peer, text string) (tuiModel, tea.Cmd) {
	now := m.now()
	m.seq++
	id := hex.EncodeToString(newChatMessageID(chatTail(m.st.Messages, peer))) // the wire id: sendChat and delivery_check use it
	m.st.Messages = append(m.st.Messages, storedMsg{ID: id, Peer: peer, Mine: true, Text: text, At: now.Unix(), State: statePending,
		P2P: m.p2p != nil && m.p2p.status(peer) == "direct"}) // green at once while a link is up (sentMsg settles it)
	if m.send == nil {
		m.flash = "not connected to the relay yet: the message waits"
	}
	m.save()
	return m, m.resend(id)
}

func (m tuiModel) newChatKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.ov = ovNone
		return m, nil
	case "tab", "shift+tab", "up", "down":
		m.switchNewField(1 - m.newField)
		return m, nil
	case "enter":
		raw := strings.TrimSpace(m.newKey.Value())
		if _, uname, _ := parsePeerRef(raw); uname != "" { // @name: look it up; a second Enter starts the chat
			if m.newPending {
				return m, nil
			}
			if m.newFoundFor != raw {
				return m.lookupNew(raw)
			}
			name := strings.TrimSpace(m.newName.Value())
			if name == "" {
				name = uname
			}
			return m.startNewChat(m.newFound, name)
		}
		if m.newField == 0 {
			m.switchNewField(1)
			return m, nil
		}
		key := strings.ToLower(raw)
		if err := validPeerKey(key); err != nil {
			m.newErr = err.Error()
			m.switchNewField(0)
			return m, nil
		}
		return m.startNewChat(key, strings.TrimSpace(m.newName.Value()))
	}
	var cmd tea.Cmd
	if m.newField == 0 {
		m.newKey, cmd = m.newKey.Update(k)
	} else {
		m.newName, cmd = m.newName.Update(k)
	}
	return m, cmd
}

// startNewChat adds the contact (unless it is me) and opens the chat with key.
func (m tuiModel) startNewChat(key, name string) (tea.Model, tea.Cmd) {
	if key != m.me {
		m.st.addContact(key, name)
		m.save()
	}
	m.ov = ovNone
	m.selectRow(indexOf(m.rows(), key))
	m.focusTo(focusInput)
	return m, m.subscribe()
}

// lookupNew asks the relay for a @name in the background; the answer comes back as lookupMsg.
func (m tuiModel) lookupNew(ref string) (tea.Model, tea.Cmd) {
	m.newErr = ""
	if m.lookup == nil {
		m.newErr = "not connected to the relay yet"
		return m, nil
	}
	m.newPending = true
	lookup := m.lookup
	return m, func() tea.Msg {
		k, err := lookup(ref)
		return lookupMsg{ref: ref, key: k, err: err}
	}
}

func (m *tuiModel) switchNewField(f int) {
	m.newField = f
	if f == 0 {
		m.newKey.Focus()
		m.newName.Blur()
	} else {
		m.newName.Focus()
		m.newKey.Blur()
	}
}

// validPeerKey: 64 hex characters that are a usable Ed25519 point (the same checks sealedMessage makes).
func validPeerKey(key string) error {
	pk, err := hexToPublicKey(key)
	if err != nil || len(pk) != 32 {
		return fmt.Errorf("a public key is 64 hex characters, or a @username")
	}
	if _, err := ed25519PublicKeyToX25519(pk); err != nil {
		return fmt.Errorf("this is not a valid public key")
	}
	return nil
}

// ---- view ----

var (
	accent   = lipgloss.Color("#3ED9A4") // the app's dark-mode mint
	accentBg = lipgloss.Color("#1AAA7E")
	dim      = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	bold     = lipgloss.NewStyle().Bold(true)
	green    = lipgloss.NewStyle().Foreground(lipgloss.Color("#3ED9A4"))
	warn     = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	red      = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	selStyle = lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("255"))
	badge    = lipgloss.NewStyle().Background(accentBg).Foreground(lipgloss.Color("#FFFFFF")).Bold(true).Padding(0, 1)
)

// pane draws content in a w×h rounded box; lines are cut, never wrapped, so the screen keeps its height.
// The chat pane (joined) drops its left border so the two panes share one line.
func pane(w, h int, active, joined bool, content string) string {
	c := lipgloss.Color("240")
	if active {
		c = accent
	}
	iw := w - 2
	if joined {
		iw = w - 1
	}
	ls := strings.Split(content, "\n")
	ls = ls[:min(len(ls), h-2)]
	for i, l := range ls {
		ls[i] = ansi.Truncate(l, iw, "…")
	}
	b := lipgloss.RoundedBorder()
	if !joined { // the list pane's right edge is the shared line: tees where the chat pane meets it
		b.TopRight, b.BottomRight = "┬", "┴"
	}
	return lipgloss.NewStyle().Border(b).BorderLeft(!joined).BorderForeground(c).Width(iw).Height(h - 2).
		Render(strings.Join(ls, "\n"))
}

func (m tuiModel) clock(at int64) string {
	t, now := time.Unix(at, 0), m.now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Jan 2")
}

// spread puts l at the left and r at the right of a w-wide line.
func spread(l, r string, w int) string {
	gap := w - lipgloss.Width(l) - lipgloss.Width(r)
	if gap < 1 {
		l = ansi.Truncate(l, max(0, w-lipgloss.Width(r)-2), "…")
		gap = max(1, w-lipgloss.Width(l)-lipgloss.Width(r))
	}
	return l + strings.Repeat(" ", gap) + r
}

func (m tuiModel) View() string {
	m.input.Placeholder = tr("Message") // the language can change while running
	w, h := max(m.w, 60), max(m.h, 16)
	m.hits.reset()
	lw := min(36, w/3)
	rw := w - lw
	bodyH := h - 3 // header, tab bar, footer

	relay := green.Render(tr("● relay online"))
	switch {
	case m.relay == "connecting" || m.relay == "reconnecting":
		relay = warn.Render("◌ " + tr(m.relay) + "…")
	case m.relay != "online":
		relay = red.Render("○ " + tr(m.relay))
	}
	header := spread(" "+lipgloss.NewStyle().Foreground(accent).Bold(true).Render("Viper")+dim.Render(tr("  you "))+shortKey(m.me), relay+" ", w)

	var body string
	switch m.tab {
	case tabContacts:
		body = m.contactsView(w, bodyH)
	case tabWallet:
		body = m.walletView(w, bodyH)
	case tabProfile:
		body = m.profileView(w, bodyH)
	case tabSettings:
		body = m.settingsView(w, bodyH)
	case tabMarket:
		body = m.marketView(w, bodyH)
	case tabBot:
		body = m.botView(w, bodyH)
	default:
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.listView(lw, bodyH), m.chatView(rw, bodyH))
	}
	switch m.ov {
	case ovNewChat:
		body = place(body, m.newChatView(), w)
	case ovHelp:
		body = place(body, helpView(), w)
	case ovReact:
		body = place(body, m.reactView(), w)
	case ovModels:
		body = place(body, m.modelsView(), w)
	case ovNearby:
		body = place(body, m.nearbyView(), w)
	case ovKnow:
		body = place(body, m.knowView(), w)
	}
	if m.voice != nil {
		body = place(body, m.voiceView(), w)
	} else if m.aiRead != nil && m.current() == m.aiRead.conv {
		card := m.readView()
		x, y := cardAt(card, bodyH, w)
		m.hits.addButtons(card, x, y, []string{"[ y  Read ]", "[ n  Cancel ]", "[ Enter  Close ]"}, []string{"y", "n", "enter"})
		body = place(body, card, w)
	} else if m.aiDraft != nil && m.current() == m.aiDraft.conv {
		card := m.draftView()
		x, y := cardAt(card, bodyH, w)
		m.hits.addButtons(card, x, y, []string{"[ Enter  Send ]", "[ Esc  Cancel ]", "[ Enter  Close ]"}, []string{"enter", "esc", "enter"})
		body = place(body, card, w)
	}
	body = m.selOverlay(body, lw, bodyH, w) // tui_select.go
	if items := m.palette(); len(items) > 0 {
		pv := m.paletteView(items, min(rw-4, 80))
		py := bodyH - 4 - lipgloss.Height(pv)
		for i := range items {
			m.hits.add("pal", "", i, lw+3, bodyTop+py+1+i, lipgloss.Width(pv)-2, 1)
		}
		body = placeAt(body, pv, lw+2, py, w)
	}

	tabHint := tr("↑↓ chats")
	if m.tab == tabAI {
		tabHint = tr("↑↓ conversations")
	}
	foot := dim.Render(" 1-6 " + tr("tabs") + " · " + tabHint + " · " + tr("Enter open/send · Tab focus · Ctrl+N new chat · Ctrl+P profile · Ctrl+W wallet · Ctrl+S settings · / commands · ? help · Ctrl+C quit"))
	if m.delAI != "" {
		foot = " " + warn.Render("Delete \""+snip(m.name(m.delAI), 30)+"\" and its messages? y confirms, any other key cancels")
		foot += m.footButtons(foot, h-1)
	} else if m.rmPeer != "" {
		foot = " " + warn.Render("Remove "+m.name(m.rmPeer)+" from contacts? Messages stay. y confirms, any other key cancels")
		foot += m.footButtons(foot, h-1)
	} else if m.flash != "" {
		foot = " " + warn.Render(m.flash)
	}
	foot = m.selFoot(foot, h-1) // tui_select.go
	return header + "\n" + m.tabBar(w) + "\n" + body + "\n" + ansi.Truncate(foot, w, "…")
}

func (m tuiModel) listView(w, h int) string {
	iw := w - 2
	var lines []string
	cur := m.current()
	for _, key := range m.rows() {
		dot := "  "
		if m.online[key] {
			dot = green.Render("● ")
		}
		var lastText, when string
		for i := len(m.st.Messages) - 1; i >= 0; i-- {
			if msg := m.st.Messages[i]; msg.Peer == key {
				lastText, when = previewText(msg.Text), m.clock(msg.At) // forward.go: no marker characters in the list
				if msg.Mine && key != m.me {
					lastText = tr("You: ") + lastText
				}
				break
			}
		}
		if lastText == "" && key == m.me {
			lastText = tr("notes to yourself")
		}
		if c := m.st.aiConv(key); c != nil && when == "" {
			when = m.clock(c.Created)
		}
		unread := ""
		if n := m.st.Unread[key]; n > 0 {
			unread = badge.Render(fmt.Sprint(n))
		}
		l1 := spread(dot+bold.Render(m.name(key)), dim.Render(when), iw)
		l2 := spread("  "+dim.Render(strings.ReplaceAll(lastText, "\n", " ")), unread, iw)
		if key == cur {
			st := selStyle
			if m.focus == focusList && m.ov == ovNone {
				st = st.Background(lipgloss.Color("23"))
			}
			// plain text inside: nested styles would reset the row background after each span
			plain := func(s string) string { return st.Width(iw).Render(ansi.Strip(s)) }
			l1, l2 = plain(l1), plain(l2)
		}
		lines = append(lines, l1, l2, "")
	}
	inner := h - 2
	// keep the selected row on screen
	start := 0
	if selLine := *m.sp()*3 + 2; selLine >= inner-1 {
		start = selLine - inner + 2
	}
	if m.ov == ovNone {
		for r := range m.rows() {
			if top := r*3 - start; top >= 0 && top+1 < inner-1 {
				m.hits.add("row", "", r, 1, bodyTop+1+top, iw, 2)
			}
		}
	}
	lines = lines[min(start, len(lines)):]
	if len(lines) > inner-1 {
		lines = lines[:inner-1]
	}
	for len(lines) < inner-1 {
		lines = append(lines, "")
	}
	add := tr(" + Ctrl+N  new chat")
	if m.tab == tabAI {
		add = tr(" n new  d del  r rename")
	}
	lines = append(lines, dim.Render(add))
	return pane(w, h, m.focus == focusList && m.ov == ovNone, false, strings.Join(lines, "\n"))
}

func stateMark(s string) string {
	switch s {
	case statePending:
		return " ◷"
	case stateSent, stateDelivered:
		return " ✓" // the relay took it: one tick, as the app (no separate delivered mark there)
	case stateRead:
		return " ✓✓"
	case stateFailed:
		return red.Render(tr(" ! not sent"))
	}
	return ""
}

func (m tuiModel) chatView(w, h int) string {
	iw := w - 1 // no left border (pane joined)
	peer := m.current()
	sub := dim.Render(shortKey(peer))
	if peer == m.me {
		sub = dim.Render(tr("your notes, encrypted to your own key"))
	} else if isAIPeer(peer) {
		sub = "" // the line below already says "local model"
	} else if m.online[peer] {
		sub = green.Render(tr("online"))
	}
	if peer != m.me && m.p2p != nil {
		if s := m.p2p.status(peer); s != "" {
			sub += "  " + green.Render("p2p: "+s)
		}
	}
	head := []string{
		spread(" "+bold.Render(m.name(peer))+"  "+sub, m.selHeader(), iw),
		" " + dim.Render(tr("[e2e] encrypted end to end · the relay only carries ciphertext")),
		dim.Render(strings.Repeat("─", iw)),
	}
	if isAIPeer(peer) {
		head[1] = " " + dim.Render(tr("local model · nothing leaves this computer"))
		if l := m.dlLine(); l != "" {
			head[1] = " " + warn.Render(l)
		}
	}

	msgs := m.st.chat(peer)
	lines := m.chatLines(msgs, iw)
	if isAIPeer(peer) && m.ai.busy {
		lines = append(lines, dim.Render(tr("thinking…")))
	}
	if len(msgs) == 0 {
		hint := tr("No messages here yet. Type below and press Enter.")
		if peer == m.me {
			hint = tr("Saved Messages: notes to yourself, encrypted to your own key.")
		}
		if isAIPeer(peer) {
			hint = m.ai.hint()
		}
		lines = append(lines, "", lipgloss.PlaceHorizontal(iw, lipgloss.Center, dim.Render(hint)))
		if len(m.rows()) == 1 {
			lines = append(lines, "", lipgloss.PlaceHorizontal(iw, lipgloss.Center,
				dim.Render(tr("Your account is a key. Ctrl+N starts a chat with a friend's key."))))
		}
	}

	bar := m.selBar() // reply / edit bar above the input (tui_select.go)
	areaH := h - 2 - len(head) - 3 - len(bar)
	end := m.selEnd(msgs, iw, len(lines), areaH)
	start := max(0, end-areaH)
	view := lines[start:end]
	pad := max(0, areaH-len(view))
	for len(view) < areaH {
		view = append([]string{""}, view...)
	}
	if m.ov == ovNone && !m.msel.menu && !m.msel.forward && !m.msel.confirm { // clickable messages (tui_mouse.go)
		n := 0
		for i, msg := range msgs {
			if i > 0 && !sameGroup(msgs[i-1], msg) {
				n++
			}
			ht := len(m.bubble(msg, iw, i == len(msgs)-1 || !sameGroup(msg, msgs[i+1])))
			if top, bot := max(n, start), min(n+ht, end); bot > top {
				m.hits.add("msg", msg.ID, i, m.lw(), bodyTop+1+len(head)+pad+top-start, iw, bot-top)
			}
			n += ht
		}
	}

	in := m.input
	in.Width = iw - 6
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Width(iw - 2)
	if m.focus == focusInput && m.ov == ovNone {
		box = box.BorderForeground(accent)
	}
	all := append(append(head, view...), append(bar, box.Render(m.inputRow(in)))...)
	return pane(w, h, false, true, strings.Join(all, "\n"))
}

func card(title string, lines ...string) string {
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(1, 2).
		Render(lipgloss.NewStyle().Foreground(accent).Bold(true).Render(title) + "\n\n" + strings.Join(lines, "\n"))
}

func (m tuiModel) newChatView() string {
	field := func(i int, label string, in textinput.Model) string {
		in.Width = 66
		c := lipgloss.Color("240")
		if m.newField == i {
			c = accent
		}
		return label + "\n" + lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c).Width(68).Render(in.View())
	}
	errLine := ""
	if m.newErr != "" {
		errLine = red.Render(m.newErr)
	}
	status := ""
	switch {
	case m.newPending:
		status = dim.Render("looking up…")
	case m.newFound != "" && m.newFoundFor == strings.TrimSpace(m.newKey.Value()):
		status = green.Render("found " + shortKey(m.newFound) + " · Enter starts the chat")
	}
	return card("New Chat",
		field(0, "Public key or @username", m.newKey),
		field(1, "Contact name", m.newName),
		errLine,
		status,
		dim.Render("Enter next / start chat · Tab switch field · Esc cancel"))
}

func (m tuiModel) profileView(w, h int) string {
	uname := dim.Render("no username - u to set")
	if m.username != "" {
		uname = lipgloss.NewStyle().Foreground(accent).Bold(true).Render("@" + m.username)
	}
	net := tr("relay ") + shortKey(m.relayKey) + " · " + m.relay
	if m.wallet != nil {
		net = m.wallet.net + " · " + net
	}
	lines := []string{"👤", "", uname}
	hint := tr("u username · c copy key · w wallet · Esc back")
	if m.nameEdit {
		lines = []string{"👤", "", "Username: " + m.nameIn.View()}
		hint = tr("Enter save (empty removes) · Esc cancel")
		if m.namePending {
			hint = tr("saving…")
		}
		if m.nameErr != "" {
			lines = append(lines, red.Render(m.nameErr))
		}
	}
	info := []string{dim.Render(tr("Public key  ")) + bold.Render(middle(m.me, 10, 8)) + dim.Render("  c copies all 64")}
	if a := m.walletAddr(); a != "" {
		info = append(info, dim.Render(tr("Wallet      "))+bold.Render(middle(a, 8, 6)))
	}
	info = append(info, dim.Render(tr("Network     "))+net)
	lines = append(lines, "", block(info...), "",
		dim.Render(tr("Anyone with the key can write to you. No phone, no email:")),
		dim.Render(tr("your account is the key; the private half never leaves this computer.")))
	if m.flash != "" {
		lines = append(lines, "", green.Render(m.flash))
	}
	return centerTab(w, h, append(lines, "", dim.Render(hint))...)
}

func helpView() string {
	rows := [][2]string{
		{"↑ / ↓", "previous / next chat"},
		{"Enter", "open the chat · send the message"},
		{"Tab", "switch between the chat list and the input"},
		{"← / →", "from the input: ← to the chat list; from the list: → to the input"},
		{"Esc", "back to the list · close a window"},
		{"PgUp / PgDn", "scroll the chat"},
		{"Ctrl+N", "new chat: paste a public key or @username; in a chat: name this person (save as contact)"},
		{"1-6 / Alt+1-6", "tabs: Contacts, Chats, AI Chat, Wallet, Profile, Settings (digits where no text is typed; Alt+digit and Ctrl+←/→ anywhere)"},
		{"Ctrl+P", "my profile: show and copy my key; u sets my @username"},
		{"Ctrl+R", "react to their last message (empty input): pick an emoji; ←/→ and Enter"},
		{"Ctrl+W", "wallet: balance, activate, send (asks y to confirm)"},
		{"Ctrl+S", "settings: language English / Русский"},
		{"/", "in a chat: commands list; Tab/Enter completes"},
		{"/wallet send 0.1", "pay this chat's person (never sent as a message)"},
		{"/p2p", "toggle the direct P2P link with this chat's person (green bubbles while it is up)"},
		{"/contact [name]", "toggle this chat's person as a contact (removing asks y; messages stay)"},
		{"/voice /play", "record / play a voice message; Enter on a selected one plays it; /transcribe, /analyze"},
		{"Mouse", "click a tab, chat, message (a voice message plays; click again stops), menu entry or [ y ] [ n ]; wheel scrolls. Shift+drag selects text (-no-mouse off)"},
		{"?", "this help (from the list)"},
		{"Ctrl+C", "quit"},
	}
	rows = append(rows, selHelpRows()...) // tui_select.go
	var ls []string
	for _, r := range rows {
		ls = append(ls, lipgloss.NewStyle().Foreground(accent).Width(17).Render(tr(r[0]))+tr(r[1]))
	}
	ls = append(ls, "", dim.Render(tr("For scripts and AI agents: viper-cli -plain (/msg, /history, /online, /wallet, /p2p, /password, exit).")))
	return card(tr("Keys"), ls...)
}

// place draws fg centred over bg (bg is w cells wide).
func place(bg, fg string, w int) string {
	bl, fl := strings.Split(bg, "\n"), strings.Split(fg, "\n")
	fw := lipgloss.Width(fg)
	x, y := max(0, (w-fw)/2), max(0, (len(bl)-len(fl))/2)
	for i, l := range fl {
		j := y + i
		if j >= len(bl) {
			break
		}
		left := ansi.Truncate(bl[j], x, "")
		left += strings.Repeat(" ", max(0, x-lipgloss.Width(left)))
		bl[j] = ansi.Truncate(left+l+ansi.TruncateLeft(bl[j], x+fw, ""), w, "")
	}
	return strings.Join(bl, "\n")
}

// ---- running against the relay ----

// runTUI owns the terminal: the client's own prints and logs are silenced, the screen goes to the real stdout.
func runTUI(serverKey, addr string, temp bool, net string, cfg walletConfig, p2pAllow, model string) {
	tty := os.Stdout
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err == nil {
		os.Stdout = devnull
	}
	// The TUI owns the screen, so log lines go to a file next to the chats. Only log.Printf lines land there:
	// stdout (which prints decrypted text) stays /dev/null.
	if lf, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(lf)
		log.SetFlags(log.LstdFlags | log.Lmicroseconds)
		log.Printf("%s viper-cli TUI started", tag("info"))
	} else {
		log.SetOutput(io.Discard)
	}

	client, err := NewClientRelay(serverKey, temp)
	if err != nil {
		fmt.Fprintln(tty, tag("error")+" "+err.Error())
		os.Exit(1)
	}
	path := chatsFile
	if temp {
		path = ""
	}
	st, loadErr := loadStore(path)
	if err := st.openAI(client.privateKey); err != nil { // aistore.go; -temp has no path
		loadErr = errors.Join(loadErr, err)
	}
	m := newTUI(st, publicKeyToHex(client.publicKey), serverKey)
	if model == "" { // no -ai-model: the choice saved by /model
		model = m.am.target(m.activeChoice())
	}
	var lm *localModel
	m.ai, lm = newLocalAIChat(model) // in process only, no model server
	m.am.lm = lm
	client.p2p.allowCSV(p2pAllow)
	m.wallet = newWalletCtl(client.privateKey, net, cfg)
	m.p2p, m.p2pConnect = &client.p2p, client.p2pConnect
	if client.ble != nil {
		m.ble = client.ble
	}
	m.myName, m.setName = client.MyUsername, client.SetUsername // tui_tabs.go
	m.react = client.SendReaction                               // tui_react.go
	m.mediaPut = func(peer, path string) (string, error) { return client.uploadRelayFile(peer, path, nil) }
	m.mediaGet = func(id, peer string, contact bool, save func([]byte) error) error { // tui_media.go
		_, err := client.downloadRelayFile(id, func(sender string) bool { return contact && strings.EqualFold(sender, peer) }, save, nil)
		return err
	}
	if temp { // nothing is written: files live in a private temp folder for this run
		if d, err := os.MkdirTemp("", "viper-media-"); err == nil {
			media = &mediaStore{dir: d}
			defer os.RemoveAll(d)
		}
	}
	// Registry commands run here with their output captured; confirm always says no, so only the Wallet window's `y` can move money.
	m.run = func(line string) string {
		var out strings.Builder
		(&session{c: client, out: &out, confirm: func(string) bool { return false }}).dispatch(line)
		return out.String()
	}
	if loadErr != nil {
		m.flash = loadErr.Error()
	}
	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithOutput(tty)}
	if !mouseOff {
		opts = append(opts, tea.WithMouseCellMotion()) // clicks and the wheel (tui_mouse.go)
	}
	p := tea.NewProgram(m, opts...)
	client.loadV3Peers(st.V3Peers)
	client.loadAnnounced(st.Announced)
	client.onPin = func(peer string) { p.Send(pinMsg{peer: peer}) }
	client.onAnnounced = func(peer string) { p.Send(pinMsg{peer: peer, announced: true}) }
	client.onMessage = func(from, id, text string) { p.Send(incomingMsg{from: from, id: id, text: text, at: time.Now()}) }
	client.onControl = func(from, text string) { p.Send(incomingMsg{from: from, text: text, at: time.Now()}) }
	client.onPresence = func(key string, online bool) { p.Send(presenceMsg{key: key, online: online}) }
	client.onReaction = func(from, id, emoji string) { p.Send(reactionMsg{id: id, from: from, emoji: emoji}) } // tui_react.go
	online := relayMsg{status: "online", send: client.sendChat, check: client.checkDelivered, ping: client.Ping, watch: client.Presence, lookup: client.LookupUsername}
	client.onConnected = func() { p.Send(online) } // after a reconnect: presence re-subscribes, queued sends go
	go func() {
		client.fixedAddr = addr != ""
		if err := client.Connect(resolveRelayAddr(addr, serverKey, findServerAddress)); err != nil {
			p.Send(relayMsg{status: "offline: " + strings.SplitN(err.Error(), "\n", 2)[0]})
			return
		}
		if !temp {
			client.SaveKeys()
		}
		p.Send(online)
	}()
	_, err = p.Run()
	if lm != nil {
		lm.stop()
	}
	if client.getPeer() != nil {
		client.Disconnect()
	}
	os.Stdout = tty
	if err != nil {
		fmt.Println(tag("error") + " " + err.Error())
		os.Exit(1)
	}
}

// ruToLat maps a Russian ЙЦУКЕН key to the Latin key in the same place, so single-letter commands
// (v, s, a, r, c, t, u, y, n, q...) work without switching the keyboard layout.
var ruToLat = map[rune]rune{
	'й': 'q', 'ц': 'w', 'у': 'e', 'к': 'r', 'е': 't', 'н': 'y', 'г': 'u', 'ш': 'i', 'щ': 'o', 'з': 'p',
	'ф': 'a', 'ы': 's', 'в': 'd', 'а': 'f', 'п': 'g', 'р': 'h', 'о': 'j', 'л': 'k', 'д': 'l',
	'я': 'z', 'ч': 'x', 'с': 'c', 'м': 'v', 'и': 'b', 'т': 'n', 'ь': 'm',
}

func latinKey(k tea.KeyMsg) tea.KeyMsg {
	if k.Type == tea.KeyRunes && len(k.Runes) == 1 && !k.Alt {
		if r, ok := ruToLat[k.Runes[0]]; ok {
			k.Runes = []rune{r}
		}
	}
	return k
}
