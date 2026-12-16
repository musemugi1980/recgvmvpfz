// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package session

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// このファイルは Mux (このリポジトリ側の追加) のテスト。
// フェイクサーバーは実プロトコルのフレームを読み、種類ごとに
// 違う遅延で応答することで、連番による応答の振り分けを確かめる。

// サーバー側のフレーム読み取りは bulk_test.go の readRequestFrame を使う。

// fakeMuxServer は受けたフレームを記録し、handle で応答を返す。
type fakeMuxServer struct {
	mu       sync.Mutex
	frames   [][]byte
	cancels  []*XferRequest
	handle   func(frame []byte) (resp []byte) // nil なら応答しない
	listener net.Listener
}

func startFakeMuxServer(t *testing.T, handle func(frame []byte) []byte) *fakeMuxServer {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeMuxServer{handle: handle, listener: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		for {
			frame, err := readRequestFrame(conn)
			if err != nil {
				return
			}
			s.mu.Lock()
			s.frames = append(s.frames, frame)
			if req, err := ParseXferRequest(frame); err == nil && req.Cancel() {
				s.cancels = append(s.cancels, req)
			}
			s.mu.Unlock()
			if s.handle == nil {
				continue
			}
			if resp := s.handle(frame); resp != nil {
				if _, err := conn.Write(resp); err != nil {
					return
				}
			}
		}
	}()
	return s
}

func (s *fakeMuxServer) addr() string { return s.listener.Addr().String() }

func (s *fakeMuxServer) cancelCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.cancels)
}

// TestMuxConcurrentTransfers は、種類の違う転送を同時に投げても
// 応答が連番で正しく振り分けられることを確かめる。サーバーは
// わざと制御転送の応答を遅らせる。
func TestMuxConcurrentTransfers(t *testing.T) {
	srv := startFakeMuxServer(t, func(frame []byte) []byte {
		typ := binary.BigEndian.Uint16(frame[0:2])
		seq := binary.BigEndian.Uint16(frame[2:4])
		switch typ {
		case TypeControl:
			// 制御の応答は遅らせる (先に来たバルク応答と順序が入れ替わる)。
			time.Sleep(50 * time.Millisecond)
			return BuildResponse(TypeControl, seq, []byte{0x00, 0x11})
		case TypeBulkIn:
			req, err := ParseXferRequest(frame)
			if err != nil {
				return nil
			}
			data := bytes.Repeat([]byte{byte(seq)}, int(req.Length))
			return BuildResponse(TypeBulkIn, seq, data)
		case TypeBulkOut:
			return BuildResponse(TypeBulkOut, seq, nil)
		case TypeInterruptIn:
			return BuildResponse(TypeInterruptIn, seq, []byte{0x20, 0x00, 0x00})
		}
		return nil
	})

	mux, err := DialMux(srv.addr(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	mux.SetDeviceAddress(11)

	var wg sync.WaitGroup
	errs := make(chan error, 4)

	wg.Add(1)
	go func() { // バルク IN (TS のつもり)
		defer wg.Done()
		data, err := mux.BulkRead(0x81, 4096, 5*time.Second)
		if err != nil {
			errs <- err
			return
		}
		if len(data) != 4096 {
			errs <- errors.New("バルク IN の長さが違う")
		}
	}()
	wg.Add(1)
	go func() { // 制御 IN
		defer wg.Done()
		data, err := mux.ControlTransfer(Setup{
			RequestType: 0xC0, Request: 0xBC, Value: 0, Index: 0x2008, Length: 2,
		}, 5*time.Second)
		if err != nil {
			errs <- err
			return
		}
		if !bytes.Equal(data, []byte{0x00, 0x11}) {
			errs <- errors.New("制御 IN のデータが違う")
		}
	}()
	wg.Add(1)
	go func() { // バルク OUT
		defer wg.Done()
		if err := mux.BulkWrite(0x02, bytes.Repeat([]byte{0xAB}, 100), 5*time.Second); err != nil {
			errs <- err
		}
	}()
	wg.Add(1)
	go func() { // 割り込み IN
		defer wg.Done()
		data, err := mux.InterruptRead(0x83, 64, 5*time.Second)
		if err != nil {
			errs <- err
			return
		}
		if len(data) != 3 || data[0] != 0x20 {
			errs <- errors.New("割り込み IN のデータが違う")
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// デバイスアドレス (パス中間の数) がフレームに乗っていること。
	srv.mu.Lock()
	defer srv.mu.Unlock()
	sawBulk := false
	for _, f := range srv.frames {
		if binary.BigEndian.Uint16(f[0:2]) == TypeBulkIn {
			sawBulk = true
			if f[6] != 11 {
				t.Errorf("バルク IN のデバイスアドレス = %d, want 11", f[6])
			}
			if f[7] != 0x81 {
				t.Errorf("バルク IN のエンドポイント = 0x%02x, want 0x81", f[7])
			}
		}
	}
	if !sawBulk {
		t.Error("バルク IN フレームが届いていない")
	}
}

// TestMuxInterruptTimeoutCancels は、割り込み読みが期限切れしたとき
// 対象連番のキャンセルフレームが送られ、遅れて来た応答が後の転送を
// 壊さないことを確かめる。
func TestMuxInterruptTimeoutCancels(t *testing.T) {
	var mu sync.Mutex
	var interruptSeq uint16 = 0xffff
	srv := startFakeMuxServer(t, func(frame []byte) []byte {
		typ := binary.BigEndian.Uint16(frame[0:2])
		seq := binary.BigEndian.Uint16(frame[2:4])
		switch typ {
		case TypeInterruptIn:
			mu.Lock()
			interruptSeq = seq
			mu.Unlock()
			return nil // 割り込みには答えない (期限切れさせる)
		case TypeControl:
			return BuildResponse(TypeControl, seq, []byte{0x5A})
		}
		return nil
	})

	mux, err := DialMux(srv.addr(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	if _, err := mux.InterruptRead(0x83, 64, 150*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("割り込み読み: err = %v, want ErrTimeout", err)
	}

	// キャンセルフレームが届くまで少し待つ。
	deadline := time.Now().Add(2 * time.Second)
	for srv.cancelCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if srv.cancelCount() != 1 {
		t.Fatalf("キャンセル = %d 件, want 1", srv.cancelCount())
	}
	cancel := srv.cancels[0]
	mu.Lock()
	wantSeq := interruptSeq
	mu.Unlock()
	if cancel.Seq != wantSeq {
		t.Errorf("キャンセルの連番 = %d, want %d", cancel.Seq, wantSeq)
	}
	if cancel.Type != TypeInterruptIn|CancelBit {
		t.Errorf("キャンセルの種別 = %#04x, want %#04x", cancel.Type, TypeInterruptIn|CancelBit)
	}
	if cancel.Endpoint != 0x83 {
		t.Errorf("キャンセルのエンドポイント = 0x%02x, want 0x83", cancel.Endpoint)
	}

	// 後の制御転送が壊れていないこと。
	data, err := mux.ControlTransfer(Setup{
		RequestType: 0xC0, Request: 0xBC, Value: 0, Index: 0, Length: 1,
	}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte{0x5A}) {
		t.Errorf("制御 IN のデータ = % x, want 5a", data)
	}
}

// TestMuxBulkReadContextCancel は、BulkReadContext が context の
// 取り消しで ErrCanceled を返し、対象連番のキャンセルフレームを
// ちょうど 1 回送ることを確かめる (ストリームの Stop が使う経路)。
func TestMuxBulkReadContextCancel(t *testing.T) {
	srv := startFakeMuxServer(t, nil) // 何にも答えない

	mux, err := DialMux(srv.addr(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	mux.SetDeviceAddress(17)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := mux.BulkReadContext(ctx, 0x81, 32768)
		done <- err
	}()
	// バルク IN フレームが届いてから取り消す。
	deadline := time.Now().Add(2 * time.Second)
	for {
		srv.mu.Lock()
		n := len(srv.frames)
		srv.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	srv.mu.Lock()
	if len(srv.frames) != 1 {
		srv.mu.Unlock()
		t.Fatalf("届いたフレーム = %d 件, want 1", len(srv.frames))
	}
	reqFrame := srv.frames[0]
	srv.mu.Unlock()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, ErrCanceled) {
			t.Fatalf("BulkReadContext: err = %v, want ErrCanceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取り消してもバルク読みが戻らない")
	}

	// キャンセルフレームが 1 回だけ届き、対象連番・EP が一致すること。
	deadline = time.Now().Add(2 * time.Second)
	for srv.cancelCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if srv.cancelCount() != 1 {
		t.Fatalf("キャンセル = %d 件, want 1", srv.cancelCount())
	}
	c := srv.cancels[0]
	req, err := ParseXferRequest(reqFrame)
	if err != nil {
		t.Fatal(err)
	}
	if c.Seq != req.Seq || c.Endpoint != 0x81 || c.Type != TypeBulkIn|CancelBit {
		t.Errorf("キャンセル = seq %d ep 0x%02x type %#04x, want seq %d ep 0x81 type %#04x",
			c.Seq, c.Endpoint, c.Type, req.Seq, TypeBulkIn|CancelBit)
	}
}

// TestMuxCloseUnblocksWaiters は、応答待ちの転送が Close で
// エラーになって戻ることを確かめる。
func TestMuxCloseUnblocksWaiters(t *testing.T) {
	srv := startFakeMuxServer(t, nil) // 何にも答えない

	mux, err := DialMux(srv.addr(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := mux.BulkRead(0x81, 32768, 0) // 期限なし
		done <- err
	}()
	// フレームが届いてから閉じる。
	deadline := time.Now().Add(2 * time.Second)
	for {
		srv.mu.Lock()
		n := len(srv.frames)
		srv.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := mux.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("Close 後のバルク読みが成功した")
		}
	case <-time.After(2 * time.Second):
		t.Error("Close してもバルク読みが戻らない")
	}
}
