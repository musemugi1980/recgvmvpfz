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

func TestFreshPeriodicParams(t *testing.T) {
	a, err := freshPeriodicParams()
	if err != nil {
		t.Fatal(err)
	}
	b, err := freshPeriodicParams()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 20 || len(b) != 20 {
		t.Fatalf("周期セキュアのパラメータ長 = %d / %d, want 20", len(a), len(b))
	}
	same := true
	for i := range a {
		if a[i] != b[i] {
			same = false
		}
	}
	if same {
		t.Fatal("周期セキュアのパラメータが毎回同じになっている")
	}
}
