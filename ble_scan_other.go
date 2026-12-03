//go:build ble && !darwin

package main

import (
	"context"

	"tinygo.org/x/bluetooth"
)

// Scan on Linux and Windows: the library's scan, filtered by the Viper service UUID here.
func (r *tinyRadio) Scan(ctx context.Context, found func(bleAdvert)) error {
	svc, err := bluetooth.ParseUUID(bleServiceUUID)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			r.a.StopScan()
		case <-done:
		}
	}()
	return r.a.Scan(func(_ *bluetooth.Adapter, sr bluetooth.ScanResult) {
		if !sr.HasServiceUUID(svc) {
			return
		}
		id := sr.Address.String()
		r.mu.Lock()
		r.addr[id] = sr.Address
		r.mu.Unlock()
		found(bleAdvert{ID: id, RSSI: int(sr.RSSI)})
	})
}
