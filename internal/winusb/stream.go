// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

//go:build windows

package winusb

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Stream はバルク IN エンドポイントから受け続ける。usbfs.Stream
// と同じ表面（Chunks / Dropped / Errors / ReapError / LastError /
// Stop）を持つ。内部は WinUSB の overlapped 読みを count 個
// 投げておき、完了したものから順に Chunks へ流して投げ直す。
type Stream struct {
	device   *Device
	endpoint uint8
	slots    []*streamSlot

	// Chunks に、届いた順にデータが流れる。Stop のあとで閉じられる。
	Chunks chan []byte

	mu       sync.Mutex
	stopping bool
	done     chan struct{}

	// 数え（run が書き、Stop のあとで読む）
	Dropped   int // Chunks がいっぱいで捨てた回数
	Errors    int // 失敗で終わった転送の数
	ReapError error
	LastError error
}

type streamSlot struct {
	buf     []byte
	ov      overlapped
	ev      syscall.Handle
	pending bool
}

// StartStream は endpoint に count 個の overlapped 読み（1 個
// size バイト）を投げて受け始める。queue は Chunks に溜められる数。
func (d *Device) StartStream(endpoint uint8, count, size, queue int) (*Stream, error) {
	if count <= 0 || size <= 0 {
		return nil, errors.New("転送の数と大きさは正にする")
	}
	if count > 64 {
		return nil, errors.New("同時に投げられる転送は 64 個まで")
	}
	s := &Stream{
		device: d, endpoint: endpoint,
		Chunks: make(chan []byte, queue),
		done:   make(chan struct{}),
	}
	for i := 0; i < count; i++ {
		ev, err := createEvent()
		if err != nil {
			s.closeEvents()
			return nil, err
		}
		slot := &streamSlot{buf: make([]byte, size), ev: ev}
		slot.ov.HEvent = ev
		s.slots = append(s.slots, slot)
	}
	for _, slot := range s.slots {
		if err := s.issue(slot); err != nil {
			procWinUsbAbortPipe.Call(d.usb, uintptr(endpoint))
			s.drain()
			s.closeEvents()
			return nil, fmt.Errorf("読みを投げられない: %w", err)
		}
	}
	go s.run()
	return s, nil
}

func (s *Stream) closeEvents() {
	for _, slot := range s.slots {
		closeHandle(slot.ev)
		slot.ev = 0
	}
}

// drain は StartStream の失敗時に、投げた読みが全部戻るのを待つ。
func (s *Stream) drain() {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		left := false
		for _, slot := range s.slots {
			if !slot.pending {
				continue
			}
			left = true
			if _, err := overlappedResult(s.device.file, &slot.ov); err == nil {
				slot.pending = false
			} else if errno, ok := err.(syscall.Errno); !ok || errno != errorIOIncomplete {
				slot.pending = false // 失敗で終わった
			}
		}
		if !left {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// issue は slot の読みを 1 回投げる。その場で完了した場合も
// pending として扱い、run 側の回収（GetOverlappedResult）で拾う。
func (s *Stream) issue(slot *streamSlot) error {
	slot.ov.Internal = 0
	slot.ov.InternalHigh = 0
	var transferred uint32
	r1, _, err := procWinUsbReadPipe.Call(
		s.device.usb, uintptr(s.endpoint),
		uintptr(unsafe.Pointer(&slot.buf[0])), uintptr(len(slot.buf)),
		uintptr(unsafe.Pointer(&transferred)), uintptr(unsafe.Pointer(&slot.ov)))
	if r1 != 0 {
		slot.pending = true
		return nil
	}
	if errno, ok := err.(syscall.Errno); ok && errno == errorIOPending {
		slot.pending = true
		return nil
	}
	return err
}

func (s *Stream) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

// run は完了した読みを回収し続ける。即時完了した読みはイベントが
// 立たないことがあるため、待ちに入る前に全 slot を
// GetOverlappedResult でなめてから WaitForMultipleObjects で寝る。
func (s *Stream) run() {
	defer close(s.done)
	defer close(s.Chunks)
	var stopDeadline time.Time
	for {
		stopping := s.isStopping()
		if stopping && stopDeadline.IsZero() {
			stopDeadline = time.Now().Add(2 * time.Second)
		}
		progressed := false
		pendingCount := 0
		for _, slot := range s.slots {
			if !slot.pending {
				continue
			}
			n, err := overlappedResult(s.device.file, &slot.ov)
			if err != nil {
				if errno, ok := err.(syscall.Errno); ok && errno == errorIOIncomplete {
					pendingCount++
					continue // まだ終わっていない
				}
			}
			// ここに来たら slot は完了している（成功・失敗どちらでも）。
			slot.pending = false
			progressed = true
			if stopping {
				continue // 破棄された読みは数えずに捨てる
			}
			if err != nil {
				s.Errors++
				s.LastError = err
			} else if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, slot.buf[:n])
				select {
				case s.Chunks <- chunk:
				default:
					s.Dropped++
				}
			}
			if err := s.issue(slot); err != nil {
				s.Errors++
				s.LastError = err
				if s.ReapError == nil {
					s.ReapError = err
				}
			} else {
				pendingCount++
			}
		}
		if pendingCount == 0 {
			return
		}
		if stopping && time.Now().After(stopDeadline) {
			// 機器が抜かれたなど。もう戻らない。
			if s.ReapError == nil {
				s.ReapError = errors.New("停止時に読みが戻らなかった")
			}
			return
		}
		if !progressed {
			// 何か終わるまで少し寝る（戻り値は使わず、次周の回収で拾う）。
			var handles []syscall.Handle
			for _, slot := range s.slots {
				if slot.pending {
					handles = append(handles, slot.ev)
				}
			}
			if len(handles) > 0 {
				procWaitForMultipleObj.Call(
					uintptr(len(handles)),
					uintptr(unsafe.Pointer(&handles[0])), 0, 100)
			} else {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
}

// Stop は受信を止め、投げた読みが全部戻るのを待つ。
func (s *Stream) Stop() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		<-s.done
		return
	}
	s.stopping = true
	s.mu.Unlock()
	procWinUsbAbortPipe.Call(s.device.usb, uintptr(s.endpoint))
	<-s.done
	s.closeEvents()
}
