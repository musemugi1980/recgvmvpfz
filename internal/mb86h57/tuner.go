// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"fmt"
	"time"
)

// MJ111（Sony のチューナーモジュール）への I2C は、ベンダ
// リクエスト 0xBD のプロキシで届ける。wIndex は 0x1800 固定で、
// 各転送のあと wValue 0x000F の読みで完了を確認する（失敗は無視）。
// テーブル類は wanimochi-tv の TunerController の写しで、
// FZ-LO 実機で ch27 ロックを確認済み。

const (
	regGPIOCnt = 0x90014
	regGPIOOut = 0x90018
)

var TBL_SW_RESET = [][]byte{
	{0x03, 0x80},
	{0x09, 0x10},
	{0x11, 0x26},
	{0x14, 0x40},
	{0x16, 0x00},
	{0x30, 0x00},
	{0x32, 0x79},
	{0x38, 0x00},
	{0x39, 0x94},
	{0x71, 0x00},
	{0x75, 0x28},
	{0x77, 0x01},
	{0x03, 0x80},
	{0x25, 0x00},
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_DEMOD_INIT = [][]byte{
	{0x03, 0x80},
	{0x09, 0x10},
	{0x11, 0x26},
	{0x14, 0x40},
	{0x16, 0x00},
	{0x30, 0x00},
	{0x32, 0x79},
	{0x38, 0x00},
	{0x39, 0x94},
	{0x71, 0x00},
	{0x75, 0x28},
	{0x77, 0x01},
	{0x03, 0x80},
	{0x25, 0x00},
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_TUNER_INIT = [][]byte{
	{0x03, 0x80},
	{0x25, 0x00},
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_DEMOD_WAKEUP = [][]byte{
	{0x03, 0x80},
	{0x25, 0x00},
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_TUNER_WAKEUP = [][]byte{
	{0x25, 0x00},
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_AGC_STOP = [][]byte{
	{0x25, 0x00},
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_SEQ_STOP = [][]byte{
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_BANDWIDTH = [][]byte{
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_DEFAULT1 = [][]byte{
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_SEQ_START = [][]byte{
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_SYNC_SEQ_START = [][]byte{
	{0x01, 0x40},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_AGC_START = [][]byte{
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var TBL_TS_ENABLE = [][]byte{
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x00},
	{0x01},
	{0x02},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x05, 0x00, 0x00, 0x02},
}

var signalTable = [100]int{
	22, 23, 24, 25, 26, 27, 28, 29, 31, 32,
	33, 35, 36, 38, 40, 42, 44, 46, 48, 50,
	53, 56, 59, 62, 65, 69, 72, 77, 81, 86,
	91, 97, 103, 109, 116, 124, 132, 142, 152, 163,
	175, 188, 203, 219, 237, 257, 280, 305, 333, 364,
	400, 440, 486, 539, 599, 668, 748, 840, 949, 1076,
	1226, 1404, 1616, 1871, 2179, 2553, 3010, 3572, 4268, 5133,
	6215, 7574, 9288, 11456, 14205, 17697, 22134, 27774, 34938, 44027,
	55546, 70126, 88557, 111834, 141220, 178318, 225192, 284517, 359803, 455723,
	578602, 737185, 943867, 1216799, 1583680, 2089200, 2811329, 3903296, 5735416, 9778432,
}

func (d *Device) i2cStatus() {
	buf := make([]byte, 2)
	_, _ = d.t.Control(0xC0, reqI2C, 0x000F, i2cIndex, buf, 2000)
}

// I2CWrite は MJ111 へ 1 まとまりの書き込みを送る。
func (d *Device) I2CWrite(data []byte) error {
	_, err := d.t.Control(0x40, reqI2C, 0x0000, i2cIndex, data, 2000)
	d.i2cStatus()
	return err
}

// I2CRead は MJ111 のレジスタ reg から length バイト読む。
func (d *Device) I2CRead(reg byte, length int) ([]byte, error) {
	if _, err := d.t.Control(0x40, reqI2C, 0x0000, i2cIndex, []byte{reg}, 2000); err != nil {
		return nil, err
	}
	d.i2cStatus()
	data := make([]byte, length)
	n, err := d.t.Control(0xC0, reqI2C, 0x0000, i2cIndex, data, 2000)
	d.i2cStatus()
	if err != nil {
		return nil, err
	}
	return data[:n], nil
}

func (d *Device) writeTable(entries [][]byte) error {
	for _, e := range entries {
		if err := d.I2CWrite(e); err != nil {
			return err
		}
	}
	return nil
}

// SetGPIO はチューナー電源まわりの GPIO を初期化する。
func (d *Device) SetGPIO() error {
	if err := d.RegWrite(regGPIOCnt, []byte{0x02, 0xF4}); err != nil {
		return err
	}
	return d.RegWrite(regGPIOOut, []byte{0x03, 0xFF})
}

// InitTuner は MJ111 を初期化し、復調レジスタ 0x03 の照合値を返す。
func (d *Device) InitTuner() (byte, error) {
	if err := d.writeTable(TBL_SW_RESET); err != nil {
		return 0, err
	}
	time.Sleep(50 * time.Millisecond)
	if err := d.writeTable(TBL_DEMOD_INIT); err != nil {
		return 0, err
	}
	r, err := d.I2CRead(0x03, 1)
	if err != nil {
		return 0, err
	}
	if err := d.writeTable(TBL_TUNER_INIT); err != nil {
		return r[0], err
	}
	return r[0], nil
}

// checkLock はロック状態を返す（0=ロック、1=未ロック、2=判定中）。
func (d *Device) checkLock() (int, error) {
	r80, err := d.I2CRead(0x80, 1)
	if err != nil {
		return 2, err
	}
	rb0, err := d.I2CRead(0xB0, 1)
	if err != nil {
		return 2, err
	}
	r96, err := d.I2CRead(0x96, 1)
	if err != nil {
		return 2, err
	}
	if r80[0]&0x28 != 0 {
		if r80[0]&0x80 != 0 {
			return 0, nil
		}
		return 1, nil
	}
	if rb0[0]&0x0F > 7 {
		if r96[0]&0xE0 != 0 {
			return 0, nil
		}
		return 1, nil
	}
	return 2, nil
}

// SignalStrength は信号強度を 0..100 で返す。
func (d *Device) SignalStrength() (int, error) {
	var raw int
	for _, reg := range []byte{0x8B, 0x8C, 0x8D} {
		b, err := d.I2CRead(reg, 1)
		if err != nil {
			return 0, err
		}
		raw = raw<<8 | int(b[0])
	}
	if raw == 0 {
		return 0, nil
	}
	for t := 0; t < 100; t++ {
		if raw < signalTable[t] {
			return 100 - t, nil
		}
	}
	return 0, nil
}

// PLLDivider は物理チャンネルから PLL 分周値を出す。
func PLLDivider(channel int) (freqKHz, divider int) {
	freqKHz = channel*6000 + 395143
	divider = (freqKHz*64 + 500) / 1000
	return freqKHz, divider
}

// Tune は物理チャンネルへ選局する。戻り値はロック成否と信号強度。
func (d *Device) Tune(channel int) (bool, int, error) {
	freqKHz, divider := PLLDivider(channel)
	d.logf("tuning ch%d -> %d kHz, PLL divider 0x%04x", channel, freqKHz, divider)
	steps := []struct {
		name string
		fn   func() error
	}{
		{"demod wakeup", func() error { return d.writeTable(TBL_DEMOD_WAKEUP) }},
		{"tuner wakeup", func() error { return d.writeTable(TBL_TUNER_WAKEUP) }},
	}
	for _, s := range steps {
		if err := s.fn(); err != nil {
			return false, 0, fmt.Errorf("%s: %w", s.name, err)
		}
	}
	_ = d.APICmd([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x00}) // ストリーム停止
	_ = d.GetAck(500)
	tables := []struct {
		name string
		tbl  [][]byte
	}{
		{"AGC stop", TBL_AGC_STOP}, {"seq stop", TBL_SEQ_STOP}, {"bandwidth", TBL_BANDWIDTH},
	}
	for _, s := range tables {
		if err := d.writeTable(s.tbl); err != nil {
			return false, 0, fmt.Errorf("%s: %w", s.name, err)
		}
	}
	if err := d.I2CWrite([]byte{0xFE, 0xC0, 0x0D, byte(divider), 0x0E, byte(divider >> 8)}); err != nil {
		return false, 0, err
	}
	if err := d.writeTable(TBL_DEFAULT1); err != nil {
		return false, 0, err
	}
	threshold := byte(0x01)
	if freqKHz >= 333000 {
		threshold = 0x41
	}
	if err := d.I2CWrite([]byte{0xFE, 0xC0, 0x80, threshold}); err != nil {
		return false, 0, err
	}
	if err := d.writeTable(TBL_SEQ_START); err != nil {
		return false, 0, err
	}
	if err := d.writeTable(TBL_SYNC_SEQ_START); err != nil {
		return false, 0, err
	}
	if err := d.writeTable(TBL_AGC_START); err != nil {
		return false, 0, err
	}
	locked := false
	for i := 0; i < 20; i++ {
		time.Sleep(100 * time.Millisecond)
		st, err := d.checkLock()
		if err != nil {
			return false, 0, err
		}
		if st == 0 {
			d.logf("LOCKED after %d ms", (i+1)*100)
			locked = true
			break
		}
	}
	strength, err := d.SignalStrength()
	if err != nil {
		return locked, 0, err
	}
	d.logf("signal strength: %d/100", strength)
	if err := d.writeTable(TBL_TS_ENABLE); err != nil {
		return locked, strength, err
	}
	return locked, strength, nil
}
