// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

package winusb

import "testing"

func TestParseID(t *testing.T) {
	path := `\\?\usb#vid_04bb&pid_0533#6&2f3a1b9c&0&0#{dee824ef-729b-4a0e-9c14-b7117d33a817}`
	id, err := ReadID(path)
	if err != nil {
		t.Fatal(err)
	}
	if id.Vendor != 0x04bb || id.Product != 0x0533 {
		t.Fatalf("got %s", id)
	}
	if _, err := ReadID(`\\?\usb#nope`); err == nil {
		t.Fatal("ID のないパスでエラーにならなかった")
	}
}
