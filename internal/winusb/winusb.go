// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

// Package winusb は Windows の WinUSB で USB 機器を直接使う、
// Linux の usbfs パッケージと対になる実装。cgo も libusb も
// 使わず、winusb.dll / setupapi.dll を syscall 経由で呼ぶ。
//
// 前提: 対象機器には WinUSB ドライバが割り当たっていること
// （Zadig や WinUSB 用 INF で割り当てる）。純正ドライバ
// （gvmvpfz.sys）が掴んでいる機器はここからは開けない。
package winusb

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"recgvmvpfz/internal/usbdev"
)

// ID は USB のベンダーと製品の番号（usbdev.ID の別名）。
type ID = usbdev.ID

// Endpoint はエンドポイント（usbdev.Endpoint の別名）。
type Endpoint = usbdev.Endpoint

// ErrTimeout は期限までに転送が終わらなかったことを表す。
var ErrTimeout = errors.New("winusb: 転送がタイムアウトした")

// enumeratePaths は WinUSB で開ける可能性のあるデバイス
// インターフェースのパスを列挙する。GUID_DEVINTERFACE_USB_DEVICE
// と、WinUSB 用 INF がよく使う GUID の両方を見る。
func enumeratePaths() ([]string, error) {
	seen := map[string]bool{}
	var paths []string
	for _, g := range []guid{guidUSBDevice, guidWinUSB} {
		found, err := enumGUID(g)
		if err != nil {
			return nil, err
		}
		for _, p := range found {
			key := strings.ToLower(p)
			if !seen[key] {
				seen[key] = true
				paths = append(paths, p)
			}
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func enumGUID(g guid) ([]string, error) {
	r1, _, err := procSetupDiGetClassDevs.Call(
		uintptr(unsafe.Pointer(&g)), 0, 0,
		uintptr(digcfPresent|digcfDeviceInterface))
	if r1 == invalidHandle {
		return nil, fmt.Errorf("機器の一覧を取れない: %w", err)
	}
	defer procSetupDiDestroyDeviceInfoList.Call(r1)
	devInfo := r1

	var paths []string
	for i := 0; ; i++ {
		var data spDeviceInterfaceData
		data.CbSize = uint32(unsafe.Sizeof(data))
		r1, _, _ := procSetupDiEnumDeviceInterfaces.Call(
			devInfo, 0, uintptr(unsafe.Pointer(&g)), uintptr(i),
			uintptr(unsafe.Pointer(&data)))
		if r1 == 0 {
			break // 列挙おわり（ERROR_NO_MORE_ITEMS）
		}
		path, err := interfacePath(devInfo, &data)
		if err == nil && path != "" {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// interfacePath はデバイスインターフェースのパス文字列を取る。
func interfacePath(devInfo uintptr, data *spDeviceInterfaceData) (string, error) {
	var required uint32
	// 1 回目: 必要な大きさを聞く（詳細データは取らない）。
	procSetupDiGetDeviceInterfaceDeta.Call(
		devInfo, uintptr(unsafe.Pointer(data)), 0, 0,
		uintptr(unsafe.Pointer(&required)), 0)
	if required == 0 {
		return "", errors.New("インターフェースの詳細の大きさが分からない")
	}
	buf := make([]byte, required)
	// SP_DEVICE_INTERFACE_DETAIL_DATA_W の cbSize（64bit では 8）。
	*(*uint32)(unsafe.Pointer(&buf[0])) = uint32(8)
	r1, _, err := procSetupDiGetDeviceInterfaceDeta.Call(
		devInfo, uintptr(unsafe.Pointer(data)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(required),
		uintptr(unsafe.Pointer(&required)), 0)
	if r1 == 0 {
		return "", err
	}
	// パスはオフセット 4 から UTF-16 で入っている。
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[4])), (len(buf)-4)/2)
	return syscall.UTF16ToString(u16), nil
}

// parseID はデバイスインターフェースのパス
// （\\?\usb#vid_04bb&pid_0533#...#{guid}）から ID を抜く。
func parseID(path string) (ID, error) {
	lower := strings.ToLower(path)
	hexAt := func(marker string) (uint16, error) {
		i := strings.Index(lower, marker)
		if i < 0 || i+len(marker)+4 > len(lower) {
			return 0, fmt.Errorf("%s: %s がパスにない", path, marker)
		}
		v, err := strconv.ParseUint(lower[i+len(marker):i+len(marker)+4], 16, 16)
		if err != nil {
			return 0, fmt.Errorf("%s: ID を読めない: %w", path, err)
		}
		return uint16(v), nil
	}
	vendor, err := hexAt("vid_")
	if err != nil {
		return ID{}, err
	}
	product, err := hexAt("pid_")
	if err != nil {
		return ID{}, err
	}
	return ID{Vendor: vendor, Product: product}, nil
}

// Find は id の機器のデバイスインターフェースのパスを返す。
func Find(id ID) ([]string, error) {
	paths, err := enumeratePaths()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, p := range paths {
		if got, err := parseID(p); err == nil && got == id {
			found = append(found, p)
		}
	}
	return found, nil
}

// ReadID はパスから機器の ID を読む（パス自体に埋まっている）。
func ReadID(path string) (ID, error) {
	return parseID(path)
}
