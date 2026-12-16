// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package sxvldev

import (
	"bytes"
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"

	"recgvmvpfz/internal/sxvl/session"
)

// このファイルはストリーム受信の回帰テスト。実機キャプチャ
// (sxvl の capture/OURS_ANALYSIS.md) で、以前の実装
// (12 本同時 + 1 秒期限でキャンセル→投げ直し) が、応答の
// 充填にかかる時間より先に全ての読みをキャンセルし続け、
// 30 秒で受信 0 バイトになったことが分かっている。
// ここでは「応答が 1 秒より遅れて来る」フェイクサーバーで
// その失敗モードを再現し、現在の実装 (1 本ピンポン・期限なし)
// では塊が届くことと、キャンセルが Stop の 1 回だけである
// ことを固定する。

// slowBulkServer はバルク IN にだけ delay 遅れて応答する。
type slowBulkServer struct {
	ln     net.Listener
	delay  time.Duration
	mu     sync.Mutex
	bulkIn int
	cancel int
}

func startSlowBulkServer(t *testing.T, delay time.Duration) *slowBulkServer {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &slowBulkServer{ln: ln, delay: delay}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		for {
			frame, err := readTCPRequest(conn)
			if err != nil {
				return
			}
			typ := binary.BigEndian.Uint16(frame[0:2])
			seq := binary.BigEndian.Uint16(frame[2:4])
			switch typ {
			case session.TypeBulkIn:
				s.mu.Lock()
				s.bulkIn++
				s.mu.Unlock()
				go func() {
					time.Sleep(s.delay)
					resp := session.BuildResponse(session.TypeBulkIn, seq,
						bytes.Repeat([]byte{0x47}, 32768))
					_, _ = conn.Write(resp)
				}()
			case session.TypeBulkIn | session.CancelBit:
				s.mu.Lock()
				s.cancel++
				s.mu.Unlock()
			}
		}
	}()
	return s
}

func (s *slowBulkServer) counts() (bulkIn, cancel int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bulkIn, s.cancel
}

func TestStreamSlowResponseIsNotCanceled(t *testing.T) {
	// 応答は旧実装の期限 (1 秒) より遅い 1.3 秒で来る。
	srv := startSlowBulkServer(t, 1300*time.Millisecond)

	mux, err := session.DialMux(srv.ln.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	mux.SetDeviceAddress(17)
	d := &Device{mux: mux}

	strm, err := d.StartStream(0x81, 12, 32768, 4)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case chunk := <-strm.Chunks:
		if len(chunk) != 32768 {
			t.Errorf("塊 = %d バイト, want 32768", len(chunk))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("遅い応答の塊が届かない (期限切れキャンセルの再発)")
	}
	// 塊が届くまでに投げた読みは 1 本だけで、キャンセルは無いこと。
	if n, c := srv.counts(); n != 1 || c != 0 {
		t.Errorf("バルク IN / キャンセル = %d / %d 件, want 1 / 0", n, c)
	}

	// Stop では、投げ直した 1 本に対するキャンセルが 1 回だけ出る。
	strm.Stop()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, c := srv.counts()
		if c == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n, c := srv.counts(); c != 1 {
		t.Errorf("Stop 後のバルク IN / キャンセル = %d / %d 件, want キャンセル 1", n, c)
	}
	if strm.Errors != 0 {
		t.Errorf("Stream.Errors = %d, want 0", strm.Errors)
	}
}
