// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package main

import (
	"recgvmvpfz/internal/mb86h57"
	"recgvmvpfz/internal/usbdev"
)

// rawDevice は機器バックエンドの共通表面。usbfs (Linux) /
// winusb (Windows) の直結と、SX Virtual Link 越し (sxvldev) の
// 3 つがこの形を持ち、probe / card / record は相手がどれでも
// 同じ手順で動く。各プラットフォームの包みは platform_*.go と
// sxvl.go にある。
type rawDevice interface {
	mb86h57.Transport // Control / BulkWrite / InterruptRead / ClearHalt
	// BulkRead はバルク IN から 1 回だけ読む (単発確認用)。
	BulkRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error)
	// Claim はインターフェースを取る (バックエンドによっては無動作)。
	Claim(number uint32) error
	// Endpoints は実機の記述子から読んだエンドポイントを返す。
	Endpoints() ([]usbdev.Endpoint, error)
	// StartStream はバルク IN の連続受信を始める。
	StartStream(endpoint uint8, count, size, queue int) (rawStream, error)
	// Close は機器を閉じる。SXVL では EXEC DISCONNECT まで含む。
	Close() error
}

// rawStream は連続受信の共通表面 (各バックエンドの Stream の包み)。
// 数えは Stop の前後どちらで読んでもよい (元データへの参照で読む)。
type rawStream interface {
	Chunks() <-chan []byte
	Errors() int
	Dropped() int
	ReapError() error
	Stop()
}
