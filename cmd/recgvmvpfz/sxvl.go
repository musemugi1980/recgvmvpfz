// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package main

import (
	"context"
	"fmt"
	"os"

	"recgvmvpfz/internal/mb86h57"
	"recgvmvpfz/internal/sxvldev"
	"recgvmvpfz/internal/usbdev"
)

// sxvlDevice は sxvldev.Device を rawDevice の表面に合わせる包み。
type sxvlDevice struct{ *sxvldev.Device }

func (d sxvlDevice) StartStream(endpoint uint8, count, size, queue int) (rawStream, error) {
	s, err := d.Device.StartStream(endpoint, count, size, queue)
	if err != nil {
		return nil, err
	}
	return sxvlStream{s}, nil
}

// sxvlStream は sxvldev.Stream を rawStream の表面に合わせる包み。
type sxvlStream struct{ *sxvldev.Stream }

func (s sxvlStream) Chunks() <-chan []byte { return s.Stream.Chunks }
func (s sxvlStream) Errors() int           { return s.Stream.Errors }
func (s sxvlStream) Dropped() int          { return s.Stream.Dropped }
func (s sxvlStream) ReapError() error      { return s.Stream.ReapError }

// openSXVLDevice は --sxvl 指定時に、WN-G300TVGR 越しに対象機器を
// 開く。--device はこの場合 USB の機器ファイルではなく、サーバー上の
// デバイスパス (例 dev-001/011/0) を指す。空なら GV-DTX051
// (04bb:053d) を一覧から探す。
func openSXVLDevice(c *commonFlags) (rawDevice, *mb86h57.Device, error) {
	d, err := sxvldev.Open(context.Background(), sxvldev.Options{
		Host:       c.sxvl,
		DevicePath: c.device,
		VID:        0x04bb, PID: 0x053d,
	})
	if err != nil {
		return nil, nil, err
	}
	raw := sxvlDevice{d}
	profile, ok := mb86h57.ProfileFor(usbdev.ID{Vendor: d.VID(), Product: d.PID()})
	if !ok {
		raw.Close()
		return nil, nil, fmt.Errorf("%s の機器 %04x:%04x は対応機種ではない", c.sxvl, d.VID(), d.PID())
	}
	dev := mb86h57.New(raw, profile)
	dev.SkipInterruptSetup = c.skipIntSetup
	if eps, err := raw.Endpoints(); err == nil {
		dev.ApplyEndpoints(eps)
	}
	if c.debug {
		dev.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
		dev.Logf("%s (%s) EP out=0x%02x ts=0x%02x int=0x%02x",
			profile.Name, raw.Path(), dev.Profile.EPOut, dev.Profile.EPTS, dev.Profile.EPInt)
	}
	return raw, dev, nil
}
