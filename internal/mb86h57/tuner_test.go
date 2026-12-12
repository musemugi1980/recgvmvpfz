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
