package main

// Voice mode in AI Chat (/voice): an ASCII orb in Viper's colours that listens (Whisper large-v3 turbo, on device),
// asks the open conversation's model, and speaks the answer with macOS `say`. Esc leaves, Enter ends the phrase now
// or interrupts the voice. The Whisper files are the app's (Viper/AIOrbWhisper.swift): same pinned revisions and
// SHA-256, downloaded once into the AI models folder. Nothing leaves the computer.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// voiceEngine is the microphone plus Whisper; the native build sets loadVoice (voice_native_darwin.go).
type voiceEngine interface {
	Listen() (string, error) // one phrase, until silence or Stop; "" when nothing was said
	Stop()                   // end the phrase now
	Cancel()                 // drop it
	Level() float64          // loudness now, for the orb
}

var loadVoice = func(modelDir, tokDir string) (voiceEngine, error) {
	return nil, errors.New(tr("voice needs the macOS build with local models (make build-native)"))
}

const (
	whisperID      = "whisper-large-v3-turbo-632MB"
	whisperRepo    = "argmaxinc/whisperkit-coreml"
	whisperRev     = "0f63a7800b00dd0226abd051b906c246e1907482"
	whisperVariant = "openai_whisper-large-v3-v20240930_turbo_632MB"
	whisperTokRepo = "openai/whisper-large-v3"
	whisperTokRev  = "06f233fe06e710322aca913c1bc4249a0d71fce1"
)

// whisperFiles: model files (under the variant folder) and the tokenizer's, sizes and SHA-256 as in the app.
var whisperFiles = []hfFile{
	{"config.json", 1_149, "f01d83dd891791d6f12421c05d3ed8ebbe70866f10d6c9a7a7e80b558ce5a0f1"},
	{"generation_config.json", 2_767, "7fbb053a023be11fbeccd8421811610308143daa93d9617c52aab4a0fa1491c6"},
	{"MelSpectrogram.mlmodelc/analytics/coremldata.bin", 243, "c5be419f8622083ac7046306400643539f0e7577c843448c36defc090d41e7ce"},
	{"MelSpectrogram.mlmodelc/coremldata.bin", 329, "98efa1e351b759e078c4044668926d32bee886caf7596ae897e08e21da45565a"},
	{"MelSpectrogram.mlmodelc/metadata.json", 1_850, "2bc552e09a6f124d9e6c178dd1a6979e010206acb26308b2224887c9dcbeb35f"},
	{"MelSpectrogram.mlmodelc/model.mil", 10_143, "c270b95b5f81d7f7d0b8a3e8f991d4e5812a37cad29349868a35b91f3a6a4463"},
	{"MelSpectrogram.mlmodelc/weights/weight.bin", 373_376, "009d9fb8f6b589accfa08cebf1c712ef07c3405229ce3cfb3a57ee033c9d8a49"},
	{"TextDecoderContextPrefill.mlmodelc/analytics/coremldata.bin", 243, "97639d36c7b137ea51c3c39b175911788f4d4a601ab03cd67a4b14164c3145e1"},
	{"TextDecoderContextPrefill.mlmodelc/coremldata.bin", 380, "2c159f5c862ec187092ea58e755d8c0b298952e22f3d75da023d7693c1c7389e"},
	{"TextDecoderContextPrefill.mlmodelc/metadata.json", 2_240, "eb88dc350fa6748a8bc3fa5fb10958152c138752ebbbac1824d2f99b4c9fc068"},
	{"TextDecoderContextPrefill.mlmodelc/model.mil", 4_092, "990ff5052fd817e28ba7c34d9d06d324c69c7c0630b6eaac9cfdf08329dbcb34"},
	{"TextDecoderContextPrefill.mlmodelc/weights/weight.bin", 12_288_192, "1310070082639173e9d81508c5f220692d489e85655aa6883cc1c7506da7fcfd"},
	{"TextDecoder.mlmodelc/analytics/coremldata.bin", 243, "4b5119bdc621c3c494f63846dc3ed43852e88826fc3b6345d42272d4b7e67724"},
	{"TextDecoder.mlmodelc/coremldata.bin", 633, "605dad4099a82cf2c7afe93e6d8e322f1c16d4160ab27bd017ec2517b81c1bdd"},
	{"TextDecoder.mlmodelc/metadata.json", 4_924, "e3ce6d83884552ffcc2c34799e8e1211dcda59f1aaea5a79bf988c6cd16abbf0"},
	{"TextDecoder.mlmodelc/model.mil", 217_177, "ebaf8566f367b6465276c3ed57bb99063888fa955b67828585bf19db24c85f56"},
	{"TextDecoder.mlmodelc/weights/weight.bin", 203_199_860, "d69700903d518ada33170ab77faaaf464496fb9ff65752c6d5a6109aa2fb02db"},
	{"AudioEncoder.mlmodelc/analytics/coremldata.bin", 243, "0dd9f529c744ed3c6be67f699588f7aadc4f366b5b7301dc31bd3f199944fbcc"},
	{"AudioEncoder.mlmodelc/coremldata.bin", 348, "ffa9eb76e8e9d9be75a4d527e5249e61d67fd43081c5aa110fd24efa6c8c5ea3"},
	{"AudioEncoder.mlmodelc/metadata.json", 1_974, "2cd0538f90a012de3f07d38669026d527490eff1dcfd2479a81c48206a90f0a2"},
	{"AudioEncoder.mlmodelc/model.mil", 7_589_739, "ef5a252831e61bb91d6547fe1add3d0658895b518d47d70004322b40a2192668"},
	{"AudioEncoder.mlmodelc/weights/weight.bin", 421_968_768, "e4740fa28ed65907af754af893dfce98473fafb84dd8d718ad346985fe7678c1"},
}

var whisperTokFiles = []hfFile{
	{"config.json", 1_272, "ad0e8d1e46f4d01f7861a21509e5d0f977d6cc1f367a370603c92541d819807b"},
	{"tokenizer_config.json", 282_843, "844b642c73a91359722f47b35705f7174686df33d252695d8572cf9ac03a6389"},
	{"tokenizer.json", 2_480_617, "6d8cbd7cd0d8d5815e478dac67b85a26bbe77c1f5e0c6d76d1ce2abc0e5f21ca"},
}

func whisperDir() string      { return filepath.Join(aiModelsDir(), whisperID) }
func whisperModelDir() string { return filepath.Join(whisperDir(), whisperVariant) }
func whisperTokDir() string   { return filepath.Join(whisperDir(), "tokenizer") }
func whisperInstalled() bool {
	_, err := os.Stat(filepath.Join(whisperDir(), verifiedMark))
	return err == nil
}
func whisperTotal() (total int64) {
	for _, f := range append(append([]hfFile{}, whisperFiles...), whisperTokFiles...) {
		total += f.Size
	}
	return total
}

// downloadWhisper fetches every file (resuming .part files) and checks size and SHA-256 before it is renamed.
func downloadWhisper(ctx context.Context, am *aiModels) error {
	dir := whisperDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	am.total.Store(whisperTotal())
	am.got.Store(0)
	if free, err := am.freeSpace(dir); err == nil && free < whisperTotal()+aiHeadroom {
		return fmt.Errorf(tr("Needs %s free, %s available"), fmtBytes(whisperTotal()+aiHeadroom), fmtBytes(free))
	}
	model := aiModelSpec{Repo: whisperRepo, Rev: whisperRev}
	for _, f := range whisperFiles {
		f.Path = whisperVariant + "/" + f.Path
		if err := am.fetch(ctx, model, dir, f); err != nil {
			return err
		}
	}
	tok := aiModelSpec{Repo: whisperTokRepo, Rev: whisperTokRev}
	for _, f := range whisperTokFiles {
		if err := am.fetch(ctx, tok, whisperTokDir(), f); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, verifiedMark), []byte(whisperRev), 0o644)
}

// ---- state ----

type voicePhase int

const (
	vInstall voicePhase = iota // Whisper is downloading
	vLoading                   // Whisper is loading (the first time CoreML prepares it for this Mac: minutes)
	vListen
	vThink
	vSpeak
	vError
)

// voiceState lives behind a pointer: the model is copied on every Update, the running say and engine are not.
type voiceState struct {
	phase  voicePhase
	peer   string // the conversation voice mode was opened in
	heard  string
	fixing bool // the chat model is fixing what Whisper heard (voiceFixPrompt)
	answer string
	err    string
	t      float64
	am     *aiModels // the Whisper download's progress
	cancel context.CancelFunc

	mu  sync.Mutex
	say *osexec.Cmd
}

var (
	voiceEng   voiceEngine // loaded once per process
	voiceEngMu sync.Mutex
)

type (
	voiceTick     struct{}
	voiceDlDone   struct{ err error }
	voiceLoaded   struct{ err error }
	voiceHeardMsg struct {
		text string
		err  error
	}
	voiceSpoken struct{}
	voiceFixed  struct{ heard, text string }
)

// voiceFixPrompt is the app's AIOrbTranscriptFix (Viper/AIOrbVoice.swift): the chat model rewrites what Whisper
// heard as the user most likely said it, names only toward the contacts listed.
func voiceFixPrompt(heard string, contacts []string) string {
	list := ""
	if len(contacts) > 0 {
		list = "\nContacts:\n" + strings.Join(contacts, "\n") + "\n"
	}
	return "The text below is a speech-recognition transcript of what a user said to the assistant of Viper Messenger. " +
		"Recognition is fast but makes mistakes: misheard words, wrong word boundaries, names written by their sound. " +
		"Rewrite it as the user most likely said it, in the same language. Change a name only to a contact from the list " +
		"when it sounds like that contact. Do not answer it and add nothing. Reply with the corrected text only.\n" +
		list + "\nTranscript: " + heard
}

// voiceFixAccept takes the model's first line as the fix, or keeps what was heard when it is empty or far too long
// (an answer, not a fix).
func voiceFixAccept(raw, heard string) string {
	t := ""
	for _, l := range strings.Split(cleanAI(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			t = l
			break
		}
	}
	for _, p := range []string{"Transcript:", "Corrected:", "Corrected text:"} {
		t = strings.TrimSpace(strings.TrimPrefix(t, p))
	}
	t = strings.Trim(t, "\"'«»“”")
	if t == "" || len([]rune(t)) > len([]rune(heard))*2+20 {
		return heard
	}
	return t
}

// voiceContacts: the names of the contacts the user chose, for the fix.
func (m tuiModel) voiceContacts() []string {
	var out []string
	for _, c := range m.st.Contacts {
		if !c.Auto && strings.TrimSpace(c.Name) != "" {
			out = append(out, c.Name)
		}
	}
	return out
}

// fixCmd asks the open conversation's model to fix the transcript; the Viper pack answers only from its guides,
// so there (and on any error) the text goes on as heard.
func (m tuiModel) fixCmd(heard string) tea.Cmd {
	if m.ai.call == nil || (m.ai.pack != nil && isPackModel(m.ai.model)) {
		return func() tea.Msg { return voiceFixed{heard, heard} }
	}
	call, prompt := m.ai.call, voiceFixPrompt(heard, m.voiceContacts())
	return func() tea.Msg {
		r, err := call([]chatTurn{{"user", prompt}})
		if err != nil {
			return voiceFixed{heard, heard}
		}
		return voiceFixed{heard, voiceFixAccept(r, heard)}
	}
}

func voiceTickCmd() tea.Cmd {
	return tea.Tick(80*time.Millisecond, func(time.Time) tea.Msg { return voiceTick{} })
}

// openVoice starts voice mode in the open AI conversation.
func (m tuiModel) openVoice() (tea.Model, tea.Cmd) {
	v := &voiceState{peer: m.current()}
	m.voice = v
	m.input.SetValue("")
	if !whisperInstalled() {
		v.phase = vInstall
		v.am = newAIModels()
		ctx, cancel := context.WithCancel(context.Background())
		v.cancel = cancel
		am := v.am
		return m, tea.Batch(voiceTickCmd(), func() tea.Msg { return voiceDlDone{downloadWhisper(ctx, am)} })
	}
	return m, tea.Batch(voiceTickCmd(), m.loadVoiceCmd())
}

func (m *tuiModel) loadVoiceCmd() tea.Cmd {
	m.voice.phase = vLoading
	return func() tea.Msg {
		voiceEngMu.Lock()
		defer voiceEngMu.Unlock()
		if voiceEng != nil {
			return voiceLoaded{}
		}
		e, err := loadVoice(whisperModelDir(), whisperTokDir())
		if err == nil {
			voiceEng = e
		}
		return voiceLoaded{err}
	}
}

func (m *tuiModel) listenCmd() tea.Cmd {
	m.voice.phase, m.voice.heard = vListen, ""
	e := voiceEng
	return func() tea.Msg {
		text, err := e.Listen()
		return voiceHeardMsg{text, err}
	}
}

func (m *tuiModel) closeVoice() {
	v := m.voice
	if v == nil {
		return
	}
	if v.cancel != nil {
		v.cancel()
	}
	if v.phase == vListen && voiceEng != nil {
		voiceEng.Cancel()
	}
	v.stopSay()
	m.voice = nil
}

func (v *voiceState) stopSay() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.say != nil && v.say.Process != nil {
		v.say.Process.Kill()
	}
	v.say = nil
}

// voiceMsg handles voice mode's messages; aiReplyMsg is stored as usual first, then spoken.
func (m tuiModel) voiceMsg(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	v := m.voice
	switch msg := msg.(type) {
	case voiceTick:
		if v == nil {
			return m, nil, true
		}
		v.t += 0.08
		return m, voiceTickCmd(), true
	case voiceDlDone:
		if v == nil || v.phase != vInstall {
			return m, nil, true
		}
		if msg.err != nil {
			v.phase, v.err = vError, tr("Whisper download: ")+msg.err.Error()
			return m, nil, true
		}
		return m, m.loadVoiceCmd(), true
	case voiceLoaded:
		if v == nil || v.phase != vLoading {
			return m, nil, true
		}
		if msg.err != nil {
			v.phase, v.err = vError, msg.err.Error()
			return m, nil, true
		}
		return m, m.listenCmd(), true
	case voiceHeardMsg:
		if v == nil || v.phase != vListen {
			return m, nil, true
		}
		if msg.err != nil {
			if msg.err.Error() == "cancelled" {
				return m, nil, true
			}
			v.phase, v.err = vError, msg.err.Error()
			return m, nil, true
		}
		text := strings.TrimSpace(msg.text)
		if text == "" || m.current() != v.peer {
			return m, m.listenCmd(), true
		}
		if d := m.aiDraft; d != nil && d.conv == v.peer { // the answer to "Send it?" (tui_ai_tools.go)
			ru := sayVoice(d.text) == "Milena"
			switch confirmWord(text) {
			case 1:
				nm, cmd := m.sendDraft()
				nm.save()
				return nm, tea.Batch(cmd, v.speak(map[bool]string{true: "Отправил.", false: "Sent."}[ru])), true
			case -1:
				m = m.cancelDraft()
				m.save()
				return m, v.speak(map[bool]string{true: "Не отправляю.", false: "Not sent."}[ru]), true
			}
			m = m.cancelDraft() // something else: a new question
		}
		v.heard, v.phase, v.fixing = text, vThink, true
		return m, m.fixCmd(text), true
	case voiceFixed:
		if v == nil || v.phase != vThink || !v.fixing || msg.heard != v.heard || m.current() != v.peer {
			return m, nil, true
		}
		v.fixing, v.heard = false, msg.text
		nm, cmd := m.askAI(msg.text)
		return nm, cmd, true
	case aiReplyMsg:
		nm, cmd := m.aiReply(msg)
		mm := nm.(tuiModel)
		if v == nil || v.phase != vThink || msg.peer != v.peer {
			return mm, cmd, true
		}
		if msg.err != nil {
			v.phase, v.err = vError, msg.err.Error()
			return mm, cmd, true
		}
		if d := mm.aiDraft; d != nil && d.conv == v.peer && len(msg.calls) > 0 {
			if d.problem != "" {
				mm.aiDraft = nil
			}
			return mm, tea.Batch(cmd, v.speak(speakable(mm.draftSpeech(d)))), true
		}
		said := speakable(stripSourceLine(msg.text))
		if said == "" {
			return mm, tea.Batch(cmd, mm.listenCmd()), true
		}
		v.phase, v.answer = vSpeak, said
		return mm, tea.Batch(cmd, v.sayCmd(said)), true
	case voiceSpoken:
		if v == nil || v.phase != vSpeak {
			return m, nil, true
		}
		return m, m.listenCmd(), true
	}
	return m, nil, false
}

// sayCmd speaks with macOS `say` in a voice for the text's script; Enter or Esc kills it.
func (v *voiceState) sayCmd(text string) tea.Cmd {
	c := osexec.Command("say", "-v", sayVoice(text), text)
	v.mu.Lock()
	v.say = c
	v.mu.Unlock()
	return func() tea.Msg {
		c.Run()
		return voiceSpoken{}
	}
}

// speak says text, then voiceSpoken starts listening again.
func (v *voiceState) speak(text string) tea.Cmd {
	v.phase, v.answer = vSpeak, text
	return v.sayCmd(text)
}

func sayVoice(text string) string {
	for _, r := range text {
		if unicode.Is(unicode.Cyrillic, r) {
			return "Milena"
		}
	}
	return "Samantha"
}

var (
	mdNoise  = regexp.MustCompile("(?s)```.*?```|`[^`]*`|https?://\\S+|[*_#>|~]")
	spaceRun = regexp.MustCompile(`\s+`)
)

// speakable drops what reads badly aloud: code, links, markdown marks.
func speakable(s string) string {
	return strings.TrimSpace(spaceRun.ReplaceAllString(mdNoise.ReplaceAllString(s, " "), " "))
}

// voiceKey: Esc leaves; Enter ends the phrase now, or cuts the voice short and listens.
func (m tuiModel) voiceKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	v := m.voice
	switch k.String() {
	case "ctrl+c":
		m.closeVoice()
		return m, tea.Quit
	case "esc", "q":
		m.closeVoice()
		return m, nil
	case "y", "n":
		if d := m.aiDraft; d != nil && d.conv == v.peer && d.problem == "" {
			v.stopSay()
			if voiceEng != nil && v.phase == vListen {
				voiceEng.Cancel()
			}
			if k.String() == "n" {
				m = m.cancelDraft()
				m.save()
				return m, m.listenCmd()
			}
			nm, cmd := m.sendDraft()
			nm.save()
			return nm, tea.Batch(cmd, nm.listenCmd())
		}
	case "enter", " ":
		switch v.phase {
		case vListen:
			voiceEng.Stop()
		case vSpeak:
			v.stopSay() // voiceSpoken follows and starts listening
		case vError:
			if voiceEng != nil {
				v.err = ""
				return m, m.listenCmd()
			}
			v.err = ""
			nm, cmd := m.openVoice()
			return nm, cmd
		}
	}
	return m, nil
}

// ---- the orb ----

const orbW, orbH = 44, 20

var (
	orbRamp   = []rune(" .·:-=+*%#@")
	orbColors = map[voicePhase][]string{ // dark to light, Viper's mint and terminal green
		vListen:  {"#0B3D1A", "#12613A", "#1AAA7E", "#3ED9A4", "#9BF5D3", "#E6FFF5"},
		vThink:   {"#0B2A3D", "#0F5A6B", "#1AAA7E", "#2BF3FF", "#A8FAFF", "#F0FFFF"},
		vSpeak:   {"#0B3D1A", "#007A36", "#00C838", "#00FF41", "#9DFFB4", "#F2FFF4"},
		vLoading: {"#141414", "#1F2A22", "#3A4A3F", "#5E7A68", "#8A918C", "#C8D0CA"},
		vInstall: {"#141414", "#1F2A22", "#3A4A3F", "#5E7A68", "#8A918C", "#C8D0CA"},
		vError:   {"#2A0B0B", "#5A1414", "#9A2A2A", "#FF5F5F", "#FFA8A8", "#FFE6E6"},
	}
)

// orbFrame draws a lit sphere: per cell the light on the sphere's normal, plus soft horizontal waves that drift
// with time. Radius breathes; while listening it swells with the microphone's level. Pure: tested by shape.
func orbFrame(t, level float64, phase voicePhase) []string {
	r := 0.78 + 0.04*math.Sin(t*2)
	speed := 0.6
	switch phase {
	case vListen:
		r += math.Min(level*4, 0.16)
	case vThink:
		speed = 2.2
	case vSpeak:
		r += 0.05 * math.Abs(math.Sin(t*7))
		speed = 1.2
	}
	lx, ly, lz := math.Cos(t*speed)*0.7, -0.45+0.2*math.Sin(t*speed*0.7), 0.75
	ln := math.Sqrt(lx*lx + ly*ly + lz*lz)
	lx, ly, lz = lx/ln, ly/ln, lz/ln
	cols := orbColors[phase]
	styles := make([]lipgloss.Style, len(cols))
	for i, c := range cols {
		styles[i] = lipgloss.NewStyle().Foreground(lipgloss.Color(c))
	}
	lines := make([]string, orbH)
	for row := 0; row < orbH; row++ {
		var b strings.Builder
		for col := 0; col < orbW; col++ {
			x := (float64(col) - orbW/2 + 0.5) / (orbW / 2)
			y := (float64(row) - orbH/2 + 0.5) / (orbH / 2)
			d2 := x*x + y*y
			if d2 > r*r {
				// a faint halo just outside the rim
				if d2 < (r+0.12)*(r+0.12) && math.Sin(math.Atan2(y, x)*9+t*3) > 0.6 {
					b.WriteString(styles[1].Render("·"))
				} else {
					b.WriteByte(' ')
				}
				continue
			}
			z := math.Sqrt(r*r - d2)
			nx, ny, nz := x/r, y/r, z/r
			light := math.Max(0, nx*lx+ny*ly+nz*lz)
			band := 0.10 * math.Sin(ny*7+nz*2-t*speed*2)
			v := math.Max(0, math.Min(0.999, 0.12+light*0.85+band))
			ch := orbRamp[1+int(v*float64(len(orbRamp)-1))%(len(orbRamp)-1)]
			b.WriteString(styles[int(v*float64(len(styles)))].Render(string(ch)))
		}
		lines[row] = b.String()
	}
	return lines
}

func (m tuiModel) voiceView() string {
	v := m.voice
	level := 0.0
	if v.phase == vListen && voiceEng != nil {
		level = voiceEng.Level()
	}
	orb := strings.Join(orbFrame(v.t, level, v.phase), "\n")
	var title, sub string
	switch v.phase {
	case vInstall:
		got, total := v.am.got.Load(), v.am.total.Load()
		title = tr("Downloading Whisper (speech model, once)")
		sub = fmt.Sprintf("%s of %s · from Hugging Face, checked by SHA-256", fmtBytes(got), fmtBytes(max(total, whisperTotal())))
	case vLoading:
		title = tr("Loading Whisper…")
		sub = tr("the first time macOS prepares it for this chip: a few minutes")
	case vListen:
		title = tr("Listening…")
		sub = tr("speak; a pause sends it · Enter sends now")
	case vThink:
		title = tr("Thinking…")
		if v.fixing {
			title = tr("Checking what I heard…")
		}
		sub = tr("you: ") + v.heard
	case vSpeak:
		title = tr("Speaking…")
		sub = tr("Enter interrupts")
	case vError:
		title = tr("Voice stopped")
		sub = v.err + tr(" · Enter retries")
	}
	tstyle := lipgloss.NewStyle().Foreground(accent).Bold(true)
	if v.phase == vError {
		tstyle = red
	}
	body := lipgloss.JoinVertical(lipgloss.Center, orb, "", tstyle.Render(title), dim.Render(snip(sub, orbW+16)), "",
		dim.Render(tr("Esc leaves voice mode · audio stays on this Mac")))
	if d := m.aiDraft; d != nil && d.conv == v.peer && d.problem == "" {
		body = lipgloss.JoinVertical(lipgloss.Center, body, "", m.draftView(tr("say \"да\" / \"yes\" or press y to send · \"нет\" or n cancels")))
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(1, 3).Render(body)
}
