//go:build !ble

package main

import "errors"

// bleBuilt is false in the default build: no Bluetooth code, no cgo, no extra dependency (build with -tags ble).
const bleBuilt = false

func newBLERadio() (bleRadio, error) {
	return nil, errors.New("this build has no Bluetooth: build with -tags ble")
}
