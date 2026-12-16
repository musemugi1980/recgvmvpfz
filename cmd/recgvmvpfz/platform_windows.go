// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

package main

import (
	"recgvmvpfz/internal/usbdev"
	"recgvmvpfz/internal/winusb"
)

// windowsDevice は winusb.Device を rawDevice の表面に合わせる包み。
// Endpoints は winusb.Device 自身が持つ (開いたデバイスへ問い合わせる)。
type windowsDevice struct{ *winusb.Device }

func (d windowsDevice) StartStream(endpoint uint8, count, size, queue int) (rawStream, error) {
	s, err := d.Device.StartStream(endpoint, count, size, queue)
	if err != nil {
		return nil, err
	}
	return windowsStream{s}, nil
}

// windowsStream は winusb.Stream を rawStream の表面に合わせる包み。
type windowsStream struct{ *winusb.Stream }

func (s windowsStream) Chunks() <-chan []byte { return s.Stream.Chunks }
func (s windowsStream) Errors() int           { return s.Stream.Errors }
func (s windowsStream) Dropped() int          { return s.Stream.Dropped }
func (s windowsStream) ReapError() error      { return s.Stream.ReapError }

func platFind(id usbdev.ID) ([]string, error) { return winusb.Find(id) }

func platReadID(path string) (usbdev.ID, error) { return winusb.ReadID(path) }

func platOpen(path string) (rawDevice, error) {
	d, err := winusb.Open(path)
	if err != nil {
		return nil, err
	}
	return windowsDevice{d}, nil
}
