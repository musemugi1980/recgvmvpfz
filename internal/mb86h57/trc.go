// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import (
	"bytes"
	"fmt"
	"time"
)

// TRC（トランスコーダ）ファームウェアの投入手順。idle ファーム
// だけでは TS は出ず、選局後にこの手順で trc ファームを有効化
// してはじめて EP1 からストリームが流れる（FZ-LO 実機で確認）。
// パラメータ表は wanimochi-tv の StreamingEngine の写し。

type trcParam struct {
	reg    uint32
	hi, lo byte
}

var trcParams = []trcParam{
	{0x1002, 0x84, 0x04}, {0x1004, 0x01, 0x84}, {0x100a, 0x00, 0x20},
	{0x100c, 0x00, 0x10}, {0x101a, 0xB3, 0x00}, {0x101c, 0x02, 0x0F},
	{0x104c, 0x9F, 0xC8}, {0x1050, 0x80, 0x10}, {0x1052, 0x80, 0x11},
	{0x1054, 0x80, 0x12}, {0x1056, 0x80, 0x14}, {0x1058, 0x80, 0x24},
	{0x105a, 0x80, 0x27}, {0x105c, 0x80, 0x29}, {0x105e, 0x81, 0x00},
	{0x1060, 0x81, 0x10}, {0x1062, 0x81, 0xF0}, {0x1102, 0x00, 0x02},
	{0x1104, 0x61, 0xA8}, {0x1136, 0x01, 0x41}, {0x113a, 0x02, 0x0F},
}

// LoadTRC は trc ファームウェアを投入して有効化する。
// 戻り値は有効化後の STATE（実機では 0x0001）。
func (d *Device) LoadTRC(fw []byte) (uint16, error) {
	if !bytes.HasPrefix(fw, []byte("MB8AC018")) {
		return 0, fmt.Errorf("TRC ファームウェアのマジックが違う")
	}
	for reg := uint32(0x1000); reg < 0x1500; reg += 2 {
		if err := d.RegWrite(reg, []byte{0x00, 0x00}); err != nil {
			return 0, err
		}
	}
	for _, p := range trcParams {
		if err := d.RegWrite(p.reg, []byte{p.hi, p.lo}); err != nil {
			return 0, err
		}
	}
	if err := d.APICmd([6]byte{0x00, 0x00, 0x04, 0x00, 0x00, 0x00}); err != nil {
		return 0, err
	}
	_ = d.GetAck(1000)
	_ = d.t.ClearHalt(d.Profile.EPOut)
	sent := 0
	for sent < len(fw) {
		n, err := d.t.BulkWrite(d.Profile.EPOut, fw[sent:], 5000)
		sent += n
		if err != nil {
			return 0, fmt.Errorf("TRC ファームウェア投入: %w", err)
		}
	}
	d.logf("TRC firmware uploaded (%d bytes)", sent)
	time.Sleep(time.Millisecond)
	if err := d.APICmd([6]byte{0x00, 0x00, 0x04, 0x20, 0x00, 0x00}); err != nil {
		return 0, err
	}
	_ = d.GetAck(1000)
	if d.waitStateChange(20, 500) {
		d.logf("TRC STATE_CHANGE received")
	}
	st, err := d.ReadState()
	if err != nil {
		return 0, err
	}
	d.logf("STATE after TRC: 0x%04x", st)
	return st, nil
}

// StartStream はストリーム開始コマンド（0x05 のサブ 0x02）を送る。
// 実際の受信は usbfs の Stream で EP1 から行う。
func (d *Device) StartStream() error {
	if err := d.APICmd([6]byte{0x00, 0x00, 0x05, 0x00, 0x00, 0x02}); err != nil {
		return err
	}
	ack := d.GetAck(1000)
	if ack == nil {
		d.logf("START ack: (none)")
	} else {
		d.logf("START ack: % x", ack)
	}
	time.Sleep(100 * time.Millisecond)
	return nil
}
