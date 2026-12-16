// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package sxvldev

import (
	"context"
	"errors"
	"sync"
	"time"

	"recgvmvpfz/internal/sxvl/session"
)

// このバックエンドのストリーム受信は、公式 SX Virtual Link
// クライアントのワイヤ上の振る舞いに合わせ、バルク IN を常に
// 1 本だけ投げて応答を待つ (ピンポン)。usbfs / winusb では
// count 本の同時読みでも問題ないが、SXVL サーバー相手では
// 実機キャプチャ (sxvl の capture/OURS_ANALYSIS.md) で次の
// ことが分かっている:
//
//   - 公式クライアントは未完了のバルク IN を最大 1 本に保ち、
//     録画中はキャンセルを送らない (停止時に 1 回だけ)。
//   - 以前の実装 (12 本同時 + 1 秒期限でキャンセル→投げ直し)
//     では、30 秒の録画でバルク応答が 1 件も届かず受信 0 バイト
//     になった。応答は全て録画停止後に NULL パケットで埋まって
//     届いた。同時読みと周期キャンセルの churn が、サーバー側の
//     バルク IN 配送を止めていたと見られる。
//
// 応答は機器の生成レートで律速される (公式実測で 1 塊 32,768
// バイトの充填に ~0.8 秒) ため、1 本のピンポンでもスループット
// は落ちない。期限は設けず、Stop のときだけ context 経由で
// 取り消す (キャンセルフレームはその 1 回だけ送られる)。

// Stream はバルク IN エンドポイントから受け続ける。usbfs.Stream /
// winusb.Stream と同じ表面 (Chunks / Dropped / Errors / ReapError /
// LastError / Stop) を持つ。
type Stream struct {
	dev      *Device
	endpoint uint8
	size     int

	// Chunks に、届いた順にデータが流れる。Stop のあとで閉じられる。
	Chunks chan []byte

	cancel   context.CancelFunc
	mu       sync.Mutex
	stopping bool
	done     chan struct{}

	// 数え (Stop のあとで読む)
	Dropped   int // Chunks がいっぱいで捨てた回数
	Errors    int // 失敗で終わった読みの数
	ReapError error
	LastError error
}

// StartStream は endpoint へのバルク読みを始める。count は
// usbfs / winusb との表面互換のために受けるが、このバックエンド
// では上記の理由で常に読み手を 1 本にする (count は正であること
// だけ確かめる)。queue は Chunks に溜められる数。
func (d *Device) StartStream(endpoint uint8, count, size, queue int) (*Stream, error) {
	if count <= 0 || size <= 0 {
		return nil, errors.New("読みの数と大きさは正にする")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Stream{
		dev: d, endpoint: endpoint, size: size,
		Chunks: make(chan []byte, queue),
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go func() {
		s.reader(ctx)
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
// 流してすぐ投げ直す。読みは期限なしで、Stop による取り消し
// (ErrCanceled) で終わる。
func (s *Stream) reader(ctx context.Context) {
	for {
		if s.isStopping() {
			return
		}
		data, err := s.dev.mux.BulkReadContext(ctx, s.endpoint, uint32(s.size))
		if err != nil {
			if errors.Is(err, session.ErrCanceled) || s.isStopping() {
				return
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

// Stop は受信を止める。投げてある読みは context 経由で取り消され
// (キャンセルフレーム 1 回)、読み手が戻るのを待つ。
// 2 回目以降は終わるのを待つだけ。
func (s *Stream) Stop() {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	s.cancel()
	<-s.done
}
