// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"encoding/hex"
	"testing"

	"github.com/musemugi1980/reccommon/usbdev"
)

// fakeTransport は Transport の記録用偽物。
type fakeTransport struct {
	calls []usbdev.ControlCall
}

func (f *fakeTransport) Control(requestType, request byte, value, index uint16, data []byte, timeoutMS uint32) (int, error) {
	f.calls = append(f.calls, usbdev.ControlCall{
		RequestType: requestType, Request: request, Value: value, Index: index,
		Data: append([]byte(nil), data...),
	})
	return len(data), nil
}

func (f *fakeTransport) BulkWrite(endpoint uint8, data []byte, timeoutMS uint32) (int, error) {
	return len(data), nil
}

func (f *fakeTransport) InterruptRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	return nil, usbdev.ErrTimeout
}

func (f *fakeTransport) ClearHalt(endpoint uint8) error { return nil }

// INT APDU を送ったとき 0x8219C へ書かれる暗号文は、検証済み
// プローブ（純 Python AES）の出力と一致しなければならない。
func TestSendBCASCommandINTGolden(t *testing.T) {
	f := &fakeTransport{}
	d := New(f, Profiles[0])
	key, _ := hex.DecodeString("fef4355013e13eca50d15ed4fea9e7d8")
	d.sessionKey = key
	if err := d.SendBCASCommand([]byte{0x90, 0x30, 0x00, 0x00, 0x00}); err != nil {
		t.Fatal(err)
	}
	want, _ := hex.DecodeString("b2255c42d31b1b353f96713c1c57833f")
	var found bool
	for _, c := range f.calls {
		if c.RequestType == 0x40 && c.Request == reqRegRW && c.Index == 0x219C {
			found = true
			if hex.EncodeToString(c.Data) != hex.EncodeToString(want) {
				t.Fatalf("BCAS cmd write = %x, want %x", c.Data, want)
			}
		}
	}
	if !found {
		t.Fatal("0x8219C への書き込みが記録されていない")
	}
}
