// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

package winusb

import (
	"syscall"
	"unsafe"
)

// Win32 API は cgo を使わず、標準ライブラリの syscall.NewLazyDLL で
// winusb.dll / setupapi.dll / kernel32.dll を直接呼ぶ。

var (
	dllWinUSB   = syscall.NewLazyDLL("winusb.dll")
	dllSetupAPI = syscall.NewLazyDLL("setupapi.dll")
	dllKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procWinUsbInitialize            = dllWinUSB.NewProc("WinUsb_Initialize")
	procWinUsbFree                  = dllWinUSB.NewProc("WinUsb_Free")
	procWinUsbControlTransfer       = dllWinUSB.NewProc("WinUsb_ControlTransfer")
	procWinUsbReadPipe              = dllWinUSB.NewProc("WinUsb_ReadPipe")
	procWinUsbWritePipe             = dllWinUSB.NewProc("WinUsb_WritePipe")
	procWinUsbResetPipe             = dllWinUSB.NewProc("WinUsb_ResetPipe")
	procWinUsbAbortPipe             = dllWinUSB.NewProc("WinUsb_AbortPipe")
	procWinUsbSetPipePolicy         = dllWinUSB.NewProc("WinUsb_SetPipePolicy")
	procWinUsbQueryInterfaceSetting = dllWinUSB.NewProc("WinUsb_QueryInterfaceSettings")
	procWinUsbQueryPipe             = dllWinUSB.NewProc("WinUsb_QueryPipe")

	procSetupDiGetClassDevs           = dllSetupAPI.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces   = dllSetupAPI.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDeta = dllSetupAPI.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList  = dllSetupAPI.NewProc("SetupDiDestroyDeviceInfoList")

	procCreateFileW         = dllKernel32.NewProc("CreateFileW")
	procCloseHandle         = dllKernel32.NewProc("CloseHandle")
	procCreateEventW        = dllKernel32.NewProc("CreateEventW")
	procCloseEvent          = dllKernel32.NewProc("CloseHandle")
	procWaitForSingleObject = dllKernel32.NewProc("WaitForSingleObject")
	procWaitForMultipleObj  = dllKernel32.NewProc("WaitForMultipleObjects")
	procGetOverlappedResult = dllKernel32.NewProc("GetOverlappedResult")
	procCancelIoEx          = dllKernel32.NewProc("CancelIoEx")
)

const (
	invalidHandle = ^uintptr(0)

	genericRead  = 0x80000000
	genericWrite = 0x40000000

	fileShareRead  = 0x00000001
	fileShareWrite = 0x00000002

	openExisting            = 3
	fileAttributeNormal     = 0x00000080
	fileFlagOverlapped      = 0x40000000
	errorIOIncomplete       = 996 // ERROR_IO_INCOMPLETE
	errorIOPending          = 997 // ERROR_IO_PENDING
	errorOperationAborted   = 995 // ERROR_OPERATION_ABORTED
	errorRequestAborted     = 1236
	waitObject0             = 0x00000000
	waitTimeout             = 0x00000102
	waitFailed              = 0xFFFFFFFF
	infinite                = 0xFFFFFFFF
	digcfPresent            = 0x00000002
	digcfDeviceInterface    = 0x00000010
	usbDeviceDescriptorType = 0x01

	// WinUSB のパイプポリシー（winusb.h）
	policyShortPacketTerminate = 1
	policyAutoClearStall       = 2
	policyPipeTransferTimeout  = 3
	policyAllowPartialReads    = 5
)

// guid は Win32 の GUID（16 バイト）。
type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// GUID_DEVINTERFACE_USB_DEVICE: USB 機器一般のデバイスインターフェース。
var guidUSBDevice = guid{0xA5DCBF10, 0x6530, 0x11D2, [8]byte{0x90, 0x1F, 0x00, 0xC0, 0x4F, 0xB9, 0x51, 0xED}}

// GUID_DEVINTERFACE_WINUSB: WinUSB 用 INF がよく登録するインターフェース。
var guidWinUSB = guid{0xDEE824EF, 0x729B, 0x4A0E, [8]byte{0x9C, 0x14, 0xB7, 0x11, 0x7D, 0x33, 0xA8, 0x17}}

// overlapped は Win32 の OVERLAPPED。非同期転送の完了待ちに使う。
type overlapped struct {
	Internal     uintptr
	InternalHigh uintptr
	Offset       uint32
	OffsetHigh   uint32
	HEvent       syscall.Handle
}

// spDeviceInterfaceData は SP_DEVICE_INTERFACE_DATA。
type spDeviceInterfaceData struct {
	CbSize             uint32
	InterfaceClassGuid guid
	Flags              uint32
	Reserved           uintptr
}

// winusbSetupPacket は WINUSB_SETUP_PACKET（制御転送の 8 バイト）。
type winusbSetupPacket struct {
	RequestType byte
	Request     byte
	Value       uint16
	Index       uint16
	Length      uint16
}

// usbInterfaceDescriptor は USB_INTERFACE_DESCRIPTOR（9 バイト）。
type usbInterfaceDescriptor struct {
	Length            byte
	DescriptorType    byte
	InterfaceNumber   byte
	AlternateSetting  byte
	NumEndpoints      byte
	InterfaceClass    byte
	InterfaceSubClass byte
	InterfaceProtocol byte
	Interface         byte
}

// winusbPipeInformation は WINUSB_PIPE_INFORMATION。
type winusbPipeInformation struct {
	PipeType          uint32 // 0=制御、1=等時、2=バルク、3=割り込み
	PipeID            byte
	MaximumPacketSize uint16
	Interval          byte
}

func errnoString(e syscall.Errno) string {
	return e.Error()
}

// callErr は LazyProc の戻りからエラーを作る。
func callErr(r1 uintptr, err error) error {
	if r1 != 0 {
		return nil
	}
	if err != nil {
		return err
	}
	return syscall.EINVAL
}

func createEvent() (syscall.Handle, error) {
	r1, _, err := procCreateEventW.Call(0, 0, 0, 0) // 自動リセット、初期は非シグナル
	if r1 == 0 {
		return 0, err
	}
	return syscall.Handle(r1), nil
}

func closeHandle(h syscall.Handle) {
	if h != 0 {
		procCloseHandle.Call(uintptr(h))
	}
}

func waitSingle(h syscall.Handle, timeoutMS uint32) uint32 {
	r1, _, _ := procWaitForSingleObject.Call(uintptr(h), uintptr(timeoutMS))
	return uint32(r1)
}

// overlappedResult は完了した非同期転送の転送量を返す（待たない）。
func overlappedResult(file syscall.Handle, ov *overlapped) (int, error) {
	var transferred uint32
	r1, _, err := procGetOverlappedResult.Call(
		uintptr(file), uintptr(unsafe.Pointer(ov)),
		uintptr(unsafe.Pointer(&transferred)), 0)
	if r1 == 0 {
		return 0, err
	}
	return int(transferred), nil
}

// overlappedWait は非同期転送の完了を timeoutMS まで待つ。
// 時間切れのときは転送を取り消してから ErrTimeout を返す。
func overlappedWait(file syscall.Handle, ov *overlapped, timeoutMS uint32) (int, error) {
	t := timeoutMS
	if t == 0 {
		t = infinite
	}
	switch waitSingle(ov.HEvent, t) {
	case waitObject0:
		return overlappedResult(file, ov)
	case waitTimeout:
		procCancelIoEx.Call(uintptr(file), uintptr(unsafe.Pointer(ov)))
		// 取り消しの完了を待ってから戻る（バッファの解放を安全にする）。
		_, _ = overlappedWaitDone(file, ov)
		return 0, ErrTimeout
	default:
		return 0, syscall.Errno(waitFailed)
	}
}

// overlappedWaitDone は取り消し済み転送の完了を無制限に待つ。
func overlappedWaitDone(file syscall.Handle, ov *overlapped) (int, error) {
	var transferred uint32
	r1, _, err := procGetOverlappedResult.Call(
		uintptr(file), uintptr(unsafe.Pointer(ov)),
		uintptr(unsafe.Pointer(&transferred)), 1)
	if r1 == 0 {
		return 0, err
	}
	return int(transferred), nil
}
