package main

import (
	"errors"
	"reflect"
	"testing"
)

// Exercise the real dial policy with fake dials and independent cooldowns.
// No sockets, registration, production addresses or message delivery.
func TestDPIRelayIsolation(t *testing.T) {
	var calls []string
	blocked := errors.New("simulated UDP outage")
	trial := func() *ClientRelay {
		c := &ClientRelay{transportMode: transportAuto}
		c.dialQUICFn = func(addr string) (relayPeer, relayTransport, error) {
			calls = append(calls, addr+"/quic")
			if addr == "B" {
				return nil, nil, nil
			}
			return nil, nil, blocked
		}
		c.dialRLDP = func(addr string) (relayPeer, relayTransport, error) {
			calls = append(calls, addr+"/rldp")
			return nil, nil, blocked
		}
		return c
	}
	endpoints := map[string]*ClientRelay{"A": trial(), "B": trial()}
	for round := 0; round < 2; round++ {
		chosen := ""
		for _, id := range []string{"A", "B"} {
			if _, _, err := endpoints[id].dialAuto(id); err == nil {
				chosen = id
				break
			}
		}
		if chosen != "B" {
			t.Fatalf("selected %q", chosen)
		}
	}
	want := []string{"A/quic", "A/rldp", "B/quic", "A/rldp", "B/quic"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("attempts %v, want %v", calls, want)
	}
}
