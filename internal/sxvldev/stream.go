// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package sxvldev

import (
	"errors"
	"sync"
	"time"

	"recgvmvpfz/internal/sxvl/session"
)

// streamReadTimeout はストリームのバルク読み 1 回の期限。
// 公式クライアントはバルク IN をピンポン (1 本ずつ) で回すが、
// こちらは usbfs.Stream と同じく count 本を同時に投げる。
// データが来ない間は期限切れ → キャンセル → 投げ直しを繰り返し、
// Stop はその周期 (最大でこの時間) で効く。
const streamReadTimeout = time.Second

// Stream はバルク IN エンドポイントから受け続ける。usbfs.Stream /
// winusb.Stream と同じ表面 (Chunks / Dropped / Errors / ReapError /
// LastError / Stop) を持つ。
type Stream struct {
	dev      *Device
	endpoint uint8
	size     int

	// Chunks に、届いた順にデータが流れる。Stop のあとで閉じられる。
	Chunks chan []byte

	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
	done     chan struct{}

	// 数え (Stop のあとで読む)
	Dropped   int // Chunks がいっぱいで捨てた回数
	Errors    int // 失敗で終わった読みの数
	ReapError error
	LastError error
}

// StartStream は endpoint に count 本のバルク読み (1 本 size バイト)
// を投げて受け始める。queue は Chunks に溜められる数。
func (d *Device) StartStream(endpoint uint8, count, size, queue int) (*Stream, error) {
	if count <= 0 || size <= 0 {
		return nil, errors.New("読みの数と大きさは正にする")
	}
	s := &Stream{
		dev: d, endpoint: endpoint, size: size,
		Chunks: make(chan []byte, queue),
		done:   make(chan struct{}),
	}
	for i := 0; i < count; i++ {
		s.wg.Add(1)
		go s.reader()
	}
	go func() {
		s.wg.Wait()
		close(s.Chunks)
		close(s.done)
	}()
	return s, nil
}

func (s *Stream) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

// reader はバルク読みを 1 本担当し、完了したものから Chunks へ
// 流してすぐ投げ直す。
func (s *Stream) reader() {
	defer s.wg.Done()
	for {
		if s.isStopping() {
			return
		}
		data, err := s.dev.mux.BulkRead(s.endpoint, uint32(s.size), streamReadTimeout)
		if err != nil {
			if s.isStopping() {
				return
			}
			if errors.Is(err, session.ErrTimeout) {
				continue // データ待ちの期限切れは失敗に数えない
			}
			s.mu.Lock()
			s.Errors++
			s.LastError = err
			if s.dev.mux.Err() != nil && s.ReapError == nil {
				// 接続そのものが死んだ。これ以上投げても戻らない。
				s.ReapError = err
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			time.Sleep(10 * time.Millisecond) // エラーの連打を避ける
			continue
		}
		if len(data) == 0 {
			continue
		}
		if s.isStopping() {
			return
		}
		select {
		case s.Chunks <- data:
		default:
			s.mu.Lock()
			s.Dropped++
			s.mu.Unlock()
		}
	}
}

// Stop は受信を止め、投げた読みが全部戻るのを待つ。
// 2 回目以降は終わるのを待つだけ。
func (s *Stream) Stop() {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	<-s.done
}
