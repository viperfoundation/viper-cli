package main

// Raw mode: the line-oriented command loop used by scripts and AI agents. Every command registers here
// (name, usage, help, handler), so a future TUI can list them when the user types "/" and reuse the handlers.

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

type cmdSpec struct {
	Name  string // first word of the line, e.g. "/msg"
	Usage string // e.g. "/msg <public_key> <text>"
	Help  string // one line
	Run   func(s *session, line string)
}

// session is what a handler works on. confirm asks a y/N question (raw mode: the next stdin line).
type session struct {
	c       *ClientRelay
	wallet  *walletCtl
	confirm func(prompt string) bool
	quit    bool
	out     io.Writer // nil = os.Stdout (the TUI captures it)
}

func (s *session) w() io.Writer {
	if s.out != nil {
		return s.out
	}
	return os.Stdout
}

var registry []cmdSpec

func register(c cmdSpec) { registry = append(registry, c) }

// commandsMatching returns the names starting with prefix, sorted (what a TUI shows after "/").
func commandsMatching(prefix string) []string {
	var out []string
	for _, c := range registry {
		if strings.HasPrefix(c.Name, prefix) {
			out = append(out, c.Name)
		}
	}
	sort.Strings(out)
	return out
}

const unknownCommandText = " Unknown command. Use /msg, /history or /online"

// dispatch runs one trimmed input line. Unknown input prints the same warning as before the registry.
func (s *session) dispatch(line string) {
	name, _, _ := strings.Cut(line, " ")
	for _, c := range registry {
		if c.Name == name {
			c.Run(s, line)
			return
		}
	}
	fmt.Fprintln(s.w(), tag("warn")+unknownCommandText)
}

// runLegacy handles the original commands through parseCommand (main_test.go pins its rules).
func runLegacy(s *session, line string) {
	cmd := parseCommand(line)
	switch cmd.kind {
	case cmdExit:
		s.quit = true
	case cmdUsage:
		fmt.Fprintln(s.w(), cmd.text)
	case cmdMsg:
		if err := s.c.SendMessage(cmd.key, cmd.text); err != nil {
			fmt.Fprintf(s.w(), "%s %v\n", tag("warn"), err)
		}
	case cmdHistory:
		if err := s.c.GetMessageHistory(cmd.key); err != nil {
			fmt.Fprintf(s.w(), "%s Failed to get message history: %v\n", tag("warn"), err)
		}
	case cmdOnline:
		if err := s.c.Online(cmd.key); err != nil {
			fmt.Fprintf(s.w(), "%s %v\n", tag("warn"), err)
		}
	default:
		fmt.Fprintln(s.w(), tag("warn")+unknownCommandText)
	}
}

func init() {
	register(cmdSpec{"/msg", "/msg <public_key> <text>", "send encrypted message", runLegacy})
	register(cmdSpec{"/history", "/history <public_key>", "get message history with peer", runLegacy})
	register(cmdSpec{"/online", "/online <public_key>", "is this person online now, or when last seen", runLegacy})
	register(cmdSpec{"exit", "exit", "disconnect and exit", runLegacy})
	register(cmdSpec{"/wallet", "/wallet [create | send <amount> [to <public_key>] | activate]", "TON wallet: address and balance, send, activate", runWallet})
}

// runPassword: /password in the line interface; needs a terminal (old + new twice, hidden).
func runPassword(s *session, line string) {
	if err := askChangePassword(termAsker(s.w())); err != nil {
		fmt.Fprintln(s.w(), tag("warn")+" "+err.Error())
		return
	}
	fmt.Fprintln(s.w(), tag("ok")+" password changed; key and chats re-encrypted")
}

func init() {
	register(cmdSpec{"/password", "/password", "change the password of the encrypted key and chats (asks on the terminal)", runPassword})
}
