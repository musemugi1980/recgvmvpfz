// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import "testing"

// ch27 の分周値は実機プローブの出力（0x8b49）が正本。
func TestPLLDivider(t *testing.T) {
	freq, div := PLLDivider(27)
	if freq != 557143 {
		t.Fatalf("freq = %d", freq)
	}
	if div != 0x8b49 {
		t.Fatalf("divider = 0x%04x, want 0x8b49", div)
	}
}

// テーブルの正本は検証済みプローブ probe6_trc.py。生成時の正規表現
// ミスで壊れたことがあるため、要点を固定する。
func TestTunerTablesShape(t *testing.T) {
	if len(TBL_SW_RESET) != 1 || len(TBL_SW_RESET[0]) != 3 {
		t.Fatalf("TBL_SW_RESET = %v", TBL_SW_RESET)
	}
	if len(TBL_DEMOD_INIT) != 26 {
		t.Fatalf("TBL_DEMOD_INIT rows = %d, want 26", len(TBL_DEMOD_INIT))
	}
	if TBL_DEMOD_INIT[3][0] != 0x12 || TBL_DEMOD_INIT[3][1] != 0x0C {
		t.Fatalf("TBL_DEMOD_INIT[3] = %v, want [0x12 0x0c]", TBL_DEMOD_INIT[3])
	}
	if len(TBL_TUNER_INIT) != 2 || len(TBL_TUNER_INIT[0]) != 36 {
		t.Fatalf("TBL_TUNER_INIT rows = %d / row0 len = %d, want 2 / 36",
			len(TBL_TUNER_INIT), len(TBL_TUNER_INIT[0]))
	}
	if len(TBL_TS_ENABLE) != 2 || TBL_TS_ENABLE[0][1] != 0x80 || TBL_TS_ENABLE[1][1] != 0x08 {
		t.Fatalf("TBL_TS_ENABLE = %v", TBL_TS_ENABLE)
	}
}

func TestSignalTableShape(t *testing.T) {
	if len(signalTable) != 100 {
		t.Fatalf("len = %d", len(signalTable))
	}
	for i := 1; i < 100; i++ {
		if signalTable[i] <= signalTable[i-1] {
			t.Fatalf("signalTable[%d] が単調でない", i)
		}
	}
}
