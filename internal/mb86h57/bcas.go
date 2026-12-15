// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"encoding/binary"
	"fmt"
	"time"
)

// B-CAS リーダはレジスタ窓経由で APDU を中継する。コマンドは
// セッション鍵で AES-CBC 暗号化して 0x8219C へ書き、応答は
// 0x822AE から読んで復号する。状態は 0x822AC の上位ニブル
// （2=処理中、3=応答あり）。
//
// 放送の MULTI2 解除は機器内部でカードと直接行われるため、
// ホスト側は ECM を扱わない。ホストが要るのは初期化（INT/IDI）と
// retainSecureEP による Contents Key の取得だけ。
const (
	regBCASCmd   = 0x8219C
	regBCASState = 0x822AC
	regBCASResp  = 0x822AE
)

// CardInfo は INT 応答から読んだカード情報。
type CardInfo struct {
	SystemKey []byte
	CBCInit   []byte
	CardID    uint64
}

// ReadBCASState は BCAS_STATE レジスタ（2 バイト）をそのまま返す。診断用。
func (d *Device) ReadBCASState() ([]byte, error) {
	return d.RegRead(regBCASState, 2)
}

func (d *Device) bcasState() (nibble byte, length int, err error) {
	st, err := d.RegRead(regBCASState, 2)
	if err != nil {
		return 0, 0, err
	}
	return (st[0] >> 4) & 0x0F, (int(st[0]&0x0F) << 8) | int(st[1]), nil
}

// bcasPollReady は応答用意（ニブル 3）を待つ。
func (d *Device) bcasPollReady(tries int) bool {
	for i := 0; i < tries; i++ {
		nibble, _, err := d.bcasState()
		if err != nil {
			return false
		}
		if nibble == 3 {
			return true
		}
		if nibble != 2 {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// SendBCASCommand は APDU を暗号化してカードへ送る。
// 並び替えの手順は wanimochi-tv の BCASManager の写し。
func (d *Device) SendBCASCommand(apdu []byte) error {
	if d.sessionKey == nil {
		return fmt.Errorf("セッション鍵がない（Authenticate が先）")
	}
	// 入れ物は ECM など長い APDU でも手順の添字が収まるよう広めに取る。
	buf := make([]byte, 0x220)
	buf[0], buf[1], buf[2], buf[3] = 0xFF, 0x00, 0xFF, 0x00
	for i := 0; i < len(apdu); i += 2 {
		if i+1 < len(apdu) {
			buf[4+i] = apdu[i+1]
			buf[4+i+1] = apdu[i]
		} else {
			buf[4+i] = 0x00
			buf[4+i+1] = apdu[i]
		}
	}
	totalLen := len(apdu) + 4
	if totalLen&1 != 0 {
		totalLen++
	}
	encLen := (totalLen + 15) &^ 15
	temp := make([]byte, 0x220)
	for i := 0; i < encLen; i++ {
		temp[i*2] = buf[i*2+1]
		temp[i*2+1] = buf[i*2]
	}
	copy(temp, aesCBC(d.sessionKey, temp[:encLen], true))
	for i := 0; i < 0x88; i++ {
		buf[i*2] = temp[i*2+1]
		buf[i*2+1] = temp[i*2]
	}
	swap16(buf, encLen*2)
	if err := d.secureRegWrite(regBCASCmd, buf[:encLen]); err != nil {
		return err
	}
	cmdSize := (len(apdu) + 4 + 1) &^ 1
	return d.APICmd([6]byte{0x00, 0x00, 0x0A, 0x10, byte(cmdSize >> 8), byte(cmdSize)})
}

// GetBCASResponse はカード応答を復号して返す。
func (d *Device) GetBCASResponse() ([]byte, error) {
	if !d.bcasPollReady(30) {
		return nil, fmt.Errorf("B-CAS 応答が来ない（状態ニブル != 3）")
	}
	_, respLen, err := d.bcasState()
	if err != nil {
		return nil, err
	}
	if respLen <= 0 || respLen > 512 {
		respLen = 256
	}
	if respLen < 16 {
		respLen = 16
	}
	encLen := (respLen + 15) &^ 15
	raw, err := d.secureRegRead(regBCASResp, encLen)
	if err != nil {
		return nil, err
	}
	plain := aesCBC(d.sessionKey, raw, false)
	if len(plain) >= 4 && plain[0] == 0xFF && plain[1] == 0x00 && plain[2] == 0xFF && plain[3] == 0x00 {
		return plain[4:], nil
	}
	return plain, nil
}

// RetainSecureEP は retainSecureEP を受信中に呼び直すための
// 公開ラッパ。診断用（成功すると Contents Key が新しいものに
// なるため、進行中の復号は合わなくなる）。
func (d *Device) RetainSecureEP() error {
	return d.retainSecureEP()
}

// send0402 はセキュアコマンド 0x04020200 を送る。
// パラメータなしで、公式フローでは retainSecureEP の前後や
// B-CAS 中継コマンドの前に現れる（応答は paramCount 4、
// 16 バイトのトークン）。cmdId に 0x400 ビットは無いが、
// 応答領域は 0x02010200 と同様に暗号化されている前提で
// 復号する（status と paramCount は平文領域なので影響
// しない）。
func (d *Device) send0402() {
	out, err := d.sendSecureCommandMode(0x04020200, buildSecureCmd(0x04020200, 0, nil), false, true)
	if err != nil {
		d.logf("04020200 送信失敗: %v", err)
		return
	}
	_, status, paramCount := decodeSecureResponse(out)
	d.logf("04020200: status 0x%08x, paramCount %d", status, paramCount)
}

// retainSecureEP は Contents Key を取得して Device に持たせる。
func (d *Device) retainSecureEP() error {
	params := make([]byte, 12)
	params[3] = 0x03
	out, err := d.sendSecureCommand(0x07010600, buildSecureCmd(0x07010600, 3, params))
	if err != nil {
		return err
	}
	if len(out) < 32 {
		return fmt.Errorf("retainSecureEP の応答が短い")
	}
	d.contentsKey = append([]byte(nil), out[16:32]...)
	d.logf("Contents Key: %x", d.contentsKey)
	return nil
}

// InitBCAS はリーダのリセット・カード初期化・INT/IDI・
// retainSecureEP までを行い、カード情報を返す。
func (d *Device) InitBCAS() (*CardInfo, error) {
	if err := d.APICmd([6]byte{0x00, 0x00, 0x0A, 0x00, 0x00, 0x01}); err != nil {
		return nil, err
	}
	d.GetAck(2000)
	if err := d.APICmd([6]byte{0x00, 0x00, 0x0A, 0x01, 0x00, 0x01}); err != nil {
		return nil, err
	}
	d.GetAck(2000)
	ready := false
	for i := 0; i < 20; i++ {
		nibble, _, err := d.bcasState()
		if err != nil {
			return nil, err
		}
		if nibble == 3 {
			ready = true
			break
		}
		if nibble != 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		return nil, fmt.Errorf("B-CAS カードが READY にならない（カードの挿入を確認）")
	}
	d.logf("B-CAS card READY")

	if err := d.SendBCASCommand([]byte{0x90, 0x30, 0x00, 0x00, 0x00}); err != nil {
		return nil, err
	}
	d.GetAck(3000)
	time.Sleep(50 * time.Millisecond)
	resp, err := d.GetBCASResponse()
	if err != nil {
		return nil, fmt.Errorf("INT 応答: %w", err)
	}
	info := &CardInfo{}
	if len(resp) >= 58 {
		info.SystemKey = append([]byte(nil), resp[10:42]...)
		info.CBCInit = append([]byte(nil), resp[42:50]...)
		info.CardID = binary.BigEndian.Uint64(resp[50:58])
	}
	d.logf("INT response: %d bytes, card ID %d", len(resp), info.CardID)

	if err := d.SendBCASCommand([]byte{0x90, 0x32, 0x00, 0x00, 0x00}); err != nil {
		return nil, err
	}
	d.GetAck(3000)
	time.Sleep(50 * time.Millisecond)
	if _, err := d.GetBCASResponse(); err != nil {
		d.logf("IDI response: %v", err)
	}

	// 公式フローでは retainSecureEP の前後にセキュア
	// コマンド 0x04020200 を挟む（scan / rec2 両キャプチャ
	// で確認）。従来は挟んでおらず、終了時の解放 (3, 2) が
	// 公式では status 0 のところ status 2 になっていた。
	// 停止遷移の前提になっている可能性を検証するため再現
	// する（失敗しても初期化は続行する）。
	d.send0402()
	if err := d.retainSecureEP(); err != nil {
		return nil, err
	}
	d.send0402()
	return info, nil
}
