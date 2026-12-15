// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
)

// セキュアコマンドは 512 バイトの固定長ブロックをレジスタ窓
// 0x83000 経由でやり取りする。並びの約束事（wanimochi-tv の
// SecureAuth の写し）:
//   - cmdId と paramCount は [0]=bits16-23, [1]=bits24-31,
//     [2]=bits0-7, [3]=bits8-15 という分割で置く
//   - [12..15] は 0xFF、パラメータは [16..] から
//   - 送信時は先頭 12 バイトだけ 16 ビット単位で前後入れ替え
//   - cmdId に 0x400 ビットが立つコマンドは [12..508) を
//     セッション鍵で AES-CBC 暗号化し、語単位の入れ替えを
//     追加してから全体を 510 バイトぶん入れ替える
//   - 応答の数値は wireDword（下位 16 ビット LE << 16 | 上位
//     16 ビット LE）で読む

// swap16 は先頭 count バイトを 2 バイトずつ前後入れ替える。
func swap16(buf []byte, count int) {
	if count > len(buf) {
		count = len(buf)
	}
	for i := 0; i+1 < count; i += 2 {
		buf[i], buf[i+1] = buf[i+1], buf[i]
	}
}

// bswap32 は 4 バイトごとの並びを逆にする。
func bswap32(data []byte) []byte {
	out := make([]byte, len(data))
	for i := 0; i+3 < len(data); i += 4 {
		out[i], out[i+1], out[i+2], out[i+3] = data[i+3], data[i+2], data[i+1], data[i]
	}
	return out
}

// buildSecureCmd はセキュアコマンドの 512 バイトブロックを組む。
func buildSecureCmd(cmdID, paramCount uint32, params []byte) []byte {
	buf := make([]byte, 512)
	put := func(off int, v uint32) {
		buf[off] = byte(v >> 16)
		buf[off+1] = byte(v >> 24)
		buf[off+2] = byte(v)
		buf[off+3] = byte(v >> 8)
	}
	put(0, cmdID)
	put(8, paramCount)
	buf[12], buf[13], buf[14], buf[15] = 0xFF, 0xFF, 0xFF, 0xFF
	copy(buf[16:], params)
	return buf
}

func wireDword(wire []byte, off int) uint32 {
	lo := uint32(wire[off]) | uint32(wire[off+1])<<8
	hi := uint32(wire[off+2]) | uint32(wire[off+3])<<8
	return lo<<16 | hi
}

// decodeSecureResponse は応答ブロックから status とパラメータ列を
// 復元する。戻り値の先頭 4 バイトが status、続いて paramCount 個の
// 32 ビット値が little-endian で並ぶ。
func decodeSecureResponse(wire []byte) (decoded []byte, status, paramCount uint32) {
	paramCount = wireDword(wire, 8)
	status = wireDword(wire, 4)
	decoded = make([]byte, 256)
	binary.LittleEndian.PutUint32(decoded[0:4], status)
	for i := uint32(0); i < paramCount; i++ {
		off := 4 + i*4
		if int(off)+4 > len(decoded) {
			break
		}
		binary.LittleEndian.PutUint32(decoded[off:off+4], wireDword(wire, 16+int(i)*4))
	}
	return decoded, status, paramCount
}

// secureRegWrite は窓レジスタへ 64 バイトずつ書く。
func (d *Device) secureRegWrite(base uint32, data []byte) error {
	for off := 0; off < len(data); off += 64 {
		end := off + 64
		if end > len(data) {
			end = len(data)
		}
		if err := d.RegWrite(base+uint32(off), data[off:end]); err != nil {
			return err
		}
	}
	return nil
}

// secureRegRead は窓レジスタから 64 バイトずつ読む。
func (d *Device) secureRegRead(base uint32, length int) ([]byte, error) {
	out := make([]byte, 0, length)
	for off := 0; off < length; off += 64 {
		n := length - off
		if n > 64 {
			n = 64
		}
		b, err := d.RegRead(base+uint32(off), n)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

func aesCBC(key, data []byte, encrypt bool) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // 鍵長は呼び出し側で 16 バイトに限る
	}
	out := make([]byte, len(data))
	iv := make([]byte, aes.BlockSize)
	if encrypt {
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
	} else {
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	}
	return out
}

// processSecureResponse は窓から読んだ応答ブロックに swap16 を
// 適用し、key があれば暗号化領域 [12:508) を復号する。
func processSecureResponse(out []byte, key []byte) {
	swap16(out, 510)
	if key == nil {
		return
	}
	cipherResp := make([]byte, 496)
	for i := 0; i < 248; i++ {
		cipherResp[i*2] = out[12+i*2+1]
		cipherResp[i*2+1] = out[12+i*2]
	}
	plain := aesCBC(key, cipherResp, false)
	copy(out[12:508], plain)
}

// sendSecureCommand は input（buildSecureCmd の出力）を送り、
// 応答の 512 バイト（復号済み）を返す。暗号化の要否は cmdID の
// 0x400 ビットで決める。セキュア窓は共有資源なので、呼び出し
// 全体を secureMu で直列化する。
func (d *Device) sendSecureCommand(cmdID uint32, input []byte) ([]byte, error) {
	enc := cmdID&0x400 != 0
	return d.sendSecureCommandMode(cmdID, input, enc, enc)
}

// sendSecureCommandMode はリクエストの暗号化と応答の復号を
// 個別に指定できる版。cmdId 0x02010200（周期コマンド対の前半）
// はリクエストは平文だが応答の領域は暗号化されているため、
// そちらで使う。
func (d *Device) sendSecureCommandMode(cmdID uint32, input []byte, encryptReq, decryptResp bool) ([]byte, error) {
	d.secureMu.Lock()
	defer d.secureMu.Unlock()
	buf := append([]byte(nil), input...)
	encrypted := encryptReq && d.sessionKey != nil
	if encrypted {
		c := aesCBC(d.sessionKey, buf[12:508], true)
		for i := 0; i < 248; i++ {
			buf[12+i*2] = c[i*2+1]
			buf[12+i*2+1] = c[i*2]
		}
		swap16(buf, 510)
	} else {
		swap16(buf, 12)
	}
	if err := d.secureRegWrite(regSecure, buf); err != nil {
		return nil, err
	}
	if err := d.APICmd([6]byte{0x00, 0x00, 0x08, 0x00, 0x00, 0x00}); err != nil {
		return nil, err
	}
	got := false
	for i := 0; i < 20 && !got; i++ {
		got = len(d.GetAck(500)) > 0
	}
	if !got {
		d.logf("WARNING: no ACK for secure command 0x%08x", cmdID)
	}
	out, err := d.secureRegRead(regSecure, 512)
	if err != nil {
		return nil, err
	}
	var respKey []byte
	if decryptResp {
		respKey = d.sessionKey
	}
	processSecureResponse(out, respKey)
	return out, nil
}
