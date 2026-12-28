// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

// Package mb86h57 は Fujitsu MB86H57A（I-O DATA GV-MVP/FZ・FZ-LO の
// メイン SoC）の純正ファームウェア向けプロトコルを実装する。
//
// 手順は sh1ma/wanimochi-tv（GV-M2TV 用、macOS）が公開した純正
// プロトコルを FZ-LO 実機で検証しながら写したもの:
//   - ベンダリクエスト 0xBC: レジスタ読み書き
//   - ベンダリクエスト 0xB8: API コマンド（6 バイト、連番付き）
//   - ベンダリクエスト 0xBD: MJ111 への I2C プロキシ
//   - レジスタ窓 0x83000: セキュアコマンド（認証・鍵取得）
//   - EP2 (bulk OUT): ファームウェア投入、EP1 (bulk IN): TS、
//     EP3 (interrupt IN): ACK
package mb86h57

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/musemugi1980/reccommon/usbdev"
)

// ベンダリクエストとレジスタ。
const (
	reqRegRW  = 0xBC
	reqAPICmd = 0xB8
	reqI2C    = 0xBD

	regState      = 0x82008
	regIRQStatus  = 0x90074
	regIRQEnable  = 0x90078
	regIRQ2Enable = 0x901b4
	regBootTrig   = 0x90070
	regSecure     = 0x83000
	regWindow     = 0x80000

	i2cIndex = 0x1800
)

// Transport は mb86h57 が機器と話すのに必要な転送一式。
// usbfs.Device（Linux）と winusb.Device（Windows）が実装する。
type Transport interface {
	Control(requestType, request byte, value, index uint16, data []byte, timeoutMS uint32) (int, error)
	BulkWrite(endpoint uint8, data []byte, timeoutMS uint32) (int, error)
	InterruptRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error)
	ClearHalt(endpoint uint8) error
}

// Device は開いた FZ/FZ-LO 1 台ぶんの状態。
type Device struct {
	t       Transport
	Profile Profile

	seq         byte
	sessionKey  []byte // Secure Auth で導出した AES 鍵
	contentsKey []byte // retainSecureEP で得た Contents Key

	// pairCounter は周期セキュアコマンド対のカウンタ。
	// 認証成功で 1、ペア成功ごとに +1（公式ドライバと同一）。
	pairCounter uint32

	// secureMu はセキュア窓（0x83000）の利用を直列化する。
	// 周期コマンド対を別 goroutine から送るため、認証や
	// retainSecureEP と窓書き込みが交錯しないようにする。
	secureMu sync.Mutex

	// Logf は途中経過の出力先（nil なら何も出さない）。
	Logf func(format string, args ...any)

	// SkipInterruptSetup は診断用: true なら Authenticate の
	// 冒頭の割り込み一括設定 (interruptSetup) を送らない。
	// 解放済み IDLE からの再認証が CER_START で弾かれる原因が
	// 解放そのものか、一括設定の再送か、を切り分けるために使う。
	SkipInterruptSetup bool

	// ShutdownVariant は診断用: Shutdown の解放列を変える。
	// "" なら公式の録画パスどおり (停止前に (3, 2)、IDLE 後に
	// (3, 1) と (9, 0))。公式のスキャンパスは IDLE 後に解放を
	// 1 回だけ送り、セッションは破壊されない (2026-12-17 実機
	// キャプチャ)。その 1 回の (kind, index) は未復号のため、
	// 候補を切り替えられるようにしてある:
	//   "scan9"  解放は IDLE 後に (9, 0) のみ
	//   "scan32" 解放は IDLE 後に (3, 2) のみ
	//   "none"   解放を送らない
	ShutdownVariant string
}

func (d *Device) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

// New は Transport と Profile から Device を作る。
// エンドポイントは Profile の既定値を使う。実機の記述子で
// 上書きしたいときは ApplyEndpoints を呼ぶ。
func New(t Transport, p Profile) *Device {
	return &Device{t: t, Profile: p}
}

// ApplyEndpoints は実機の記述子から読んだエンドポイントで既定値を
// 上書きする。バルク OUT の最初、バルク IN の最初、割り込み IN の
// 最初をそれぞれファームウェア投入・TS・ACK とみなす。
func (d *Device) ApplyEndpoints(eps []usbdev.Endpoint) {
	var out, ts, intr *usbdev.Endpoint
	for i := range eps {
		ep := &eps[i]
		switch {
		case ep.Address&0x80 == 0 && !ep.Interrupt && out == nil:
			out = ep
		case ep.Address&0x80 != 0 && !ep.Interrupt && ts == nil:
			ts = ep
		case ep.Address&0x80 != 0 && ep.Interrupt && intr == nil:
			intr = ep
		}
	}
	if out != nil {
		d.Profile.EPOut = out.Address
	}
	if ts != nil {
		d.Profile.EPTS = ts.Address
	}
	if intr != nil {
		d.Profile.EPInt = intr.Address
	}
}

// RegRead はベンダリクエスト 0xBC でレジスタを読む。
func (d *Device) RegRead(reg uint32, length int) ([]byte, error) {
	data := make([]byte, length)
	n, err := d.t.Control(0xC0, reqRegRW, uint16((reg>>8)&0xF00), uint16(reg&0xFFFF), data, 2000)
	if err != nil {
		return nil, fmt.Errorf("レジスタ 0x%x 読み: %w", reg, err)
	}
	return data[:n], nil
}

// RegWrite はベンダリクエスト 0xBC でレジスタへ書く。
func (d *Device) RegWrite(reg uint32, data []byte) error {
	_, err := d.t.Control(0x40, reqRegRW, uint16((reg>>8)&0xF00), uint16(reg&0xFFFF), data, 2000)
	if err != nil {
		return fmt.Errorf("レジスタ 0x%x 書き: %w", reg, err)
	}
	return nil
}

// ReadState は REG_STATE（0x82008）を big-endian の 16 ビットで返す。
func (d *Device) ReadState() (uint16, error) {
	b, err := d.RegRead(regState, 2)
	if err != nil {
		return 0, err
	}
	if len(b) < 2 {
		return 0, errors.New("STATE の読みが短い")
	}
	return uint16(b[0])<<8 | uint16(b[1]), nil
}

// ClearAllInterrupts は IRQ_STATUS に全クリアマスク（07 FC）を
// 書く。wanimochi-tv が状態遷移のたびに行う操作。診断用。
func (d *Device) ClearAllInterrupts() error {
	return d.RegWrite(regIRQStatus, []byte{0x07, 0xFC})
}

// SendStartNoAck は START コマンドだけを送る（ACK は読まない）。
// 受信中の割り込み読みは usbfs の URB 回収が競合するため、
// keep-alive 候補の検証はこの形で行う。診断用。
func (d *Device) SendStartNoAck() error {
	return d.APICmd([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x02})
}

// ReadIRQStatus は IRQ_STATUS レジスタ（2 バイト）を返す。診断用。
func (d *Device) ReadIRQStatus() (uint16, error) {
	b, err := d.RegRead(regIRQStatus, 2)
	if err != nil {
		return 0, err
	}
	if len(b) < 2 {
		return 0, errors.New("IRQ_STATUS の読みが短い")
	}
	return uint16(b[0])<<8 | uint16(b[1]), nil
}

// ChipWindow は 0x80000 窓の先頭（"MB8AC018" のはず）を読む。
func (d *Device) ChipWindow() (string, error) {
	b, err := d.RegRead(regWindow, 8)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// APICmd は 0xB8 の API コマンド（6 バイト）を送る。cmd[1] は連番で
// 上書きされる（0..0x3E を循環）。
func (d *Device) APICmd(cmd [6]byte) error {
	cmd[1] = d.seq
	if d.seq+1 >= 0x3F {
		d.seq = 0
	} else {
		d.seq++
	}
	_, err := d.t.Control(0x40, reqAPICmd, 0, 0, cmd[:], 2000)
	if err != nil {
		return fmt.Errorf("API コマンド %x: %w", cmd, err)
	}
	return nil
}

// GetAck は EP3 の割り込みメッセージを 1 つ読む。来なければ nil。
func (d *Device) GetAck(timeoutMS uint32) []byte {
	msg, err := d.t.InterruptRead(d.Profile.EPInt, 64, timeoutMS)
	if err != nil {
		return nil
	}
	return msg
}

// waitStateChange は 0x20（STATE_CHANGE）の割り込みが来るまで ACK を読む。
func (d *Device) waitStateChange(tries int, timeoutMS uint32) bool {
	for i := 0; i < tries; i++ {
		msg := d.GetAck(timeoutMS)
		if len(msg) > 0 && msg[0] == 0x20 {
			return true
		}
	}
	return false
}

// Boot は STATE が 0x0000 の機器へ idle ファームウェアを投入して
// Secure 状態（0x0010）へ進める。すでに投入済みなら何もしない。
// 戻り値は現在の STATE。
func (d *Device) Boot(idleFW []byte) (uint16, error) {
	st, err := d.ReadState()
	if err != nil {
		return 0, err
	}
	d.logf("STATE before: 0x%04x", st)
	if st != 0x0000 {
		return st, nil
	}
	// IRQ の ready ビットが立つまで待って消す。
	for i := 0; i < 100; i++ {
		b, err := d.RegRead(regIRQStatus, 2)
		if err != nil {
			return 0, err
		}
		if len(b) >= 2 && b[1]&0x04 != 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := d.RegWrite(regIRQStatus, []byte{0x00, 0x04}); err != nil {
		return 0, err
	}
	_ = d.t.ClearHalt(d.Profile.EPOut)
	sent := 0
	for sent < len(idleFW) {
		n, err := d.t.BulkWrite(d.Profile.EPOut, idleFW[sent:], 5000)
		sent += n
		if err != nil {
			return 0, fmt.Errorf("ファームウェア投入: %w", err)
		}
	}
	d.logf("uploaded %d bytes", sent)
	if err := d.RegWrite(regBootTrig, []byte{0x00, 0x04}); err != nil {
		return 0, err
	}
	time.Sleep(time.Second)
	st, err = d.ReadState()
	if err != nil {
		return 0, err
	}
	d.logf("STATE after boot: 0x%04x", st)
	return st, nil
}

// GoIdle は IDLE コマンドを送り、STATE が 0x0011 になるのを待つ。
func (d *Device) GoIdle() (uint16, error) {
	if err := d.APICmd([6]byte{0x00, 0x00, 0x01, 0x00, 0x00, 0x00}); err != nil {
		return 0, err
	}
	if d.waitStateChange(30, 500) {
		d.logf("STATE_CHANGE received")
	}
	if err := d.RegWrite(regIRQStatus, []byte{0x00, 0x04}); err != nil {
		return 0, err
	}
	time.Sleep(200 * time.Millisecond)
	var st uint16
	for i := 0; i < 5; i++ {
		var err error
		st, err = d.ReadState()
		if err != nil {
			return 0, err
		}
		d.logf("STATE poll %d: 0x%04x", i, st)
		if st == 0x0011 {
			return st, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return st, fmt.Errorf("IDLE にならない (state 0x%04x)", st)
}

// ReturnToIdle は TRC 状態（0x0001）から IDLE（0x0011）へ戻す。
// wanimochi-tv のチャンネル変更手順の 2 段階停止（サブ 0x04 で
// TRC を止め、サブ 0x01 で IDLE へ遷移させる）の写し。
// 前のプロセスが record のまま終わった機器を再利用するために使う。
func (d *Device) ReturnToIdle() (uint16, error) {
	if err := d.APICmd([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x04}); err != nil {
		return 0, err
	}
	d.waitStateChange(5, 2000)
	if err := d.APICmd([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x01}); err != nil {
		return 0, err
	}
	d.waitStateChange(5, 2000)
	time.Sleep(500 * time.Millisecond)
	var st uint16
	for i := 0; i < 10; i++ {
		var err error
		st, err = d.ReadState()
		if err != nil {
			return 0, err
		}
		if st == 0x0011 {
			return st, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return st, fmt.Errorf("IDLE に戻らない (state 0x%04x)", st)
}

// StopStream はストリーム停止コマンド（0x05 のサブ 0x00）を送る。
func (d *Device) StopStream() {
	_ = d.APICmd([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x00})
	_ = d.GetAck(500)
}

// ReleaseSecure はセキュアコマンド 0x07030400 で、確保した
// リソースを解放する。引数は (種別, 番号) の 2 ワードで、
// パラメータは retainSecureEP と同じビッグエンディアン並び。
// 公式ソフトの終了処理（実キャプチャ rec2 の解析）で使われる:
//   - ストリーム停止前: (3, 2)
//   - IDLE 遷移後:      (3, 1) と (9, 0)
//
// 応答の status を返す。
func (d *Device) ReleaseSecure(kind, index uint32) (uint32, error) {
	params := make([]byte, 8)
	binary.BigEndian.PutUint32(params[0:4], kind)
	binary.BigEndian.PutUint32(params[4:8], index)
	out, err := d.sendSecureCommand(0x07030400, buildSecureCmd(0x07030400, 2, params))
	if err != nil {
		return 0, err
	}
	_, status, _ := decodeSecureResponse(out)
	return status, nil
}

func (d *Device) releaseLog(kind, index uint32) {
	status, err := d.ReleaseSecure(kind, index)
	if err != nil {
		d.logf("shutdown: release (%d, %d) 失敗: %v", kind, index, err)
		return
	}
	d.logf("shutdown: release (%d, %d) status 0x%08x", kind, index, status)
}

// interruptSetup は公式ドライバ (gvmvpfz.sys の割り込み
// 設定関数) がセッション開始時に行う割り込みコントローラ
// の初期設定を再現する:
//
//   - 滞留 EP3 メッセージを 1 件読み捨て、API コマンド
//     [00,00,03,00,00,00] を送って ACK を確認する
//   - 0x90078 ← 0x0000、0x90074 ← 0x0FFC、0x901b4 ← 0、
//     0x901b0 ← 0xF3FE、0x90078 ← 0x0FF4 の順に書く
//   - 0x901b4 のビット 2〜9 を 1 つずつ立てる
//
// recgvmvpfz は従来 0x90078 へ {08 04} を書くだけで、
// 第 2 バンク (0x901b0 / 0x901b4) を一切触っていなかった。
// ストリーム停止の遷移がこのバンクの設定に依存する可能
// 性を検証するための実装。失敗しても認証は続行する。
func (d *Device) interruptSetup() {
	_ = d.GetAck(200)
	if err := d.APICmd([6]byte{0x00, 0x00, 0x03, 0x00, 0x00, 0x00}); err != nil {
		d.logf("interrupt setup: [03] コマンド送信失敗: %v", err)
	} else if ack := d.GetAck(500); ack != nil {
		d.logf("interrupt setup: [03] ACK % x", ack)
	} else {
		d.logf("interrupt setup: [03] ACK なし")
	}
	writes := []struct {
		reg  uint32
		data []byte
	}{
		{regIRQEnable, []byte{0x00, 0x00}},
		{regIRQStatus, []byte{0x0F, 0xFC}},
		{regIRQ2Enable, []byte{0x00, 0x00}},
		{regStat901B0, []byte{0xF3, 0xFE}},
		{regIRQEnable, []byte{0x0F, 0xF4}},
	}
	for _, w := range writes {
		if err := d.RegWrite(w.reg, w.data); err != nil {
			d.logf("interrupt setup: 0x%05x 書き込み失敗: %v", w.reg, err)
		}
	}
	for bit := uint(2); bit <= 9; bit++ {
		v, err := d.RegRead(regIRQ2Enable, 2)
		if err != nil || len(v) < 2 {
			d.logf("interrupt setup: 0x901b4 読み失敗: %v", err)
			return
		}
		cur := uint16(v[0])<<8 | uint16(v[1])
		cur |= 1 << bit
		if err := d.RegWrite(regIRQ2Enable, []byte{byte(cur >> 8), byte(cur)}); err != nil {
			d.logf("interrupt setup: 0x901b4 書き込み失敗: %v", err)
			return
		}
	}
	d.logf("interrupt setup: 完了")
}

// apiStep は API コマンドを 1 つ送り、公式ドライバの停止
// 手順で観測される割り込みの片付けを行う: コマンド直後に
// IRQ_STATUS へ 0x0008 を書き戻してクリアし、STATE が目標値
// へ遷移するのを確認してから 0x0004 をクリアする。
// waitStateChange で EP3 を読むだけでは状態機械が進まな
// かった（実機確認: サブ 0x04 を送っても STATE 0x0002 の
// まま）ため、この書き戻しが遷移の引き金とみられる。
// 結果はログに出すだけで、失敗しても呼び出し側は続行する。
func (d *Device) apiStep(cmd [6]byte, want uint16, name string) {
	if err := d.APICmd(cmd); err != nil {
		d.logf("shutdown: %s 送信失敗: %v", name, err)
		return
	}
	// 公式ドライバの EP3 ポンプは、メッセージに反応して
	// 割り込みビットを書き戻す: ACK (0x10) には 0x0008、
	// STATE_CHANGE (0x20) には 0x0004。キャプチャでは
	// ACK → 0x0008 書き戻し → STATE_CHANGE → 0x0004
	// 書き戻しの順で、状態遷移はこの反応の中で完了する。
	// こちらは v4〜v7 まで「遷移を確認してから 0x0004 を
	// 書き戻す」順序だったため、遷移が書き戻し待ちに
	// なっているとデッドロックする。ACK と STATE_CHANGE
	// の両方が揃うまで EP3 を読みながら反応し続ける。
	ackSeen, changeSeen := false, false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !(ackSeen && changeSeen) {
		msg := d.GetAck(200)
		if msg == nil {
			continue
		}
		switch {
		case len(msg) >= 6 && msg[0] == 0x10 && msg[4] == cmd[2]:
			d.logf("shutdown: %s ACK % x", name, msg)
			ackSeen = true
			_ = d.RegWrite(regIRQStatus, []byte{0x00, 0x08})
		case msg[0] == 0x20:
			changeSeen = true
			_ = d.RegWrite(regIRQStatus, []byte{0x00, 0x04})
		default:
			// 周期コマンド対など他コマンドの ACK。公式の
			// ポンプも割り込みの書き戻し自体は行う。
			_ = d.RegWrite(regIRQStatus, []byte{0x00, 0x08})
		}
	}
	if !ackSeen {
		d.logf("shutdown: %s ACK なし", name)
	}
	if !changeSeen {
		d.logf("shutdown: %s STATE_CHANGE なし", name)
	}
	if st, err := d.ReadState(); err == nil {
		d.logf("shutdown: %s 後の STATE 0x%04x（目標 0x%04x）", name, st, want)
	} else {
		d.logf("shutdown: %s STATE が読めない: %v", name, err)
	}
}

// Shutdown は公式ソフトの終了処理を真似てセッションを閉じる。
// 前提として、呼び出し側は受信ストリームを回したまま呼ぶこと:
// ホストが EP1 を読むのを止めてから停止コマンドを送ると、
// 機器側 DMA が詰まって状態遷移が完了しない（v1〜v8 で実証、
// v9 で解消）。
// TRC 状態（0x0001）なら、まず (3, 2) を解放し、2 段階停止
// （0x05 のサブ 0x04 → 0x01）と IDLE コマンドで 0x0011 へ
// 戻してから、(3, 1) と (9, 0) を解放する。IDLE 状態なら
// 解放だけを行う。公式の中継系コマンド（0x06 ファミリや
// 0x04020200）は中継セッションを開いていないので送らない。
// 終了処理の失敗で呼び出し側の結果は変えない（ログのみ）。
//
// ShutdownVariant が指定された場合は解放列だけを変える
// (停止・IDLE 遷移は公式どおり)。公式スキャンパスの
// 「解放 1 回でセッションを残す」閉じ方の再現実験用。
func (d *Device) Shutdown() {
	if d.ShutdownVariant != "" {
		d.logf("shutdown: variant %q (診断)", d.ShutdownVariant)
	}
	st, err := d.ReadState()
	if err != nil {
		d.logf("shutdown: STATE が読めない: %v", err)
		return
	}
	switch st {
	case 0x0001, 0x0002:
		// 公式の終了処理は受信中 STATE 0x0002 から始まる。
		// こちらは IRQ の未クリアビットが残ると 0x0001 のまま
		// 受信が続くことがあり、その状態で停止ステップを送ると
		// 0x0002 に張り付いて IDLE へ戻れなかった（実機確認）。
		// 先に IRQ を全クリアして状態機械を進めてから止める。
		if st == 0x0001 {
			if err := d.ClearAllInterrupts(); err != nil {
				d.logf("shutdown: IRQ 全クリア失敗: %v", err)
			}
			time.Sleep(200 * time.Millisecond)
			if st2, err := d.ReadState(); err == nil {
				d.logf("shutdown: IRQ 全クリア後の STATE 0x%04x", st2)
			}
		}
		if d.ShutdownVariant == "" {
			d.releaseLog(3, 2)
		}
		d.apiStep([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x04}, 0x0004, "停止 (サブ 0x04)")
		// 公式アプリは停止ステップの後に第 2 バンク
		// (0x901b0) へ 0x0040 を書く（両キャプチャで確認）。
		if err := d.RegWrite(regStat901B0, []byte{0x00, 0x40}); err != nil {
			d.logf("shutdown: 0x901b0 へ 0x0040 書き込み失敗: %v", err)
		}
		// 公式キャプチャ（scan / rec1 / rec2）では最終終了時の
		// 0x04 → 0x01 の間隔が約 2 秒ある。
		time.Sleep(2 * time.Second)
		d.apiStep([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x01}, 0x0001, "停止 (サブ 0x01)")
		d.apiStep([6]byte{0x00, 0x00, 0x01, 0x00, 0x00, 0x00}, 0x0011, "IDLE コマンド")
	case 0x0011:
		// そのまま解放へ進む。
	default:
		d.logf("shutdown: 想定外の STATE 0x%04x なので何もしない", st)
		return
	}
	switch d.ShutdownVariant {
	case "":
		d.releaseLog(3, 1)
		d.releaseLog(9, 0)
	case "scan9":
		d.releaseLog(9, 0)
	case "scan32":
		d.releaseLog(3, 2)
	case "none":
		// 解放を送らない。
	default:
		d.logf("shutdown: 未知の variant %q なので公式どおり解放する", d.ShutdownVariant)
		d.releaseLog(3, 1)
		d.releaseLog(9, 0)
	}
}

// ContentsKey は retainSecureEP で得た Contents Key（未取得なら nil）。
func (d *Device) ContentsKey() []byte { return d.contentsKey }
