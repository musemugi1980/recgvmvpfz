// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package stream

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 正本は検証済みプローブの純 Python AES で暗号化した合成パケット。
// Contents Key 24ac9956…（FZ-LO 実機のセッションで得た値）で
// ペイロード 0x00..0xB7 が戻ること。
func TestDecryptGolden(t *testing.T) {
	key, _ := hex.DecodeString("24ac99564e7c248d8e9b8a80a5446678")
	d, err := NewDecryptor(key)
	if err != nil {
		t.Fatal(err)
	}
	pkt, _ := hex.DecodeString("47400090e3aa4bfdda0b894e28ec9fcf9269844f44e746f621cc99ce7950987db5a7f97277dde2ec975c26ce3e266a6d403e3897929516f471a268781b2bd3f8452894ab239af8e93a4e4d2d2fa4550ff64da5da9fde6d336139cec4eb37254b641d0fdb504045d621d2dd364bf04758a7b9e0e2a47375373833a82d863e8694495b24d53c86fabb44c743acbca8cbbc1062c81027e2586dfd391565f64a816a3dab41d8e7d09a5dd8aeeff9409b8fff926b48c6f91f991978d16c04")
	if len(pkt) != 188 {
		t.Fatalf("packet len = %d", len(pkt))
	}
	if !d.Decrypt(pkt) {
		t.Fatal("Decrypt が false")
	}
	want := make([]byte, 184)
	for i := range want {
		want[i] = byte(i)
	}
	if !bytes.Equal(pkt[4:], want) {
		t.Fatalf("payload = %x…", pkt[4:20])
	}
	if pkt[3] != 0x10 {
		t.Fatalf("byte3 = 0x%02x, want 0x10 (スクランブルビット消去)", pkt[3])
	}
}

func TestDecryptClearPacketUntouched(t *testing.T) {
	key, _ := hex.DecodeString("24ac99564e7c248d8e9b8a80a5446678")
	d, _ := NewDecryptor(key)
	pkt := make([]byte, 188)
	pkt[0] = 0x47
	pkt[3] = 0x10 // スクランブルなし
	if d.Decrypt(pkt) {
		t.Fatal("平文パケットで true")
	}
}

func TestPacketizerResync(t *testing.T) {
	p := &Packetizer{}
	good := make([]byte, 188)
	good[0] = 0x47
	p.Write(append([]byte{0x00, 0x11, 0x22}, good...))
	got := p.Next()
	if got == nil || len(got) != 188 || got[0] != 0x47 {
		t.Fatalf("resync 失敗: %v", got)
	}
	if p.Next() != nil {
		t.Fatal("余分なパケットが出た")
	}
}
