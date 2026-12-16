// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package session

// Mux は Conn の多重化版で、このリポジトリ (recgvmvpfz) 側の追加。
// sxvl 本家の Conn は 1 転送ずつしか扱えないが、recgvmvpfz は
// TS 受信 (バルク IN) を回しながら制御転送と割り込み読みを並行して
// 行うため、公式クライアントと同じく複数の転送を同時に投げ、
// 応答を連番で照合する受け手が要る。
//
// 内部では応答読み取り goroutine が 1 本だけフレームを読み、
// 連番をキーに待ち手へ配る (usbfs バックエンドの reaper と同じ形)。
// フレームの組み立ては Conn と同じビルダーを使うので、ワイヤ形式は
// 実キャプチャと一致するものがそのまま流れる。
//
// 期限切れの IN 転送 (バルク / 割り込み) は、公式クライアントの
// 運用に倣ってキャンセルフレームを送って打ち切る。期限切れの前に
// 応答が届いていた場合は待ち手の取り消しが間に合わず、遅れて来た
// 応答は連番が一致しなければ読み捨てられる。

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// ErrTimeout は Mux の転送が期限までに終わらなかったことを表す。
var ErrTimeout = errors.New("session: transfer timed out")

// ErrCanceled は Mux の転送が context 経由で取り消されたことを表す。
// 取り消しの際は、期限切れと同じく対象のキャンセルフレームを送る。
var ErrCanceled = errors.New("session: transfer canceled")

// Mux は 1 本の TCP セッションを複数 goroutine で共有するクライアント。
// DialMux の直後に SetDeviceAddress を呼んでから使うこと。
type Mux struct {
	conn    net.Conn
	devAddr uint8

	wmu sync.Mutex // フレーム書き込みの直列化

	mu      sync.Mutex
	seq     uint16
	waiters map[uint16]chan *Response
	closed  bool
	readErr error // 応答読み取りが死んだ理由 (sticky)

	closeOnce sync.Once
}

// DialMux は TCP セッションを開き、応答読み取り goroutine を始める。
// 機器の確保 (JCP EXEC SCANNER CONNECT:) は呼び出し側の仕事。
func DialMux(addr string, timeout time.Duration) (*Mux, error) {
	conn, err := dialTCP(addr, timeout, 0)
	if err != nil {
		return nil, err
	}
	return newMux(conn), nil
}

// DialMuxRetry は DialMux と同じだが、サーバーが接続を拒否する間は
// budget が尽きるまで 200ms 間隔でリトライする。WN-G300TVGR は
// EXEC SCANNER CONNECT: を処理してデバイス情報パケットを送る
// (約 300ms 後) までは TCP 19540 を開かないため、確保直後の
// ダイヤルは拒否されるのが普通 (sxvl 本家の session.dialTCP 参照)。
func DialMuxRetry(addr string, timeout time.Duration, budget time.Duration) (*Mux, error) {
	conn, err := dialTCP(addr, timeout, budget)
	if err != nil {
		return nil, err
	}
	return newMux(conn), nil
}

func newMux(conn net.Conn) *Mux {
	m := &Mux{
		conn:    conn,
		devAddr: defaultDeviceAddress,
		waiters: make(map[uint16]chan *Response),
	}
	go m.readLoop()
	return m
}

// SetDeviceAddress は Conn.SetDeviceAddress と同じ。転送を始める前に呼ぶ。
func (m *Mux) SetDeviceAddress(addr uint8) { m.devAddr = addr }

// Err は応答読み取りが死んでいる場合にその理由を返す (生きていれば nil)。
func (m *Mux) Err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readErr
}

// Close はセッションを閉じ、待ち中の転送をすべてエラーで起こす。
func (m *Mux) Close() error {
	var err error
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		err = m.conn.Close()
	})
	return err
}

func (m *Mux) allocSeq() uint16 {
	m.mu.Lock()
	defer m.mu.Unlock()
	seq := m.seq
	m.seq++
	return seq
}

// readLoop は応答フレームを読み続け、連番で待ち手に配る。
func (m *Mux) readLoop() {
	for {
		header := make([]byte, ResponseHeaderLen)
		if _, err := io.ReadFull(m.conn, header); err != nil {
			m.fail(err)
			return
		}
		n := int(binary.BigEndian.Uint16(header[8:10]))
		frame := append(header, make([]byte, n)...)
		if _, err := io.ReadFull(m.conn, frame[ResponseHeaderLen:]); err != nil {
			m.fail(err)
			return
		}
		resp, err := ParseResponse(frame)
		if err != nil {
			continue // 解釈できない応答は読み捨てる
		}
		m.mu.Lock()
		ch, ok := m.waiters[resp.Seq]
		if ok {
			delete(m.waiters, resp.Seq)
		}
		m.mu.Unlock()
		if ok {
			ch <- resp // 入れ物は 1 件ぶんあり、必ず入る
		}
		// 待ち手のない応答は、キャンセル済み転送の遅れ分として捨てる。
	}
}

// fail は読み取りの死を記録し、待ち手をすべて起こす。
func (m *Mux) fail(err error) {
	m.mu.Lock()
	if m.readErr == nil {
		m.readErr = err
	}
	waiters := m.waiters
	m.waiters = make(map[uint16]chan *Response)
	m.mu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

func (m *Mux) removeWaiter(seq uint16) {
	m.mu.Lock()
	delete(m.waiters, seq)
	m.mu.Unlock()
}

// writeFrame はフレームを 1 つ書く (書き込み同士は直列化する)。
func (m *Mux) writeFrame(frame []byte) error {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	_, err := m.conn.Write(frame)
	return err
}

// roundTrip は frame を送り、連番 seq・種別 wantType の応答を待つ。
// 期限切れのとき、cancelBase が 0 でなければ (バルク IN / 割り込み IN)
// 対象のキャンセルフレームを送る。timeout が 0 以下なら期限なし
// (応答か接続の死まで待つ)。
func (m *Mux) roundTrip(frame []byte, seq, wantType uint16, endpoint uint8, cancelBase uint16, timeout time.Duration) (*Response, error) {
	return m.roundTripCtx(context.Background(), frame, seq, wantType, endpoint, cancelBase, timeout)
}

// roundTripCtx は roundTrip に context による取り消しを足したもの。
// 取り消されたら待ち手を外し、cancelBase が 0 でなければ対象の
// キャンセルフレームを送って ErrCanceled を返す。
func (m *Mux) roundTripCtx(ctx context.Context, frame []byte, seq, wantType uint16, endpoint uint8, cancelBase uint16, timeout time.Duration) (*Response, error) {
	ch := make(chan *Response, 1)
	m.mu.Lock()
	if m.readErr != nil {
		err := m.readErr
		m.mu.Unlock()
		return nil, fmt.Errorf("session: connection lost: %w", err)
	}
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("session: mux is closed")
	}
	m.waiters[seq] = ch
	m.mu.Unlock()

	if err := m.writeFrame(frame); err != nil {
		m.removeWaiter(seq)
		return nil, fmt.Errorf("session: write request: %w", err)
	}

	var timer *time.Timer
	var deadline <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			m.mu.Lock()
			err := m.readErr
			m.mu.Unlock()
			return nil, fmt.Errorf("session: connection lost: %w", err)
		}
		if resp.Type != wantType {
			return nil, fmt.Errorf("session: response type %#04x, want %#04x", resp.Type, wantType)
		}
		return resp, nil
	case <-deadline:
		m.removeWaiter(seq)
		if cancelBase != 0 {
			_ = m.Cancel(cancelBase, seq, endpoint)
		}
		return nil, ErrTimeout
	case <-ctx.Done():
		m.removeWaiter(seq)
		if cancelBase != 0 {
			_ = m.Cancel(cancelBase, seq, endpoint)
		}
		return nil, ErrCanceled
	}
}

// Cancel は Conn.Cancel と同じ (連番は消費せず、応答も来ない)。
func (m *Mux) Cancel(baseType, seq uint16, endpoint uint8) error {
	frame, err := BuildCancelRequest(seq, baseType, m.devAddr, endpoint)
	if err != nil {
		return err
	}
	if err := m.writeFrame(frame); err != nil {
		return fmt.Errorf("session: write cancel: %w", err)
	}
	return nil
}

// ControlTransfer は制御 IN 転送を 1 回行う (Conn.ControlTransfer の多重化版)。
func (m *Mux) ControlTransfer(setup Setup, timeout time.Duration) ([]byte, error) {
	seq := m.allocSeq()
	frame := buildControlRequest(seq, TypeControl, setup, m.devAddr)
	resp, err := m.roundTrip(frame, seq, TypeControl, 0, 0, timeout)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// ControlOut は制御 OUT 転送を 1 回行う (Conn.ControlOut の多重化版)。
func (m *Mux) ControlOut(setup Setup, data []byte, timeout time.Duration) ([]byte, error) {
	if len(data) != int(setup.Length) {
		return nil, fmt.Errorf("session: OUT data is %d bytes, setup wLength is %d",
			len(data), setup.Length)
	}
	seq := m.allocSeq()
	frame := buildControlRequest(seq, TypeControlOut, setup, m.devAddr)
	frame = append(frame, data...)
	resp, err := m.roundTrip(frame, seq, TypeControlOut, 0, 0, timeout)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// BulkWrite はバルク OUT へ data を書く (Conn.BulkWrite の多重化版)。
// 塊ごとに ack を待つ。timeout は塊ごとの期限。
func (m *Mux) BulkWrite(endpoint uint8, data []byte, timeout time.Duration) error {
	for len(data) > 0 {
		chunk := data
		if len(chunk) > MaxBulkChunk {
			chunk = chunk[:MaxBulkChunk]
		}
		data = data[len(chunk):]
		seq := m.allocSeq()
		frame, err := BuildBulkOutRequest(seq, m.devAddr, endpoint, chunk)
		if err != nil {
			return err
		}
		if _, err := m.roundTrip(frame, seq, TypeBulkOut, endpoint, 0, timeout); err != nil {
			return err
		}
	}
	return nil
}

// BulkRead はバルク IN 転送を 1 回行う。期限切れはキャンセルして ErrTimeout。
func (m *Mux) BulkRead(endpoint uint8, length uint32, timeout time.Duration) ([]byte, error) {
	seq := m.allocSeq()
	frame, err := buildXferHeader(seq, TypeBulkIn, m.devAddr, endpoint, length)
	if err != nil {
		return nil, err
	}
	resp, err := m.roundTrip(frame, seq, TypeBulkIn, endpoint, TypeBulkIn, timeout)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// BulkReadContext は BulkRead の context 版: 期限は設けず、応答か
// 接続の死か、ctx の取り消しまで待つ。取り消されたら対象の
// キャンセルフレームを送って ErrCanceled を返す。ストリーム受信
// のように「データが来るまで無期限に 1 本だけ投げておく」用途
// (公式クライアントのバルク IN 運用) のためのもの。
func (m *Mux) BulkReadContext(ctx context.Context, endpoint uint8, length uint32) ([]byte, error) {
	seq := m.allocSeq()
	frame, err := buildXferHeader(seq, TypeBulkIn, m.devAddr, endpoint, length)
	if err != nil {
		return nil, err
	}
	resp, err := m.roundTripCtx(ctx, frame, seq, TypeBulkIn, endpoint, TypeBulkIn, 0)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// InterruptRead は割り込み IN 転送を 1 回行う。期限切れはキャンセルして ErrTimeout。
func (m *Mux) InterruptRead(endpoint uint8, length uint32, timeout time.Duration) ([]byte, error) {
	seq := m.allocSeq()
	frame, err := buildXferHeader(seq, TypeInterruptIn, m.devAddr, endpoint, length)
	if err != nil {
		return nil, err
	}
	resp, err := m.roundTrip(frame, seq, TypeInterruptIn, endpoint, TypeInterruptIn, timeout)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}
