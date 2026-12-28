// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

package main

import (
	"github.com/musemugi1980/reccommon/usbdev"
	"github.com/musemugi1980/reccommon/winusb"
)

// rawDevice は OS ごとの機器デバイス（Windows では winusb.Device）。
type rawDevice = winusb.Device

func platFind(id usbdev.ID) ([]string, error) { return winusb.Find(id) }

func platReadID(path string) (usbdev.ID, error) { return winusb.ReadID(path) }

func platOpen(path string) (*rawDevice, error) { return winusb.Open(path) }

// platEndpoints は実機の記述子からエンドポイントを読む。
// Windows では開いたデバイスへ WinUSB で問い合わせる。
func platEndpoints(raw *rawDevice, path string) ([]usbdev.Endpoint, error) {
	return raw.Endpoints()
}
