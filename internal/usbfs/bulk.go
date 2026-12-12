// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package usbfs

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// 単発のバルク OUT と割り込み IN。Stream（stream.go）と同じく、
// URB とバッファは mmap のメモリに置く。完了待ちは REAPURBND で
// ポーリングし、期限が来たら DISCARD してから回収する。

var (
	ioctlReapURBND = ioc(iocWrite, 13, unsafe.Sizeof(uintptr(0)))
	ioctlReset     = ioc(iocNone, 20, 0)
)

// Reset は USBDEVFS_RESET で機器をバスリセットする。
// 抜き挿し相当で、RAM 上のファームウェアは消える。発行した
// あとこの Device は使えないので、閉じて探し直すこと。
func (d *Device) Reset() error {
	_, err := ioctl(d.fd, ioctlReset, 0)
	return err
}

const urbTypeInterrupt = 1

// ErrTimeout は期限までに転送が終わらなかったことを表す。
var ErrTimeout = errors.New("usbfs: 転送がタイムアウトした")

// oneShot は typ の URB を 1 個投げ、期限まで完了を待つ。
// 戻り値は実際に転送されたバイト数。
func (d *Device) oneShot(typ, endpoint uint8, data []byte, timeoutMS uint32) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	urbSize := int(unsafe.Sizeof(urb{}))
	urbSize = (urbSize + 63) &^ 63
	total := urbSize + len(data)
	memory, err := syscall.Mmap(-1, 0, total, syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		return 0, fmt.Errorf("転送の入れ物を取れない: %w", err)
	}
	defer syscall.Munmap(memory)

	u := (*urb)(unsafe.Pointer(&memory[0]))
	*u = urb{
		typ:          typ,
		endpoint:     endpoint,
		buffer:       uintptr(unsafe.Pointer(&memory[urbSize])),
		bufferLength: int32(len(data)),
	}
	if endpoint&0x80 == 0 {
		copy(memory[urbSize:], data)
	}
	if _, err := ioctl(d.fd, ioctlSubmitURB, uintptr(unsafe.Pointer(u))); err != nil {
		return 0, fmt.Errorf("URB を投げられない: %w", err)
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	for {
		var addr uintptr
		_, err := ioctl(d.fd, ioctlReapURBND, uintptr(unsafe.Pointer(&addr)))
		if err == nil && addr == uintptr(unsafe.Pointer(u)) {
			break
		}
		if time.Now().After(deadline) {
			_, _ = ioctl(d.fd, ioctlDiscardURB, uintptr(unsafe.Pointer(u)))
			// 破棄した URB の回収は上限付きで待つ（無期限には待たない）。
			giveUp := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(giveUp) {
				var got uintptr
				if _, err := ioctl(d.fd, ioctlReapURBND, uintptr(unsafe.Pointer(&got))); err == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			runtime.KeepAlive(memory)
			return 0, ErrTimeout
		}
		time.Sleep(time.Millisecond)
	}
	runtime.KeepAlive(memory)
	if u.status != 0 {
		return 0, fmt.Errorf("転送が失敗した: %w", syscall.Errno(-u.status))
	}
	n := int(u.actualLength)
	if endpoint&0x80 != 0 {
		copy(data, memory[urbSize:urbSize+n])
	}
	return n, nil
}

// BulkWrite はバルク OUT エンドポイントへ data を書く。
func (d *Device) BulkWrite(endpoint uint8, data []byte, timeoutMS uint32) (int, error) {
	total := 0
	// URB 1 個は 64 KiB までに区切る。
	for total < len(data) {
		chunk := data[total:]
		if len(chunk) > 64*1024 {
			chunk = chunk[:64*1024]
		}
		n, err := d.oneShot(urbTypeBulk, endpoint, chunk, timeoutMS)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// InterruptRead は割り込み IN エンドポイントから最大 length バイト読む。
// 期限までに何も来なければ ErrTimeout を返す。
func (d *Device) InterruptRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	data := make([]byte, length)
	n, err := d.oneShot(urbTypeInterrupt, endpoint, data, timeoutMS)
	if err != nil {
		return nil, err
	}
	return data[:n], nil
}

// BulkRead はバルク IN エンドポイントから 1 回だけ読む（単発確認用）。
func (d *Device) BulkRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	data := make([]byte, length)
	n, err := d.oneShot(urbTypeBulk, endpoint, data, timeoutMS)
	if err != nil {
		return nil, err
	}
	return data[:n], nil
}
