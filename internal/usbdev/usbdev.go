// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

// Package usbdev は USB 機器の ID とエンドポイントの形だけを置く、
// OS 非依存の小さなパッケージ。Linux の usbfs 実装と Windows の
// WinUSB 実装の両方が、機器側のコード（mb86h57）と同じ型を
// 共有するために使う。
package usbdev

import (
	"errors"
	"fmt"
	"sync"
)

// ID は USB のベンダーと製品の番号。
type ID struct{ Vendor, Product uint16 }

func (id ID) String() string { return fmt.Sprintf("%04x:%04x", id.Vendor, id.Product) }

// Endpoint はコンフィギュレーション記述子から読んだエンドポイント。
type Endpoint struct {
	Address   uint8 // bit7: 1=IN、bit3..0: 番号
	Interrupt bool  // true: 割り込み転送、false: バルク転送
	MaxPacket int
}

// ErrTimeout は期限までに転送が終わらなかったことを表す、
// OS 非依存の目印（試験などで使う。各 OS の実装も同じ意味の
// エラーを持つ）。
var ErrTimeout = errors.New("転送がタイムアウトした")

// ControlCall は Mock が記録した制御転送 1 回分。
type ControlCall struct {
	RequestType, Request byte
	Value, Index         uint16
	// Data は送った内容（OUT）または受け取るための入れ物（IN）の写し。
	Data []byte
}

// Mock は制御転送だけの試験用の偽物。送られた制御転送を記録し、
// Handler が決めた答えを返す。Handler が nil のときは、IN なら
// 先頭が 1（成功）のゼロ埋め、OUT なら送った長さを返す。
type Mock struct {
	mu      sync.Mutex
	Calls   []ControlCall
	Handler func(c ControlCall) ([]byte, error)
}

// Control は制御転送を記録し、Handler（または既定）の答えを data に写す。
func (m *Mock) Control(requestType, request byte, value, index uint16, data []byte, timeoutMS uint32) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	call := ControlCall{
		RequestType: requestType, Request: request, Value: value, Index: index,
		Data: append([]byte(nil), data...),
	}
	m.Calls = append(m.Calls, call)
	if m.Handler != nil {
		resp, err := m.Handler(call)
		if err != nil {
			return 0, err
		}
		return copy(data, resp), nil
	}
	if requestType&0x80 != 0 {
		out := make([]byte, len(data))
		if len(out) > 0 {
			out[0] = 1
		}
		return copy(data, out), nil
	}
	return len(data), nil
}

// Reset は記録した呼び出しを消す。
func (m *Mock) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Calls = nil
}
