// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// 純正 Windows スタックの定常状態を再現するための診断用コード。
// mAgicTV の USB キャプチャ（番組スキャン / 録画 2 本、2026-12-13）
// から起こした。約 61 秒でファーム CPU がハングする現象について、
// 純正の定常動作のうち何が効いているかを切り分けるために使う。
//
// 純正の定常状態は 3 要素ある:
//   (a) START 直後の PID フィルタ登録（レジスタ 0x81000 へ
//       6 バイト書き込み + API [05,01,00,00] のキック、ch27 で 42 件）
//   (b) 約 58ms 周期のポーリング（STATE_CHANGE の受信、IRQ と
//       状態レジスタ群の読み、IRQ ビット 0x0020 の単独クリア）
//   (c) 約 31.4 秒ごとのセキュアコマンド（cmdId 0x02020400）

const (
	regPIDFilter = 0x81000
	regStat901B0 = 0x901b0
	regStat90198 = 0x90198
	regStat82002 = 0x82002
	regCtr82010  = 0x82010
)

// pidFilterCh27 は ch27 録画時の 0x81000 書き込み 42 件を、
// キャプチャ（fz_mtv_rec_1）に現れた順・バイト列のまま写したもの。
// 先頭 1 件はヘッダ的な書き込みで、続いて CAT (0x001) / NIT (0x010) /
// SDT (0x011) / EIT (0x012) などの PSI と番組の PID が並ぶ。
var pidFilterCh27 = []string{
	"020081f00400", "050080010000", "060080100000", "0780a0110000",
	"0880a0120000", "0980a0140000", "0a0080230000", "0b0080240000",
	"0c0080290000", "0d80a3f00000", "0e80bfc80000", "0f009cf00000",
	"1080a0260000", "5100c0270000", "1280a0280000", "130080130000",
	"140080170000", "1580a0200000", "1680a0210000", "1780a0220000",
	"180080250000", "1900802f0000", "1a0085ff0000", "1b0085810000",
	"1c80a5830000", "1d0085870000", "1e0085800000", "1f00858b0000",
	"03a0a1ff0000", "00a0a1000000", "01a0a1100000", "202089010000",
	"210081300000", "22a0a1110000", "2380a1380000", "242081400000",
	"252081600000", "26a0a1610000", "272081620000", "282081700000",
	"29a0a1710000", "2aa0a1720000",
}

// RegisterPIDFilter は純正の定常状態 (a): START 直後に PID
// フィルタを登録する。各書き込みの直後に API [05,01,00,00] を
// 送り、ACK を読む。対象は ch27 の登録列（キャプチャ由来）。
func (d *Device) RegisterPIDFilter() error {
	for i, h := range pidFilterCh27 {
		b, err := hex.DecodeString(h)
		if err != nil {
			return fmt.Errorf("PID フィルタ表 %d 件目が壊れている: %w", i, err)
		}
		if err := d.RegWrite(regPIDFilter, b); err != nil {
			return fmt.Errorf("PID フィルタ登録 %d 件目: %w", i, err)
		}
		if err := d.APICmd([6]byte{0x00, 0x00, 0x05, 0x01, 0x00, 0x00}); err != nil {
			return fmt.Errorf("PID フィルタ キック %d 件目: %w", i, err)
		}
		if ack := d.GetAck(500); len(ack) == 0 {
			d.logf("PID フィルタ %d 件目: ACK なし", i)
		}
	}
	return nil
}

// PollStatus は純正の定常状態 (b) の 1 サイクル分:
// 溜まっている割り込みメッセージを受け、IRQ と状態レジスタ群
// （0x901b0 / 0x90198 / 0x82002 / 0x82010）を読み、読めた IRQ
// ビットをそのまま書き戻してクリアする（公式キャプチャでは
// 読み値とクリア値が常時一致する。0x0020 だけ消すと 0x0604 が
// ラッチしたまま残り、STATE が受信中を表す 0x0002 へ進まない）。
// 戻り値は IRQ 値と 0x82010 のカウンタ値（経過表示用）。
func (d *Device) PollStatus() (uint16, uint32, error) {
	_ = d.GetAck(2)
	irq, err := d.ReadIRQStatus()
	if err != nil {
		return 0, 0, err
	}
	for _, reg := range []uint32{regStat901B0, regStat90198, regStat82002} {
		if _, err := d.RegRead(reg, 4); err != nil {
			return irq, 0, err
		}
	}
	b, err := d.RegRead(regCtr82010, 4)
	if err != nil {
		return irq, 0, err
	}
	var ctr uint32
	if len(b) >= 4 {
		ctr = binary.LittleEndian.Uint32(b)
	}
	if irq != 0 {
		if err := d.RegWrite(regIRQStatus, []byte{byte(irq >> 8), byte(irq)}); err != nil {
			return irq, ctr, err
		}
	}
	// 公式アプリはポーリング周期ごとに第 2 バンク
	// (0x901b0) へ 0x0004 を書く（キャプチャで確認）。
	// 読み値は常に 0 で、ビット 2 のクリアストローブと
	// みられる。
	_ = d.RegWrite(regStat901B0, []byte{0x00, 0x04})
	return irq, ctr, nil
}

// 純正の定常状態 (c): 約 31.4 秒ごとのセキュアコマンド「対」。
// cmdId 0x02010200（paramCount 0）でチャレンジを受け取り、
// その応答から導出した 20 バイトを cmdId 0x02020400
// （paramCount 5）のパラメータにして返す。導出方法は公式
// カーネルドライバ gvmvpfz.sys の静的解析で特定し、実キャプ
// チャ 15 周期分で検証済み（2026-12-15）:
//
//	params = SHA1(平文ブロック[16:48] || magicNumber ||
//	              uint32be(pairCounter))
//
// 平文ブロックは cmd1 応答の暗号化領域をセッション鍵で復号
// したもの。[16:48] は wireDword デコードもバイトスワップも
// せずバイト列のまま使う。pairCounter は認証成功で 1、ペア
// 成功ごとに +1（0xFFFFFFFF の次は 1）。
const (
	periodicSecureCmdID1 = 0x02010200
	periodicSecureCmdID2 = 0x02020400
)

// periodicParams は cmd1 の応答（processSecureResponse 適用
// 済みのブロック）から cmd2 のパラメータを導出する。
func periodicParams(processedResp []byte, counter uint32) []byte {
	var ctr [4]byte
	binary.BigEndian.PutUint32(ctr[:], counter)
	h := sha1.New()
	h.Write(processedResp[16:48])
	h.Write(magicNumber)
	h.Write(ctr[:])
	return h.Sum(nil)
}

// PeriodicSecure は純正の周期セキュアコマンド対
// （0x02010200 → 0x02020400）を 1 組送る。戻り値は、送った
// パラメータと、両コマンドの応答 status。両方 status 0 の
// ときだけ pairCounter を進める。
func (d *Device) PeriodicSecure() ([]byte, uint32, uint32, error) {
	resp1, err := d.sendSecureCommandMode(periodicSecureCmdID1,
		buildSecureCmd(periodicSecureCmdID1, 0, nil), false, true)
	if err != nil {
		return nil, 0, 0, err
	}
	_, status1, _ := decodeSecureResponse(resp1)
	params := periodicParams(resp1, d.pairCounter)
	resp2, err := d.sendSecureCommand(periodicSecureCmdID2,
		buildSecureCmd(periodicSecureCmdID2, 5, params))
	if err != nil {
		return params, status1, 0, err
	}
	_, status2, _ := decodeSecureResponse(resp2)
	if status1 == 0 && status2 == 0 {
		d.pairCounter++
		if d.pairCounter == 0 {
			d.pairCounter = 1
		}
	}
	return params, status1, status2, nil
}
