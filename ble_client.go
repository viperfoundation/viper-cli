package main

// Bluetooth LE wired into the client (-ble): the same message path as the relay and P2P (seen-set dedup, vcap pins,
// the chats store), a "via Bluetooth" mark, and the /nearby and /ble commands. Transport: ble_engine.go.

import (
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// bleEnabled is the -ble flag.
var bleEnabled bool

// bleWanted: Bluetooth runs by default in a ble build; bot mode keeps it off unless -ble was given (an unattended
// bot should not raise the system Bluetooth prompt or answer over the air by surprise).
func bleWanted(flagValue, bot, given bool) bool {
	return flagValue && (bleBuilt || given) && (!bot || given)
}

func flagGiven(name string) bool {
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}

// bleAckWait is how long sendChat waits for the peer's ack before the relay gets the message under the same id.
var bleAckWait = 10 * time.Second

var bleIDs sync.Map // message id (hex) → true: carried over Bluetooth, either way

// bleCarried: this message id went over Bluetooth (the TUI marks it, checkDelivered trusts the ack).
func bleCarried(id string) bool { _, ok := bleIDs.Load(strings.ToLower(id)); return ok }

// startBLE opens the radio and starts the engine; a failure is reported and the client goes on without Bluetooth.
func (c *ClientRelay) startBLE() {
	radio, err := newBLERadio()
	if err != nil {
		c.Output(tag("warn") + " Bluetooth off: " + err.Error() + "\n")
		return
	}
	e := newBLEEngine(radio, c.privateKey)
	e.onMessage = c.handleBLEChat
	e.onLink = func(peer string, up bool) {
		state := map[bool]string{true: "linked", false: "link down"}[up]
		c.Output(fmt.Sprintf("\n%s Bluetooth %s: %s\n", tag("ble"), state, peer))
	}
	c.ble = e
	registerBLECommands()
	go func() {
		if err := e.Run(context.Background()); err != nil {
			c.Output("\n" + tag("warn") + " Bluetooth stopped: " + err.Error() + "\n")
		}
	}()
}

// handleBLEChat takes one message from an authenticated link (the key was proven and the session is end-to-end
// encrypted, so the sender is the link's key). True = taken, the engine acks it.
func (c *ClientRelay) handleBLEChat(peer, id string, at time.Time, text string) bool {
	wire, err := hex.DecodeString(id)
	if err != nil || len(wire) != 32 {
		wire = []byte(id) // an id that is not 32 bytes of hex still dedups by its text
	}
	if !c.seen.addIfNew(peer, wire) { // shown already, by Bluetooth or by the relay: acked, not shown again
		return true
	}
	bleIDs.Store(strings.ToLower(id), true)
	text = c.openPlain(peer, []byte(text), false) // vcap: strips markers, pins on an announce naming this sender
	c.setLastPeer(peer)
	c.showChat(peer, wire, text+" (decrypted)", true)
	return true
}

// trySendBLE sends over a Bluetooth link when one is up with peer. True = the peer acked; false = use the relay
// (same stored id, so the peer merges a copy that arrives twice).
func (c *ClientRelay) trySendBLE(peer, text, storeID string) bool {
	if c.ble == nil || !c.ble.Linked(peer) {
		return false
	}
	if !c.ble.Send(peer, storeID, text, bleAckWait) {
		return false
	}
	bleIDs.Store(strings.ToLower(storeID), true)
	return true
}

var bleCmdOnce sync.Once

func registerBLECommands() {
	bleCmdOnce.Do(func() {
		register(cmdSpec{"/nearby", "/nearby", "Viper users in Bluetooth range (Bluetooth is on by default in ble builds)", runNearby})
		register(cmdSpec{"/ble", "/ble connect <number|key> | /ble disconnect <number|key>", "ask a nearby person for a Bluetooth link, or hang up", runBLE})
	})
}

func nearbyLabel(n bleNearby) string {
	switch {
	case n.Linked:
		return "linked"
	case n.Asked:
		return "requested, waiting for them to allow"
	}
	return "found"
}

func runNearby(s *session, _ string) {
	if s.c.ble == nil {
		fmt.Fprintln(s.w(), tag("warn")+" Bluetooth is off: start with -ble (and a build with -tags ble)")
		return
	}
	list := s.c.ble.Nearby()
	if len(list) == 0 {
		fmt.Fprintln(s.w(), tag("ble")+" nobody in range (they must be visible: Settings, Visible to people nearby)")
		return
	}
	for i, n := range list {
		fmt.Fprintf(s.w(), "%d. %s  %d dBm  %s\n", i+1, n.Key, n.RSSI, nearbyLabel(n))
	}
}

// pickNearby resolves "2" or a key prefix against the current list.
func pickNearby(e *bleEngine, arg string) (string, bool) {
	list := e.Nearby()
	if i, err := strconv.Atoi(arg); err == nil && i >= 1 && i <= len(list) {
		return list[i-1].Key, true
	}
	arg = strings.ToLower(arg)
	for _, n := range list {
		if arg != "" && strings.HasPrefix(n.Key, arg) {
			return n.Key, true
		}
	}
	if len(arg) == 64 { // a key not in range now: a Connect still waits for it
		return arg, true
	}
	return "", false
}

func runBLE(s *session, line string) {
	if s.c.ble == nil {
		fmt.Fprintln(s.w(), tag("warn")+" Bluetooth is off: start with -ble (and a build with -tags ble)")
		return
	}
	f := strings.Fields(line)
	if len(f) != 3 || (f[1] != "connect" && f[1] != "disconnect") {
		fmt.Fprintln(s.w(), tag("warn")+" usage: /ble connect <number|key> or /ble disconnect <number|key> (numbers from /nearby)")
		return
	}
	key, ok := pickNearby(s.c.ble, f[2])
	if !ok {
		fmt.Fprintln(s.w(), tag("warn")+" no such nearby person: see /nearby")
		return
	}
	if f[1] == "disconnect" {
		s.c.ble.Disconnect(key)
		fmt.Fprintln(s.w(), tag("ble")+" disconnected from "+key)
		return
	}
	s.c.ble.Request(key)
	fmt.Fprintln(s.w(), tag("ble")+" asked "+key+" for a link; they have to tap Allow (up to 60 s)")
}

// bleMark is the footer note of a message that went over Bluetooth.
func bleMark(m storedMsg) string {
	if m.BLE {
		return " · via Bluetooth"
	}
	return ""
}
