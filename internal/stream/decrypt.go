// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

// Package stream は EP1 から届く TS の整形と復号を扱う。
//
// 機器は MULTI2 を内部で解除したあと、スクランブルされていた
// パケットのペイロードだけを Contents Key で再暗号化して送る
// （wanimochi-tv の TSDecryptor の写し）。方式はパケットごとに
// 固定 IV で AES-CBC 復号し、ブロックに満たない端数を
// AES-OFB（最終暗号ブロックの ECB 暗号化を鍵ストリームとする）
// で戻す。ヘッダと同期バイトは平文のまま届く。
package stream

import (
	"crypto/aes"
	"crypto/cipher"
)

// tsIVInit は復号の固定 IV（wanimochi-tv 由来）。
var tsIVInit = []byte{
	0xec, 0x8f, 0x4b, 0x6a, 0xd9, 0x2a, 0x36, 0x89,
	0x2b, 0xdf, 0xb6, 0x18, 0xfc, 0x25, 0x5e, 0xfc,
}

// Decryptor は Contents Key で TS パケットを復号する。
type Decryptor struct {
	block cipher.Block
}

// NewDecryptor は Contents Key（16 バイト）から作る。
func NewDecryptor(contentsKey []byte) (*Decryptor, error) {
	b, err := aes.NewCipher(contentsKey)
	if err != nil {
		return nil, err
	}
	return &Decryptor{block: b}, nil
}

// Decrypt は 188 バイトの TS パケットをその場で復号する。
// スクランブルされていれば true を返す。
func (d *Decryptor) Decrypt(pkt []byte) bool {
	if len(pkt) < 188 || pkt[0] != 0x47 {
		return false
	}
	sc := (pkt[3] >> 6) & 0x03
	if sc == 0 {
		return false
	}
	adapt := (pkt[3] >> 4) & 0x03
	if adapt == 0x02 {
		return false
	}
	off := 4
	if adapt == 0x03 {
		off = 5 + int(pkt[4])
	}
	if off >= 188 {
		return false
	}
	payload := pkt[off:188]
	plen := len(payload)
	cbcLen := plen &^ 0x0F
	lastCT := tsIVInit
	if cbcLen > 0 {
		lastCT = append([]byte(nil), payload[cbcLen-16:cbcLen]...)
		cipher.NewCBCDecrypter(d.block, tsIVInit).CryptBlocks(payload[:cbcLen], payload[:cbcLen])
	}
	if ofbLen := plen - cbcLen; ofbLen > 0 {
		var ks [16]byte
		d.block.Encrypt(ks[:], lastCT)
		for i := 0; i < ofbLen; i++ {
			payload[cbcLen+i] ^= ks[i]
		}
	}
	pkt[3] &^= 0xC0
	return true
}
