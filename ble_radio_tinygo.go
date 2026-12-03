//go:build ble

package main

// The real radio: tinygo.org/x/bluetooth (BSD-3): CoreBluetooth on macOS, BlueZ on Linux, WinRT on Windows.
// Central role only: the library has no GATT server on macOS (gatts_other.go), see SPEC-BLE.md section 7.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"tinygo.org/x/bluetooth"
)

const bleBuilt = true

type tinyRadio struct {
	a    *bluetooth.Adapter
	mu   sync.Mutex
	addr map[string]bluetooth.Address // radio id → address seen in a scan
	gone map[string]chan struct{}     // radio id → closed when that connection ends
}

func newBLERadio() (bleRadio, error) {
	a := bluetooth.DefaultAdapter
	if err := a.Enable(); err != nil {
		return nil, fmt.Errorf("bluetooth: %w", err)
	}
	r := &tinyRadio{a: a, addr: map[string]bluetooth.Address{}, gone: map[string]chan struct{}{}}
	a.SetConnectHandler(func(d bluetooth.Device, connected bool) {
		if connected {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if ch := r.gone[d.Address.String()]; ch != nil {
			close(ch)
			delete(r.gone, d.Address.String())
		}
	})
	return r, nil
}

func (r *tinyRadio) Dial(ctx context.Context, id string) (bleConn, error) {
	r.mu.Lock()
	addr, ok := r.addr[id]
	gone := make(chan struct{})
	r.gone[id] = gone
	r.mu.Unlock()
	if !ok {
		return nil, errors.New("address not seen in a scan")
	}
	dev, err := r.a.Connect(addr, bluetooth.ConnectionParams{})
	if err != nil {
		return nil, err
	}
	c := &tinyConn{dev: dev, chars: map[string]bluetooth.DeviceCharacteristic{}, gone: gone}
	svcs, err := dev.DiscoverServices(nil)
	if err != nil {
		dev.Disconnect()
		return nil, fmt.Errorf("services: %w", err)
	}
	for _, s := range svcs {
		su := strings.ToUpper(s.UUID().String())
		if su != bleServiceUUID && su != bleFastService {
			continue
		}
		chars, err := s.DiscoverCharacteristics(nil)
		if err != nil {
			dev.Disconnect()
			return nil, fmt.Errorf("characteristics: %w", err)
		}
		for _, ch := range chars {
			c.chars[strings.ToUpper(ch.UUID().String())] = ch
		}
	}
	return c, nil
}

type tinyConn struct {
	dev   bluetooth.Device
	chars map[string]bluetooth.DeviceCharacteristic
	gone  chan struct{}
}

func (c *tinyConn) Has(u string) bool { _, ok := c.chars[u]; return ok }

func (c *tinyConn) Read(u string) ([]byte, error) {
	ch, ok := c.chars[u]
	if !ok {
		return nil, errors.New("no such characteristic")
	}
	buf := make([]byte, 512)
	n, err := ch.Read(buf)
	return buf[:n], err
}

func (c *tinyConn) Write(u string, data []byte, noResponse bool) error {
	ch, ok := c.chars[u]
	if !ok {
		return errors.New("no such characteristic")
	}
	var err error
	if noResponse {
		_, err = ch.WriteWithoutResponse(data)
	} else {
		_, err = ch.Write(data)
	}
	return err
}

func (c *tinyConn) Notify(u string, fn func([]byte)) error {
	ch, ok := c.chars[u]
	if !ok {
		return errors.New("no such characteristic")
	}
	return ch.EnableNotifications(fn)
}

func (c *tinyConn) MaxWrite() int {
	for _, ch := range c.chars { // MTU-3 on every characteristic of the link
		if n, err := ch.GetMTU(); err == nil && n >= 20 {
			return int(n)
		}
		break
	}
	return 20
}

func (c *tinyConn) Gone() <-chan struct{} { return c.gone }
func (c *tinyConn) Close()                { c.dev.Disconnect() }
