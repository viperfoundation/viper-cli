//go:build ble && darwin

package main

import (
	"context"
	"errors"
	"time"

	"github.com/tinygo-org/cbgo"
	"tinygo.org/x/bluetooth"
)

// Scan on macOS goes straight to CoreBluetooth WITH the service filter. tinygo's Scan passes no filter, and an iPhone
// whose app is in the background puts its service UUID in the advertisement's "overflow area", which macOS reports
// only to a scan that names the service. The connection itself still goes through tinygo (same peripheral identifier).
type scanDelegate struct {
	cbgo.CentralManagerDelegateBase
	r     *tinyRadio
	found func(bleAdvert)
}

func (d *scanDelegate) CentralManagerDidUpdateState(cbgo.CentralManager) {}

func (d *scanDelegate) DidDiscoverPeripheral(_ cbgo.CentralManager, p cbgo.Peripheral, _ cbgo.AdvFields, rssi int) {
	id := p.Identifier().String()
	var a bluetooth.Address
	a.Set(id)
	d.r.mu.Lock()
	d.r.addr[id] = a
	d.r.mu.Unlock()
	if rssi == 127 { // "unavailable" per the Core spec
		rssi = -100
	}
	d.found(bleAdvert{ID: id, RSSI: rssi})
}

func (r *tinyRadio) Scan(ctx context.Context, found func(bleAdvert)) error {
	u, err := cbgo.ParseUUID(bleServiceUUID)
	if err != nil {
		return err
	}
	cm := cbgo.NewCentralManager(nil)
	cm.SetDelegate(&scanDelegate{r: r, found: found})
	for dl := time.Now().Add(10 * time.Second); cm.State() != cbgo.ManagerStatePoweredOn; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(dl) || ctx.Err() != nil {
			return errors.New("bluetooth is not powered on or not authorized")
		}
	}
	cm.Scan([]cbgo.UUID{u}, &cbgo.CentralManagerScanOpts{AllowDuplicates: true})
	<-ctx.Done()
	cm.StopScan()
	return nil
}
