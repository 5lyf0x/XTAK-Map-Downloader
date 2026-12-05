//go:build linux

package main

import "fmt"

func portableDevices() ([]PortableDevice, error) { return []PortableDevice{}, nil }
func withPortable(id string, fn func(portableStore) error) error {
	return fmt.Errorf("Android MTP export requires Windows")
}
