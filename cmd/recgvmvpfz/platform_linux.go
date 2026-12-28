// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build linux

package main

import (
	"github.com/musemugi1980/reccommon/usbdev"
	"github.com/musemugi1980/reccommon/usbfs"
)

// rawDevice は OS ごとの機器デバイス（Linux では usbfs.Device）。
type rawDevice = usbfs.Device

func platFind(id usbdev.ID) ([]string, error) { return usbfs.Find(id) }

func platReadID(path string) (usbdev.ID, error) { return usbfs.ReadID(path) }

func platOpen(path string) (*rawDevice, error) { return usbfs.Open(path) }

// platEndpoints は実機の記述子からエンドポイントを読む。
// Linux では機器ファイルの記述子列から読む。
func platEndpoints(raw *rawDevice, path string) ([]usbdev.Endpoint, error) {
	return usbfs.ReadEndpoints(path)
}
