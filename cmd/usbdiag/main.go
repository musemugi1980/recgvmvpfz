// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

// usbdiag は WinUSB バックエンドの切り分け用診断ツール。
// 標準リクエストとベンダリクエストのどちらが落ちるか、
// 割り込み / バルクの単発読みがどう答えるかを分けて出す。
package main

import (
	"fmt"
	"os"

	"github.com/musemugi1980/reccommon/usbdev"
	"github.com/musemugi1980/reccommon/winusb"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "エラー:", err)
		os.Exit(1)
	}
}

func run() error {
	// 既知の ID を順に探し、最初に見つかった機器で診断する。
	var path string
	for _, id := range []usbdev.ID{
		{Vendor: 0x04bb, Product: 0x053d},
		{Vendor: 0x04bb, Product: 0x0533},
		{Vendor: 0x04bb, Product: 0x0539},
		{Vendor: 0x04bb, Product: 0x053e},
		{Vendor: 0x04bb, Product: 0x053a},
	} {
		p, err := winusb.Find(id)
		if err != nil {
			return err
		}
		if len(p) > 0 {
			fmt.Printf("%s: %d 件\n", id, len(p))
			path = p[0]
			break
		}
	}
	if path == "" {
		return fmt.Errorf("対象機種が見つからない")
	}
	fmt.Println("パス:", path)
	d, err := winusb.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	fmt.Println("Open: OK")

	if eps, err := d.Endpoints(); err != nil {
		fmt.Println("Endpoints: 失敗:", err)
	} else {
		for _, ep := range eps {
			kind := "bulk"
			if ep.Interrupt {
				kind = "interrupt"
			}
			fmt.Printf("Endpoints: 0x%02x %s max %d\n", ep.Address, kind, ep.MaxPacket)
		}
	}

	// 1) 標準リクエスト: GET_DESCRIPTOR (device)、同期形と非同期形
	buf := make([]byte, 18)
	n, err := d.ControlSync(0x80, 6, 0x0100, 0, buf)
	fmt.Printf("標準 GET_DESCRIPTOR (同期): n=%d err=%v % x\n", n, err, buf[:max(0, n)])
	buf = make([]byte, 18)
	n, err = d.Control(0x80, 6, 0x0100, 0, buf, 2000)
	fmt.Printf("標準 GET_DESCRIPTOR (非同期): n=%d err=%v % x\n", n, err, buf[:max(0, n)])
	buf = make([]byte, 8)
	n, err = d.ControlSync(0xC0, 0xBC, 0x800, 0x0000, buf)
	fmt.Printf("ベンダ 窓 0x80000 (同期): n=%d err=%v %q\n", n, err, string(buf[:max(0, n)]))

	// 2) ベンダリクエスト: チップ窓 0x80000 (8 バイト)
	buf = make([]byte, 8)
	n, err = d.Control(0xC0, 0xBC, 0x800, 0x0000, buf, 2000)
	fmt.Printf("ベンダ 窓 0x80000: n=%d err=%v %q\n", n, err, string(buf[:max(0, n)]))

	// 3) ベンダリクエスト: STATE 0x82008 (2 バイト)
	buf = make([]byte, 2)
	n, err = d.Control(0xC0, 0xBC, 0x200, 0x2008, buf, 2000)
	fmt.Printf("ベンダ STATE 0x82008: n=%d err=%v % x\n", n, err, buf[:max(0, n)])

	// 4) 割り込み読み 0x83 (500ms、無応答ならタイムアウトが正常)
	b, err := d.InterruptRead(0x83, 64, 500)
	fmt.Printf("割り込み 0x83: n=%d err=%v % x\n", len(b), err, b)

	// 5) バルク読み 0x84 (300ms、同上)
	b, err = d.BulkRead(0x84, 512, 300)
	fmt.Printf("バルク 0x84: n=%d err=%v\n", len(b), err)
	return nil
}
