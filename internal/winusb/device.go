// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

package winusb

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Device は開いた USB 機器。usbfs.Device と同じ表面
// （Control / BulkWrite / BulkRead / InterruptRead / ClearHalt /
// Claim / Close / StartStream）を持ち、mb86h57.Transport を満たす。
type Device struct {
	path string
	file syscall.Handle
	usb  uintptr // WINUSB_INTERFACE_HANDLE
}

// Open はデバイスインターフェースのパスを開き、WinUSB を初期化する。
func Open(path string) (*Device, error) {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	r1, _, callErr := procCreateFileW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(genericRead|genericWrite),
		uintptr(fileShareRead|fileShareWrite),
		0, uintptr(openExisting),
		uintptr(fileAttributeNormal|fileFlagOverlapped), 0)
	if r1 == invalidHandle {
		return nil, fmt.Errorf("%s を開けない: %w", path, callErr)
	}
	d := &Device{path: path, file: syscall.Handle(r1)}
	var usb uintptr
	r1, _, callErr = procWinUsbInitialize.Call(uintptr(d.file), uintptr(unsafe.Pointer(&usb)))
	if r1 == 0 {
		closeHandle(d.file)
		return nil, fmt.Errorf("%s は WinUSB で開けない（WinUSB ドライバが割り当たっていない可能性）: %w", path, callErr)
	}
	d.usb = usb
	// パイプの基本ポリシー: ストールは自動で解き、短い読みは
	// そのまま返す（usbfs の URB の挙動に寄せる）。失敗しても致命ではない。
	d.setPolicyAll(policyAutoClearStall, 1)
	d.setPolicyAll(policyAllowPartialReads, 1)
	return d, nil
}

// Path はデバイスインターフェースのパス。
func (d *Device) Path() string { return d.path }

func (d *Device) setPolicyAll(policyType uint32, value byte) {
	eps, err := d.Endpoints()
	if err != nil {
		return
	}
	for _, ep := range eps {
		v := value
		procWinUsbSetPipePolicy.Call(d.usb, uintptr(ep.Address),
			uintptr(policyType), uintptr(unsafe.Sizeof(v)),
			uintptr(unsafe.Pointer(&v)))
	}
}

// Claim は WinUSB では開いた時点で確保されるので何もしない
// （usbfs との表面の互換のためにある）。
func (d *Device) Claim(number uint32) error { return nil }

// Close は WinUSB ハンドルとファイルハンドルを閉じる。
func (d *Device) Close() error {
	if d.usb != 0 {
		procWinUsbFree.Call(d.usb)
		d.usb = 0
	}
	if d.file != 0 {
		closeHandle(d.file)
		d.file = 0
	}
	return nil
}

// Endpoints は WinUSB へ問い合わせて、インターフェース 0 の
// エンドポイントを返す（usbfs.ReadEndpoints の対）。
func (d *Device) Endpoints() ([]Endpoint, error) {
	var desc usbInterfaceDescriptor
	r1, _, err := procWinUsbQueryInterfaceSetting.Call(
		d.usb, 0, uintptr(unsafe.Pointer(&desc)))
	if r1 == 0 {
		return nil, fmt.Errorf("インターフェース記述子を取れない: %w", err)
	}
	eps := make([]Endpoint, 0, desc.NumEndpoints)
	for i := byte(0); i < desc.NumEndpoints; i++ {
		var info winusbPipeInformation
		r1, _, err := procWinUsbQueryPipe.Call(
			d.usb, 0, uintptr(i), uintptr(unsafe.Pointer(&info)))
		if r1 == 0 {
			return nil, fmt.Errorf("エンドポイント %d の情報を取れない: %w", i, err)
		}
		eps = append(eps, Endpoint{
			Address:   info.PipeID,
			Interrupt: info.PipeType == 3,
			MaxPacket: int(info.MaximumPacketSize),
		})
	}
	return eps, nil
}

// ClearHalt はエンドポイントの停止を解く（WinUsb_ResetPipe）。
func (d *Device) ClearHalt(endpoint uint8) error {
	r1, _, err := procWinUsbResetPipe.Call(d.usb, uintptr(endpoint))
	if r1 == 0 {
		return fmt.Errorf("エンドポイント 0x%02x の停止を解けない: %w", endpoint, err)
	}
	return nil
}

// setupUint64 は WINUSB_SETUP_PACKET を uint64 に詰める。
// WinUsb_ControlTransfer の SetupPacket 引数は「ポインタではなく
// 値渡し」で、8 バイト構造体はそのままレジスタに載る。ポインタを
// 渡すとドライバがアドレスのバイト列をセットアップパケットと
// 解釈してしまい、全ての制御転送が失敗する（実機で確認した
// 2026-12-16 のバグ）。
func setupUint64(sp winusbSetupPacket) uint64 {
	return uint64(sp.RequestType) | uint64(sp.Request)<<8 |
		uint64(sp.Value)<<16 | uint64(sp.Index)<<32 |
		uint64(sp.Length)<<48
}

// Control は制御転送を 1 回行い、受け渡したバイト数を返す。
// requestType の bit 7 が立っていれば、data に受け取る。
func (d *Device) Control(requestType, request byte, value, index uint16, data []byte, timeoutMS uint32) (int, error) {
	if len(data) > 0xffff {
		return 0, fmt.Errorf("制御転送のデータが長すぎる")
	}
	setup := winusbSetupPacket{
		RequestType: requestType, Request: request,
		Value: value, Index: index, Length: uint16(len(data)),
	}
	ev, err := createEvent()
	if err != nil {
		return 0, err
	}
	defer closeHandle(ev)
	ov := &overlapped{HEvent: ev}
	var bufPtr *byte
	if len(data) > 0 {
		bufPtr = &data[0]
	}
	var transferred uint32
	r1, _, callErr := procWinUsbControlTransfer.Call(
		d.usb, uintptr(setupUint64(setup)),
		uintptr(unsafe.Pointer(bufPtr)), uintptr(len(data)),
		uintptr(unsafe.Pointer(&transferred)), uintptr(unsafe.Pointer(ov)))
	if r1 != 0 {
		return int(transferred), nil
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorIOPending {
		t := timeoutMS
		if t == 0 {
			t = 5000
		}
		return overlappedWait(d.file, ov, t)
	}
	return 0, fmt.Errorf("制御転送が失敗した: %w", callErr)
}

// ControlSync は overlapped を渡さない同期形の制御転送。
// 仮想 USB スタックなど、非同期の制御転送を受け付けない環境の
// 切り分けとフォールバックに使う。期限は指定できない。
func (d *Device) ControlSync(requestType, request byte, value, index uint16, data []byte) (int, error) {
	if len(data) > 0xffff {
		return 0, fmt.Errorf("制御転送のデータが長すぎる")
	}
	setup := winusbSetupPacket{
		RequestType: requestType, Request: request,
		Value: value, Index: index, Length: uint16(len(data)),
	}
	var bufPtr *byte
	if len(data) > 0 {
		bufPtr = &data[0]
	}
	var transferred uint32
	r1, _, callErr := procWinUsbControlTransfer.Call(
		d.usb, uintptr(setupUint64(setup)),
		uintptr(unsafe.Pointer(bufPtr)), uintptr(len(data)),
		uintptr(unsafe.Pointer(&transferred)), 0)
	if r1 == 0 {
		return 0, fmt.Errorf("同期の制御転送が失敗した: %w", callErr)
	}
	return int(transferred), nil
}

// pipeXfer はバルク / 割り込みの単発転送（overlapped + 期限つき待ち）。
func (d *Device) pipeXfer(endpoint uint8, write bool, data []byte, timeoutMS uint32) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	ev, err := createEvent()
	if err != nil {
		return 0, err
	}
	defer closeHandle(ev)
	ov := &overlapped{HEvent: ev}
	proc := procWinUsbReadPipe
	if write {
		proc = procWinUsbWritePipe
	}
	var transferred uint32
	r1, _, callErr := proc.Call(
		d.usb, uintptr(endpoint),
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)),
		uintptr(unsafe.Pointer(&transferred)), uintptr(unsafe.Pointer(ov)))
	if r1 != 0 {
		return int(transferred), nil
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorIOPending {
		return overlappedWait(d.file, ov, timeoutMS)
	}
	return 0, fmt.Errorf("転送が失敗した: %w", callErr)
}

// BulkWrite はバルク OUT エンドポイントへ data を書く。
func (d *Device) BulkWrite(endpoint uint8, data []byte, timeoutMS uint32) (int, error) {
	total := 0
	// 1 回の転送は 64 KiB までに区切る（usbfs と同じ）。
	for total < len(data) {
		chunk := data[total:]
		if len(chunk) > 64*1024 {
			chunk = chunk[:64*1024]
		}
		n, err := d.pipeXfer(endpoint, true, chunk, timeoutMS)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// BulkRead はバルク IN エンドポイントから 1 回だけ読む（単発確認用）。
func (d *Device) BulkRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	data := make([]byte, length)
	n, err := d.pipeXfer(endpoint, false, data, timeoutMS)
	if err != nil {
		return nil, err
	}
	return data[:n], nil
}

// InterruptRead は割り込み IN エンドポイントから最大 length バイト読む。
// 期限までに何も来なければ ErrTimeout を返す。
func (d *Device) InterruptRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	data := make([]byte, length)
	n, err := d.pipeXfer(endpoint, false, data, timeoutMS)
	if err != nil {
		return nil, err
	}
	return data[:n], nil
}
