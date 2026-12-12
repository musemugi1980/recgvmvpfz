// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"encoding/hex"
	"testing"
)

// 実機（FZ-LO、2026-12-12）の CER_START 応答と導出鍵。
// プローブ probe3_auth.py / probe6_trc.py の出力が正本。
func TestPasswordIndexGolden(t *testing.T) {
	if got := passwordIndex(0x01); got != 3 {
		t.Fatalf("passwordIndex(0x01) = %d, want 3", got)
	}
}

func TestDeriveSessionKeyGolden(t *testing.T) {
	decoded := make([]byte, 256)
	head, _ := hex.DecodeString("00000000e504b492ed8c58564ecd1a6c683f05bf933af7099e573bf67ad76b8ecaab56d700000001")
	copy(decoded, head)
	_, key := deriveSessionKey(decoded, passwordList[3])
	want, _ := hex.DecodeString("fef4355013e13eca50d15ed4fea9e7d8")
	if hex.EncodeToString(key) != hex.EncodeToString(want) {
		t.Fatalf("derived key = %x, want %x", key, want)
	}
}
