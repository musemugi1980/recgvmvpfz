// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"bytes"
	"testing"
)

func TestBuildSecureCmdLayout(t *testing.T) {
	buf := buildSecureCmd(0x01010000, 8, driverVersion)
	if len(buf) != 512 {
		t.Fatalf("len = %d", len(buf))
	}
	// cmdId の分割配置: [0]=bits16-23, [1]=bits24-31, [2]=bits0-7, [3]=bits8-15
	if buf[0] != 0x01 || buf[1] != 0x01 || buf[2] != 0x00 || buf[3] != 0x00 {
		t.Fatalf("cmdId layout = %x", buf[:4])
	}
	if buf[8] != 0x00 || buf[10] != 0x08 {
		t.Fatalf("paramCount layout = %x", buf[8:12])
	}
	if !bytes.Equal(buf[12:16], []byte{0xFF, 0xFF, 0xFF, 0xFF}) {
		t.Fatalf("marker = %x", buf[12:16])
	}
	if !bytes.Equal(buf[16:48], driverVersion) {
		t.Fatal("params が 16 から置かれていない")
	}
}

func TestSwap16AndBSwap32(t *testing.T) {
	b := []byte{1, 2, 3, 4, 5}
	swap16(b, 4)
	if !bytes.Equal(b, []byte{2, 1, 4, 3, 5}) {
		t.Fatalf("swap16 = %v", b)
	}
	if got := bswap32([]byte{1, 2, 3, 4, 5, 6, 7, 8}); !bytes.Equal(got, []byte{4, 3, 2, 1, 8, 7, 6, 5}) {
		t.Fatalf("bswap32 = %v", got)
	}
}

// wireDword の符号化を手で組んで decode が戻すか。
func TestDecodeSecureResponse(t *testing.T) {
	put := func(wire []byte, off int, v uint32) {
		lo, hi := v>>16, v&0xFFFF
		wire[off] = byte(lo)
		wire[off+1] = byte(lo >> 8)
		wire[off+2] = byte(hi)
		wire[off+3] = byte(hi >> 8)
	}
	wire := make([]byte, 512)
	put(wire, 4, 0)           // status
	put(wire, 8, 2)           // paramCount
	put(wire, 16, 0x11223344) // param 0
	put(wire, 20, 0xAABBCCDD) // param 1
	decoded, status, pc := decodeSecureResponse(wire)
	if status != 0 || pc != 2 {
		t.Fatalf("status=%d pc=%d", status, pc)
	}
	if !bytes.Equal(decoded[4:8], []byte{0x44, 0x33, 0x22, 0x11}) {
		t.Fatalf("param0 = %x", decoded[4:8])
	}
	if !bytes.Equal(decoded[8:12], []byte{0xDD, 0xCC, 0xBB, 0xAA}) {
		t.Fatalf("param1 = %x", decoded[8:12])
	}
}
