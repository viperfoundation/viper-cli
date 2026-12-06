package main

// Media in the TUI: an incoming RELAY_FILE offer becomes a chat line and is downloaded in the background; Enter on a
// selected media message (or /play) plays it, /transcribe turns it into text with Whisper, /analyze lets the AI Chat
// model write a short analysis of the transcript (the app's "Разобрать с ИИ", Viper/MediaAnalysis.swift; no frames).

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type (
	mediaGot struct {
		id  string // the chat message
		err error
	}
	mediaText struct {
		id      string
		text    string
		err     error
		analyze bool
	}
	mediaPlayed struct{ err error }
)

// recState is a voice message being recorded (/voice). It lives behind a pointer: the model is copied on every Update.
type recState struct {
	peer     string
	dir      string // private temp folder holding the m4a while recording
	path     string
	started  time.Time
	starting bool // the microphone is being opened (the first time it asks for permission)
	cancel   bool // Esc while starting
}

type (
	recStarted struct{ err error }
	recTick    struct{}
	uploadDone struct {
		id    string // the chat message
		offer string
		err   error
	}
)

// mediaPutFn uploads the file at path for peer and returns its transfer id.
type mediaPutFn func(peer, path string) (string, error)

// mediaGetFn downloads transfer id (from peer, a contact or not) and hands the file to save.
type mediaGetFn func(id, peer string, contact bool, save func([]byte) error) error

// mediaMsg is the chat message with this id when it carries media.
func (m tuiModel) mediaMsg(id string) *storedMsg {
	for i := range m.st.Messages {
		if m.st.Messages[i].ID == id && m.st.Messages[i].Media != nil {
			return &m.st.Messages[i]
		}
	}
	return nil
}

// fetchCmd downloads the file of message id in the background (once at a time per file).
func (m *tuiModel) fetchCmd(id string) tea.Cmd {
	msg := m.mediaMsg(id)
	if msg == nil || msg.Mine || msg.Media.File != "" || msg.Media.Gone || m.mediaGet == nil {
		return nil
	}
	key := "dl:" + msg.Media.ID
	if m.inflight[key] {
		return nil
	}
	m.inflight[key] = true
	ref, peer, contact, get := *msg.Media, msg.Peer, m.st.isContact(msg.Peer), m.mediaGet
	return func() tea.Msg {
		return mediaGot{id, get(ref.ID, peer, contact, func(b []byte) error { return media.save(ref.ID, b) })}
	}
}

// receivedMedia stores a media offer's message result: the file landed, or why not.
func (m tuiModel) gotMedia(g mediaGot) (tea.Model, tea.Cmd) {
	msg := m.mediaMsg(g.id)
	if msg == nil {
		return m, nil
	}
	delete(m.inflight, "dl:"+msg.Media.ID)
	r := msg.Media
	switch {
	case g.err == nil:
		r.File, r.Err = r.ID, ""
	case errors.Is(g.err, errTransferGone):
		r.Gone, r.Err = true, "expired on the relay"
	default:
		r.Err = snip(g.err.Error(), 60)
		m.flash = "download: " + g.err.Error()
	}
	msg.Text = r.line()
	m.save()
	return m, nil
}

// mediaTarget: the selected message when it is media, else the newest media message of the open chat.
func (m tuiModel) mediaTarget() (storedMsg, bool) {
	msgs := m.st.chat(m.current())
	if m.selOn() && m.msel.idx < len(msgs) && msgs[m.msel.idx].Media != nil {
		return msgs[m.msel.idx], true
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Media != nil {
			return msgs[i], true
		}
	}
	return storedMsg{}, false
}

// mediaOpen is Enter on a media message: download it if it is not here, else play it.
func (m tuiModel) mediaOpen(msg storedMsg) (tuiModel, tea.Cmd) {
	r := msg.Media
	switch {
	case r.File == "" && r.Gone:
		m.flash = "this file expired on the relay"
	case r.File == "" && msg.Mine:
		m.flash = "not sent yet"
	case r.File == "":
		m.flash = "downloading…"
		return m, m.fetchCmd(msg.ID)
	case player.stop():
		m.flash = "stopped"
	default:
		ref := *r
		m.flash = "playing… (Esc stops)"
		return m, func() tea.Msg { return mediaPlayed{playRef(&ref)} }
	}
	return m, nil
}

// transcribeCmd runs Whisper on a stored file; analyze goes on to the AI Chat model with the text.
func (m *tuiModel) transcribeCmd(msg storedMsg, analyze bool) tea.Cmd {
	r := msg.Media
	if r.File == "" {
		m.flash = "not downloaded yet"
		return nil
	}
	if !r.transcribable() {
		m.flash = "only voice messages, circles and videos can be transcribed"
		return nil
	}
	if r.Text != "" {
		return func() tea.Msg { return mediaText{id: msg.ID, text: r.Text, analyze: analyze} }
	}
	ref, id := *r, msg.ID
	m.flash = "transcribing…"
	return func() tea.Msg {
		t, err := transcribeRef(&ref)
		return mediaText{id: id, text: t, err: err, analyze: analyze}
	}
}

// mediaTextDone keeps the transcript on the message and, for /analyze, asks the model.
func (m tuiModel) mediaTextDone(t mediaText) (tea.Model, tea.Cmd) {
	msg := m.mediaMsg(t.id)
	if msg == nil {
		return m, nil
	}
	if t.err != nil {
		m.flash = "transcribe: " + t.err.Error()
		return m, nil
	}
	if msg.Media.Text == "" {
		msg.Media.Text = t.text
		msg.Text = msg.Media.line()
		m.save()
	}
	if !t.analyze {
		m.flash = "transcribed"
		return m, nil
	}
	return m.analyzeCmd(*msg)
}

// mediaAnalysisPrompt is MediaAnalysisPrompt.build without a timeline (the CLI has no frame analysis).
func mediaAnalysisPrompt(transcript string) string {
	if transcript == "" {
		transcript = "(no speech)"
	}
	return "Analyze this voice message. Answer in " + langName(transcript) + ". " +
		"Write: 1) a summary in 1-3 sentences; 2) key points, requests, dates and names, if any; 3) the tone of the speaker. " +
		"Use only what is given below; do not invent anything.\n\nTranscript:\n" + transcript
}

// langName is MediaAnalysisPrompt.languageName: Russian when most letters are Cyrillic, else English.
func langName(text string) string {
	letters, cyr := 0, 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			letters++
			if r >= 0x0400 && r <= 0x04FF {
				cyr++
			}
		}
	}
	if cyr*2 > letters {
		return "Russian"
	}
	return "English"
}

// analyzeCmd opens a new AI Chat conversation holding the prompt and asks the model there.
func (m tuiModel) analyzeCmd(msg storedMsg) (tea.Model, tea.Cmd) {
	if m.ai.call == nil || (m.ai.pack != nil && isPackModel(m.ai.model)) {
		m.flash = "no chat model for this: pick one with /model in AI Chat (the Viper pack only answers about the app)"
		return m, nil
	}
	if m.ai.busy {
		m.flash = "AI Chat is still answering"
		return m, nil
	}
	peer := m.newAIConvQuiet(tr("Analysis: ") + strings.SplitN(msg.Media.line(), "\n", 2)[0])
	prompt := mediaAnalysisPrompt(msg.Media.Text)
	m.addAI(peer, prompt, true)
	m.ai.busy = true
	m.flash = "analysis is in AI Chat: " + m.aiTitle(peer)
	call := m.ai.call
	return m, func() tea.Msg {
		text, err := call([]chatTurn{{"system", aiSystem}, {"user", prompt}})
		return aiReplyMsg{peer: peer, text: text, err: err}
	}
}

// newAIConvQuiet adds a titled AI conversation without opening it.
func (m *tuiModel) newAIConvQuiet(title string) string {
	b := make([]byte, 6)
	rand.Read(b)
	c := aiConv{ID: hex.EncodeToString(b), Title: title, Created: m.now().Unix()}
	m.st.AIConvs = append(m.st.AIConvs, c)
	m.save()
	return aiPrefix + c.ID
}

// mediaCommand runs /play, /transcribe, /analyze on the selected or newest media message of the open chat.
func (m tuiModel) mediaCommand(name string) (tea.Model, tea.Cmd) {
	msg, ok := m.mediaTarget()
	if !ok {
		m.flash = "no voice message or file in this chat"
		return m, nil
	}
	switch name {
	case "/play":
		nm, cmd := m.mediaOpen(msg)
		return nm, cmd
	case "/transcribe":
		return m, m.transcribeCmd(msg, false)
	}
	return m, m.transcribeCmd(msg, true)
}

// mediaMenu adds the media actions to the top of a message's menu.
func mediaMenuItems(msg storedMsg) []menuItem {
	if msg.Media == nil {
		return nil
	}
	items := []menuItem{{"Play", "p"}}
	if msg.Media.transcribable() {
		items = append(items, menuItem{"Transcribe", "t"}, menuItem{"Analyze with AI", "i"})
	}
	return items
}

// mediaAct runs a media menu item.
func (m tuiModel) mediaAct(key string, msg storedMsg) (tuiModel, tea.Cmd) {
	switch key {
	case "p":
		return m.mediaOpen(msg)
	case "t":
		return m, m.transcribeCmd(msg, false)
	case "i":
		return m, m.transcribeCmd(msg, true)
	}
	return m, nil
}

// mediaMsgs handles the media messages of Update.
func (m tuiModel) mediaMsgs(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case mediaGot:
		nm, cmd := m.gotMedia(msg)
		return nm, cmd, true
	case mediaText:
		nm, cmd := m.mediaTextDone(msg)
		return nm, cmd, true
	case recStarted:
		nm, cmd := m.recStartedMsg(msg)
		return nm, cmd, true
	case recTick:
		if m.rec == nil {
			return m, nil, true
		}
		return m, recTickCmd(), true
	case uploadDone:
		nm, cmd := m.uploaded(msg)
		return nm, cmd, true
	case readChatDone:
		nm, cmd := m.readDone(msg)
		return nm, cmd, true
	case mediaPlayed:
		if msg.err != nil {
			m.flash = "play: " + msg.err.Error()
		} else {
			m.flash = ""
		}
		return m, nil, true
	}
	return m, nil, false
}

// ---- sending a voice message ----

func recTickCmd() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return recTick{} })
}

// startRecording is /voice in a person's chat: the microphone records an m4a until Enter (send) or Esc (cancel).
func (m tuiModel) startRecording() (tea.Model, tea.Cmd) {
	if isAIPeer(m.current()) || m.rec != nil {
		return m, nil
	}
	if m.mediaPut == nil {
		m.flash = "not connected to the relay yet"
		return m, nil
	}
	dir, err := os.MkdirTemp("", "viper-rec-")
	if err != nil {
		m.flash = "recording: " + err.Error()
		return m, nil
	}
	r := &recState{peer: m.current(), dir: dir, path: dir + "/voice.m4a", started: time.Now(), starting: true}
	m.rec = r
	return m, tea.Batch(recTickCmd(), func() tea.Msg { return recStarted{recordStart(r.path)} })
}

func (m tuiModel) recStartedMsg(s recStarted) (tea.Model, tea.Cmd) {
	r := m.rec
	if r == nil {
		return m, nil
	}
	if s.err != nil || r.cancel {
		if s.err == nil {
			recordStop()
		} else {
			m.flash = "recording: " + s.err.Error()
		}
		os.RemoveAll(r.dir)
		m.rec = nil
		return m, nil
	}
	r.starting, r.started = false, time.Now()
	return m, nil
}

// recKey: Enter stops and sends, Esc cancels; every other key is ignored while recording.
func (m tuiModel) recKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	r := m.rec
	switch k.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		if r.starting {
			r.cancel = true
			return m, nil
		}
		recordStop()
		os.RemoveAll(r.dir)
		m.rec = nil
		m.flash = "Recording cancelled"
	case "enter":
		if r.starting {
			return m, nil
		}
		m.rec = nil
		secs, err := recordStop()
		defer os.RemoveAll(r.dir)
		if err != nil || secs < 0.5 {
			m.flash = "too short to send"
			if err != nil {
				m.flash = "recording: " + err.Error()
			}
			return m, nil
		}
		b, err := os.ReadFile(r.path)
		if err != nil || len(b) == 0 {
			m.flash = "recording failed: nothing was recorded"
			return m, nil
		}
		return m.sendVoice(r.peer, b, int(secs*1000))
	}
	return m, nil
}

// sendVoice keeps my copy of the file and the message, then uploads and announces it in the background.
func (m tuiModel) sendVoice(peer string, m4a []byte, durMs int) (tea.Model, tea.Cmd) {
	id := hex.EncodeToString(newID32())
	if err := media.save(id, m4a); err != nil {
		m.flash = "cannot keep the recording: " + err.Error()
		return m, nil
	}
	ref := &mediaRef{ID: id, Kind: kindVoice, DurMs: durMs, Name: mediaFileName(kindVoice, durMs, id), Size: int64(len(m4a)), File: id}
	m.seq++
	mid := hex.EncodeToString(newChatMessageID(chatTail(m.st.Messages, peer)))
	m.st.Messages = append(m.st.Messages, storedMsg{ID: mid, Peer: peer, Mine: true, Text: ref.line(), At: m.now().Unix(), State: statePending, Media: ref})
	m.scroll = 0
	m.save()
	return m, m.resend(mid)
}

// uploadCmd uploads my media message's file; its offer is sent when that is done.
func (m *tuiModel) uploadCmd(msg storedMsg) tea.Cmd {
	if m.mediaPut == nil || m.inflight["ul:"+msg.ID] {
		return nil
	}
	m.inflight["ul:"+msg.ID] = true
	ref, peer, put, id := *msg.Media, msg.Peer, m.mediaPut, msg.ID
	return func() tea.Msg {
		path, done, err := media.open(&ref)
		if err != nil {
			return uploadDone{id: id, err: err}
		}
		defer done()
		x, err := put(peer, path)
		if err != nil {
			return uploadDone{id: id, err: err}
		}
		o := relayOffer{ID: x, Size: ref.Size, Kind: ref.Kind, DurMs: ref.DurMs, Name: mediaFileName(ref.Kind, ref.DurMs, x)}
		if ref.Kind == kindFile {
			o.Name = ref.Name
		}
		return uploadDone{id: id, offer: o.wire()}
	}
}

func (m tuiModel) uploaded(u uploadDone) (tea.Model, tea.Cmd) {
	delete(m.inflight, "ul:"+u.id)
	msg := m.mediaMsg(u.id)
	if msg == nil {
		return m, nil
	}
	if u.err != nil {
		m.st.setState(u.id, stateFailed)
		m.flash = "not sent: " + u.err.Error()
		m.save()
		return m, nil
	}
	msg.Media.Offer = u.offer
	m.save()
	return m, m.resend(u.id)
}

// recView is the input row while recording.
func (m tuiModel) recView() string {
	r := m.rec
	if r.starting {
		return "opening the microphone…  (Esc cancels)"
	}
	lvl := int(recordLevel() * 40)
	bar := strings.Repeat("▮", min(10, max(0, lvl))) + strings.Repeat("▯", 10-min(10, max(0, lvl)))
	d := time.Since(r.started)
	return red.Render("● REC ") + fmt.Sprintf("%d:%02d ", int(d.Minutes()), int(d.Seconds())%60) + bar + dim.Render("  Enter sends · Esc cancels")
}

// inputRow is the input box's content: the text field, or the recording line.
func (m tuiModel) inputRow(in textinput.Model) string {
	if m.rec != nil {
		return m.recView()
	}
	return in.View()
}
