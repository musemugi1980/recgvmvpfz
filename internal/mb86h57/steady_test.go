// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"encoding/hex"
	"testing"
)

// pidFilterCh27 は録画キャプチャ（fz_mtv_rec_1）の 0x81000
// 書き込み 42 件の写し。件数と各 6 バイト長、先頭の PSI 登録
// （CAT / NIT / SDT / EIT）が写し間違いで崩れていないか見る。
func TestPIDFilterTable(t *testing.T) {
	if len(pidFilterCh27) != 42 {
		t.Fatalf("登録件数 = %d, want 42", len(pidFilterCh27))
	}
	decodePID := func(b []byte) int {
		return int(b[2]&0x1F)<<8 | int(b[3])
	}
	wantPSI := []int{0x001, 0x010, 0x011, 0x012}
	for i, h := range pidFilterCh27 {
		b, err := hex.DecodeString(h)
		if err != nil {
			t.Fatalf("%d 件目: %v", i, err)
		}
		if len(b) != 6 {
			t.Fatalf("%d 件目: %d バイト, want 6", i, len(b))
		}
		if i >= 1 && i <= 4 && decodePID(b) != wantPSI[i-1] {
			t.Errorf("%d 件目: PID 0x%03x, want 0x%03x", i, decodePID(b), wantPSI[i-1])
		}
	}
}

// 周期セキュアコマンド対のパラメータ導出のゴールデンテスト。
// 実キャプチャ（fz_mtv_rec2_2、セッション鍵は実機導出と同一の
// fef43550…）の先頭ペアを使う。このセッションではキャプチャ
// 前に 6 回のペアが完了していたためカウンタは 7。
func TestPeriodicParamsGolden(t *testing.T) {
	key, err := hex.DecodeString("fef4355013e13eca50d15ed4fea9e7d8")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString("02010200000000000000000883bbdada" +
		"4b7ce9c7542bddfdc5097d1f59f9b2597072d1a65941c9173aea33f3234a3e" +
		"ecc37e5785a4b8cedb2177567a")
	if err != nil {
		t.Fatal(err)
	}
	resp := make([]byte, 512)
	copy(resp, raw)
	processSecureResponse(resp, key)
	got := periodicParams(resp, 7)
	want, err := hex.DecodeString("eacb51b09442afa25ea5d00b8e8511dd4311b3e3")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("導出パラメータ長 = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("導出パラメータ = %x, want %x", got, want)
		}
	}
}
