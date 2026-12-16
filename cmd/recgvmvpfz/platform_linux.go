// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build linux

package main

import (
	"recgvmvpfz/internal/usbdev"
	"recgvmvpfz/internal/usbfs"
)

// linuxDevice は usbfs.Device を rawDevice の表面に合わせる包み。
type linuxDevice struct{ *usbfs.Device }

// Endpoints は機器ファイルの記述子列からエンドポイントを読む。
func (d linuxDevice) Endpoints() ([]usbdev.Endpoint, error) {
	return usbfs.ReadEndpoints(d.Path())
}

func (d linuxDevice) StartStream(endpoint uint8, count, size, queue int) (rawStream, error) {
	s, err := d.Device.StartStream(endpoint, count, size, queue)
	if err != nil {
		return nil, err
	}
	return linuxStream{s}, nil
}

// linuxStream は usbfs.Stream を rawStream の表面に合わせる包み。
type linuxStream struct{ *usbfs.Stream }

func (s linuxStream) Chunks() <-chan []byte { return s.Stream.Chunks }
func (s linuxStream) Errors() int           { return s.Stream.Errors }
func (s linuxStream) Dropped() int          { return s.Stream.Dropped }
func (s linuxStream) ReapError() error      { return s.Stream.ReapError }

func platFind(id usbdev.ID) ([]string, error) { return usbfs.Find(id) }

func platReadID(path string) (usbdev.ID, error) { return usbfs.ReadID(path) }

func platOpen(path string) (rawDevice, error) {
	d, err := usbfs.Open(path)
	if err != nil {
		return nil, err
	}
	return linuxDevice{d}, nil
}
