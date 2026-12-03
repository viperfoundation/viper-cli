package main

// Chat bubbles: each message is a rounded box (mine right, theirs left); grey border over the relay, green over a P2P link. Consecutive
// messages from one author within 2 minutes stack with no gap and share one footer (time and delivery mark).

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const bubbleGroupSecs = 120

var p2pGreen = lipgloss.Color("42")

// readUpTo: the app's read receipt, sent inside message text as READ_UP_TO:<ms>. The app's other controls (edit,
// reaction, live location) are tagged with invisible markers, not NAME: prefixes, so they are not handled here.
const readUpTo = "READ_UP_TO:"

// controlPrefix: the app control text a message can carry ("" for user text, which is shown whatever it looks like).
func controlPrefix(text string) string {
	if strings.HasPrefix(text, readUpTo) {
		return readUpTo
	}
	return ""
}

// chatLines renders the conversation for a chat pane iw cells wide; the caller cuts it to the viewport.
func (m tuiModel) chatLines(msgs []storedMsg, iw int) []string {
	var lines []string
	for i, msg := range msgs {
		if i > 0 && !sameGroup(msgs[i-1], msg) {
			lines = append(lines, "") // one blank line between groups
		}
		last := i == len(msgs)-1 || !sameGroup(msg, msgs[i+1])
		lines = append(lines, m.selMark(i, msg, m.bubble(msg, iw, last))...) // selection marks (tui_select.go)
	}
	return lines
}

// sameGroup: same author and at most bubbleGroupSecs apart.
func sameGroup(a, b storedMsg) bool {
	return a.Mine == b.Mine && b.At-a.At <= bubbleGroupSecs && a.At-b.At <= bubbleGroupSecs
}

// bubble renders one message as a rounded box, with its footer (time, mark) under it when footer is set.
func (m tuiModel) bubble(msg storedMsg, iw int, footer bool) []string {
	c, pos := lipgloss.Color("240"), lipgloss.Left // relay: grey border, mine and theirs alike
	if msg.P2P {
		c = p2pGreen // over a direct link, either way
	}
	if msg.Mine {
		pos = lipgloss.Right
	}
	maxB := iw * 7 / 10
	text := ansi.Wrap(stripInvisible(msg.Text), max(1, maxB-4), "")
	if from, body, ok := parseForward(msg.Text); ok { // forward.go: the app shows "Forwarded from <name>" above the text
		text = dim.Render(ansi.Truncate("Forwarded from "+stripInvisible(from), max(1, maxB-4), "…")) + "\n" + ansi.Wrap(stripInvisible(body), max(1, maxB-4), "")
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c).Padding(0, 1).Render(text)
	ls := strings.Split(box, "\n")
	bw := lipgloss.Width(ls[0])
	if footer {
		meta := m.clock(msg.At) + msg.editedMark() + bleMark(msg) // (edited) mark: tui_select.go; "via Bluetooth": ble_client.go
		if msg.Mine && !(msg.P2P && msg.State != stateRead && msg.State != stateFailed) {
			meta += stateMark(msg.State) // a P2P message shows no clock or tick until it is read, as the app (ChatsView.swift:~838)
		}
		ls = append(ls, dim.Render(meta))
		bw = max(bw, lipgloss.Width(meta))
	}
	if r := m.reactLine(msg); r != "" { // tui_react.go
		ls = append(ls, r)
		bw = max(bw, ansi.StringWidth(r))
	}
	for i, l := range ls {
		ls[i] = " " + lipgloss.PlaceHorizontal(iw-2, pos, lipgloss.PlaceHorizontal(bw, pos, l))
	}
	return ls
}
