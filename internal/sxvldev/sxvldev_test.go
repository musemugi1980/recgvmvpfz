// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package sxvldev

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"

	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"recgvmvpfz/internal/sxvl/discovery"
	"recgvmvpfz/internal/sxvl/jcp"
	"recgvmvpfz/internal/sxvl/session"
	"recgvmvpfz/internal/usbdev"
)

// このファイルは sxvldev のライフサイクルテスト。フェイクの
// SXVL サーバー (発見 + JCP の UDP と、セッションの TCP を同じ
// ポート番号で受ける) に対して Open → 転送 → Close を回し、
// CONNECT / DISCONNECT の送出と、失敗時に機器を掴んだまま
// 残さないことを確かめる。フェイクは実機の癖も再現する:
// EXEC CONNECT のあと、デバイス情報パケット (1024 バイト) を
// JCP とは別のエフェメラルポートからクライアントの UDP 19540
// へ送る。

var fakeMAC = net.HardwareAddr{0x00, 0xa0, 0xb0, 0xf1, 0xe1, 0x1f}

// fakeDeviceDescriptor は実機 (GV-DTX051) のデバイス記述子
// 18 バイト (正規形)。
var fakeDeviceDescriptor = []byte{
	0x12, 0x01, 0x00, 0x02, 0x00, 0x00, 0x00, 0x40,
	0xbb, 0x04, 0x3d, 0x05, 0x00, 0x01, 0x01, 0x02, 0x00, 0x01,
}

// fakeConfigDescriptor は実機 (GV-DTX051) のコンフィギュレーション
// 記述子 46 バイト (sxvl の列挙キャプチャの転記)。
var fakeConfigDescriptor = []byte{
	0x09, 0x02, 0x2e, 0x00, 0x01, 0x01, 0x00, 0x80, 0xfa,
	0x09, 0x04, 0x00, 0x00, 0x04, 0xff, 0xff, 0xff, 0x00,
	0x07, 0x05, 0x81, 0x02, 0x00, 0x02, 0x00,
	0x07, 0x05, 0x02, 0x02, 0x00, 0x02, 0x00,
	0x07, 0x05, 0x83, 0x03, 0x40, 0x00, 0x01,
	0x07, 0x05, 0x84, 0x02, 0x00, 0x02, 0x00,
}

type fakeServer struct {
	port int
	udp  *net.UDPConn
	tcp  net.Listener // nil なら TCP は受けない (Open 失敗の試験)

	mu          sync.Mutex
	connects    int
	disconnects int
	bulkOut     []byte
	// stateSeq は STATE レジスタ読み (0x82008) への応答列。
	// 読みのたびに進み、最後の値を繰り返す。空なら 0x0000。
	stateSeq   []uint16
	stateReads int
}

func deviceRecord() []byte {
	rec := make([]byte, jcp.RecordLen)
	rec[0] = 0x01
	copy(rec[1:], "dev-001/011/0")
	copy(rec[0x0f:], "I-O DATA DEVICE, INC. I-O DATA GV-DTX051")
	binary.BigEndian.PutUint16(rec[0x3e:], 0x04bb)
	binary.BigEndian.PutUint16(rec[0x40:], 0x053d)
	copy(rec[0x42:], "H11")
	rec[0x53] = 0xff
	return rec
}

func okRecord() []byte {
	rec := make([]byte, jcp.RecordLen)
	copy(rec, "OK")
	return rec
}

func startFakeServer(t *testing.T, withTCP bool) *fakeServer {
	t.Helper()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{port: udp.LocalAddr().(*net.UDPAddr).Port, udp: udp}
	if withTCP {
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", s.port))
		if err != nil {
			t.Fatal(err)
		}
		s.tcp = ln
		go s.serveTCP()
	}
	t.Cleanup(func() {
		udp.Close()
		if s.tcp != nil {
			s.tcp.Close()
		}
	})
	go s.serveUDP()
	return s
}

func (s *fakeServer) serveUDP() {
	buf := make([]byte, 4096)
	for {
		n, from, err := s.udp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		data := append([]byte(nil), buf[:n]...)
		if len(data) < 4 {
			continue // スキップ判定の探りなど、短いものは無視
		}
		typ := binary.BigEndian.Uint16(data[0:2])
		if typ == 4 { // 発見リクエスト
			cookie := binary.BigEndian.Uint16(data[2:4])
			resp := discovery.BuildFakeResponse(cookie, "WN-G300TVGR", fakeMAC,
				net.ParseIP("127.0.0.1"), "Ver 2.2.0",
				"I-O DATA DEVICE, INC. I-O DATA ", "WN-G300TVGR")
			_, _ = s.udp.WriteToUDP(resp, from)
			continue
		}
		// JCP: コマンド文字列は +4 から NUL まで。
		cmd := data[4:]
		if i := bytes.IndexByte(cmd, 0); i >= 0 {
			cmd = cmd[:i]
		}
		var record []byte
		sendInfo := false
		switch {
		case string(cmd) == "GET USB_DEVICE_LIST":
			if typ == jcp.TypeDeviceListFirst {
				record = deviceRecord()
			} else {
				record = make([]byte, jcp.RecordLen)
			}
		case strings.HasPrefix(string(cmd), "EXEC SCANNER CONNECT:"):
			if typ == jcp.TypeDeviceListFirst {
				s.mu.Lock()
				s.connects++
				s.mu.Unlock()
				record = okRecord()
			} else {
				record = make([]byte, jcp.RecordLen)
				// 実機と同じく、種別3 の応答のあとにデバイス
				// 情報パケットを送る (下で応答送信後に行う)。
				sendInfo = true
			}
		case strings.HasPrefix(string(cmd), "EXEC SCANNER DISCONNECT:"):
			if typ == jcp.TypeDeviceListFirst {
				s.mu.Lock()
				s.disconnects++
				s.mu.Unlock()
				record = okRecord()
			} else {
				record = make([]byte, jcp.RecordLen)
			}
		default:
			continue
		}
		resp, err := jcp.BuildResponse(typ, record)
		if err != nil {
			continue
		}
		_, _ = s.udp.WriteToUDP(resp, from)
		if sendInfo {
			s.sendInfoPacket(from)
		}
	}
}

// sendInfoPacket はデバイス情報パケットを、JCP のソケットとは
// 別のエフェメラルポートからクライアントへ送る (実機では
// 送信元 32832 → クライアント UDP 19540)。
func (s *fakeServer) sendInfoPacket(to *net.UDPAddr) {
	pkt, err := jcp.BuildDeviceInfo(net.ParseIP("127.0.0.1"), "H11",
		fakeDeviceDescriptor, fakeConfigDescriptor)
	if err != nil {
		return
	}
	ephemeral, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return
	}
	defer ephemeral.Close()
	_, _ = ephemeral.WriteToUDP(pkt, to)
}

// readTCPRequest はセッションのフレームを 1 つ読む (テスト用に
// 必要最小限だけ解釈する)。
func readTCPRequest(conn net.Conn) ([]byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, err
	}
	typ := binary.BigEndian.Uint16(head)
	hdrLen := session.XferHeaderLen
	if typ == session.TypeControl || typ == session.TypeControlOut {
		hdrLen = session.RequestLen
	}
	frame := append(head, make([]byte, hdrLen-2)...)
	if _, err := io.ReadFull(conn, frame[2:]); err != nil {
		return nil, err
	}
	var dataLen int
	switch typ {
	case session.TypeControlOut:
		dataLen = int(binary.BigEndian.Uint16(frame[0x14:0x16]))
	case session.TypeBulkOut:
		dataLen = int(binary.BigEndian.Uint32(frame[0x0e:0x12]))
	}
	if dataLen > 0 {
		data := make([]byte, dataLen)
		if _, err := io.ReadFull(conn, data); err != nil {
			return nil, err
		}
		frame = append(frame, data...)
	}
	return frame, nil
}

func (s *fakeServer) serveTCP() {
	conn, err := s.tcp.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	for {
		frame, err := readTCPRequest(conn)
		if err != nil {
			return
		}
		typ := binary.BigEndian.Uint16(frame[0:2])
		seq := binary.BigEndian.Uint16(frame[2:4])
		var resp []byte
		switch typ {
		case session.TypeControl:
			_, setup, err := session.ParseControlRequest(frame)
			if err != nil {
				return
			}
			switch {
			case setup.Request == 0x06 && setup.Value == 0x0200: // GET_DESCRIPTOR (config)
				resp = session.BuildResponse(typ, seq,
					fakeConfigDescriptor[:min(int(setup.Length), len(fakeConfigDescriptor))])
			case setup.Request == 0xBC && setup.Value == 0x0800 && setup.Index == 0x2008:
				// STATE レジスタ読み: スクリプトどおりの値を返す。
				s.mu.Lock()
				v := uint16(0)
				if len(s.stateSeq) > 0 {
					i := s.stateReads
					if i >= len(s.stateSeq) {
						i = len(s.stateSeq) - 1
					}
					v = s.stateSeq[i]
				}
				s.stateReads++
				s.mu.Unlock()
				resp = session.BuildResponse(typ, seq, []byte{byte(v >> 8), byte(v)})
			default: // レジスタ読みのつもり
				resp = session.BuildResponse(typ, seq, make([]byte, setup.Length))
			}
		case session.TypeControlOut:
			resp = session.BuildResponse(typ, seq, nil)
		case session.TypeBulkOut:
			req, err := session.ParseXferRequest(frame)
			if err != nil {
				return
			}
			s.mu.Lock()
			s.bulkOut = append(s.bulkOut, req.Data...)
			s.mu.Unlock()
			resp = session.BuildResponse(typ, seq, nil)
		case session.TypeBulkIn:
			resp = session.BuildResponse(typ, seq, bytes.Repeat([]byte{0x47}, 32768))
		case session.TypeInterruptIn:
			resp = session.BuildResponse(typ, seq, []byte{0x20, 0x00, 0x00, 0x00, 0x00, 0x00})
		default:
			continue // キャンセル等は応答しない
		}
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

func (s *fakeServer) counts() (connects, disconnects int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connects, s.disconnects
}

// skipIfUDPBlocked は、この VM のサンドボックスのように、未接続
// UDP ソケットからの送信が EPERM で塞がれている環境ではテストを
// スキップする (発見は ListenUDP + WriteToUDP で送るため、この形で
// 塞がれると実経路が使えない。sxvl 本家のラウンドトリップ系
// テストと同じ制約)。
func skipIfUDPBlocked(t *testing.T, port int) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	dst := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}
	if _, err := conn.WriteToUDP(make([]byte, 88), dst); err != nil {
		if errors.Is(err, syscall.EPERM) {
			t.Skip("この環境では未接続 UDP の送信が許可されていない")
		}
		t.Fatal(err)
	}
}

// logCapture は Options.Logf の受け口 (Open は同期的に呼ぶが、
// -race 対策に mutex で守る)。
type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (l *logCapture) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logCapture) contains(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

func TestOpenTransferCloseLifecycle(t *testing.T) {
	srv := startFakeServer(t, true)
	skipIfUDPBlocked(t, srv.port)

	logs := &logCapture{}
	d, err := Open(context.Background(), Options{
		Host: "127.0.0.1", Port: srv.port,
		VID: 0x04bb, PID: 0x053d,
		Timeout: 5 * time.Second,
		Logf:    logs.logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	// フェイクが送ったデバイス情報パケットを受け取れていること。
	if !logs.contains("デバイス情報パケットを受信") {
		t.Errorf("情報パケット受信のログがない: %v", logs.lines)
	}
	if d.deviceInfo == nil || d.deviceInfo.Serial != "H11" {
		t.Errorf("deviceInfo = %+v, want serial H11", d.deviceInfo)
	}
	if d.DevicePath() != "dev-001/011/0" {
		t.Errorf("デバイスパス = %q, want dev-001/011/0", d.DevicePath())
	}
	if d.VID() != 0x04bb || d.PID() != 0x053d {
		t.Errorf("ID = %04x:%04x, want 04bb:053d", d.VID(), d.PID())
	}
	if c, _ := srv.counts(); c != 1 {
		t.Errorf("CONNECT = %d 回, want 1", c)
	}

	// 記述子からエンドポイントが読めること (実機の並び)。
	eps, err := d.Endpoints()
	if err != nil {
		t.Fatal(err)
	}
	wantEps := []usbdev.Endpoint{
		{Address: 0x81, MaxPacket: 512},
		{Address: 0x02, MaxPacket: 512},
		{Address: 0x83, Interrupt: true, MaxPacket: 64},
		{Address: 0x84, MaxPacket: 512},
	}
	if len(eps) != len(wantEps) {
		t.Fatalf("エンドポイント = %v, want %v", eps, wantEps)
	}
	for i := range wantEps {
		if eps[i] != wantEps[i] {
			t.Errorf("エンドポイント %d = %+v, want %+v", i, eps[i], wantEps[i])
		}
	}

	// 制御 IN。
	buf := make([]byte, 2)
	n, err := d.Control(0xC0, 0xBC, 0, 0x2008, buf, 2000)
	if err != nil || n != 2 {
		t.Errorf("制御 IN: n=%d err=%v", n, err)
	}

	// バルク OUT。
	payload := bytes.Repeat([]byte{0x5A}, 1000)
	n, err = d.BulkWrite(0x02, payload, 5000)
	if err != nil || n != len(payload) {
		t.Errorf("バルク OUT: n=%d err=%v", n, err)
	}
	srv.mu.Lock()
	gotOut := append([]byte(nil), srv.bulkOut...)
	srv.mu.Unlock()
	if !bytes.Equal(gotOut, payload) {
		t.Errorf("サーバーが受けたバルク OUT が違う (%d バイト)", len(gotOut))
	}

	// ストリーム受信。
	strm, err := d.StartStream(0x81, 2, 32768, 4)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case chunk := <-strm.Chunks:
		if len(chunk) != 32768 {
			t.Errorf("塊 = %d バイト, want 32768", len(chunk))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ストリームの塊が来ない")
	}
	strm.Stop()

	// 割り込み読み。
	msg, err := d.InterruptRead(0x83, 64, 2000)
	if err != nil || len(msg) != 6 || msg[0] != 0x20 {
		t.Errorf("割り込み読み: % x, err=%v", msg, err)
	}

	// 閉じると DISCONNECT が 1 回だけ行くこと。
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if c, dc := srv.counts(); c != 1 || dc != 1 {
		t.Errorf("CONNECT/DISCONNECT = %d/%d 回, want 1/1", c, dc)
	}
}

// TestOpenFailureStillDisconnects は、CONNECT のあと TCP が開けない
// 場合に、機器を掴んだまま残さず DISCONNECT することを確かめる。
// エラーにはデバイス情報パケットの受信有無 (切り分け材料) が
// 含まれることも確かめる。フェイクは情報パケットを送るので、
// ここでは「あり」になるはず。
func TestOpenFailureStillDisconnects(t *testing.T) {
	srv := startFakeServer(t, false) // TCP は受けない
	skipIfUDPBlocked(t, srv.port)

	_, err := Open(context.Background(), Options{
		Host: "127.0.0.1", Port: srv.port,
		VID: 0x04bb, PID: 0x053d,
		Timeout: 2 * time.Second,
	})
	if err == nil {
		t.Fatal("TCP が無いのに Open が成功した")
	}
	if !strings.Contains(err.Error(), "デバイス情報パケット受信: あり") {
		t.Errorf("エラーに情報パケット受信有無がない: %v", err)
	}
	if c, dc := srv.counts(); c != 1 || dc != 1 {
		t.Errorf("CONNECT/DISCONNECT = %d/%d 回, want 1/1", c, dc)
	}
}

// shrinkCloseWaits は Close の STATE ポーリング間隔と上限を
// テスト用に縮め、戻し方を返す。
func shrinkCloseWaits(t *testing.T, interval, timeout time.Duration) {
	t.Helper()
	oldI, oldT := closeStatePollInterval, closeStateTimeout
	closeStatePollInterval, closeStateTimeout = interval, timeout
	t.Cleanup(func() { closeStatePollInterval, closeStateTimeout = oldI, oldT })
}

func openFake(t *testing.T, srv *fakeServer, logs *logCapture) *Device {
	t.Helper()
	d, err := Open(context.Background(), Options{
		Host: "127.0.0.1", Port: srv.port,
		VID: 0x04bb, PID: 0x053d,
		Timeout: 5 * time.Second,
		Logf:    logs.logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestCloseWaitsForStateIdle は、Close が DISCONNECT の前に
// STATE の 0x0011 → 0x0000 遷移を観測するまで待つことを確かめる
// (解放後の再初期化が済む前に切断しないための修正、TAIL_DIFF.md)。
func TestCloseWaitsForStateIdle(t *testing.T) {
	srv := startFakeServer(t, true)
	skipIfUDPBlocked(t, srv.port)
	srv.mu.Lock()
	srv.stateSeq = []uint16{0x0011, 0x0011, 0x0000}
	srv.mu.Unlock()
	shrinkCloseWaits(t, 20*time.Millisecond, 5*time.Second)

	logs := &logCapture{}
	d := openFake(t, srv, logs)
	start := time.Now()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Errorf("Close が %v で戻った。STATE 遷移を待っていない", elapsed)
	}
	srv.mu.Lock()
	reads := srv.stateReads
	srv.mu.Unlock()
	if reads < 3 {
		t.Errorf("STATE 読み = %d 回, want >= 3 (0x0011, 0x0011, 0x0000)", reads)
	}
	if !logs.contains("STATE 0x0011") || !logs.contains("STATE 0x0000") {
		t.Errorf("STATE 遷移のログがない: %v", logs.lines)
	}
	if c, dc := srv.counts(); c != 1 || dc != 1 {
		t.Errorf("CONNECT/DISCONNECT = %d/%d 回, want 1/1", c, dc)
	}
}

// TestCloseStateTimeoutStillDisconnects は、STATE がいつまでも
// 0x0000 に落ちなくても、Close が上限で諦めて DISCONNECT する
// (機器を掴んだまま残さない) ことを確かめる。
func TestCloseStateTimeoutStillDisconnects(t *testing.T) {
	srv := startFakeServer(t, true)
	skipIfUDPBlocked(t, srv.port)
	srv.mu.Lock()
	srv.stateSeq = []uint16{0x0011} // 最後の値を繰り返すので永遠に落ちない
	srv.mu.Unlock()
	shrinkCloseWaits(t, 20*time.Millisecond, 300*time.Millisecond)

	logs := &logCapture{}
	d := openFake(t, srv, logs)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if !logs.contains("落ちないため切断する") {
		t.Errorf("タイムアウトのログがない: %v", logs.lines)
	}
	if c, dc := srv.counts(); c != 1 || dc != 1 {
		t.Errorf("CONNECT/DISCONNECT = %d/%d 回, want 1/1", c, dc)
	}
}

// TestWaitStateIdlePollsUntilZero は waitStateIdle のポーリング
// 自体を、TCP だけのフェイク相手にこの VM でも実行して確かめる
// (Open を経由するテストは UDP の制約でここでは SKIP になる)。
// STATE が 0x0011 → 0x0011 → 0x0000 と遷移するスクリプトで、
// 3 回読んでから戻ることと、遷移がログに残ることを見る。
func TestWaitStateIdlePollsUntilZero(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	script := []uint16{0x0011, 0x0011, 0x0000}
	var mu sync.Mutex
	reads := 0
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			frame, err := readTCPRequest(conn)
			if err != nil {
				return
			}
			typ := binary.BigEndian.Uint16(frame[0:2])
			seq := binary.BigEndian.Uint16(frame[2:4])
			if typ != session.TypeControl {
				continue
			}
			_, setup, err := session.ParseControlRequest(frame)
			if err != nil {
				return
			}
			var data []byte
			if setup.Request == 0xBC && setup.Value == 0x0800 && setup.Index == 0x2008 {
				mu.Lock()
				i := reads
				if i >= len(script) {
					i = len(script) - 1
				}
				v := script[i]
				reads++
				mu.Unlock()
				data = []byte{byte(v >> 8), byte(v)}
			} else {
				data = make([]byte, setup.Length)
			}
			if _, err := conn.Write(session.BuildResponse(typ, seq, data)); err != nil {
				return
			}
		}
	}()

	mux, err := session.DialMux(ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	shrinkCloseWaits(t, 20*time.Millisecond, 5*time.Second)
	logs := &logCapture{}
	d := &Device{mux: mux, logf: logs.logf}
	d.waitStateIdle()
	mu.Lock()
	got := reads
	mu.Unlock()
	if got != 3 {
		t.Errorf("STATE 読み = %d 回, want 3", got)
	}
	if !logs.contains("STATE 0x0011") || !logs.contains("STATE 0x0000") {
		t.Errorf("STATE 遷移のログがない: %v", logs.lines)
	}
}

// TestParseDeviceAddress はデバイスパス中間の数の解釈
// (005→5、011→11、014→14、10 進) を確かめる。
func TestParseDeviceAddress(t *testing.T) {
	for path, want := range map[string]uint8{
		"dev-001/005/0": 5,
		"dev-001/011/0": 11,
		"dev-001/014/0": 14,
	} {
		got, err := ParseDeviceAddress(path)
		if err != nil || got != want {
			t.Errorf("ParseDeviceAddress(%q) = %d, %v; want %d", path, got, err, want)
		}
	}
	if _, err := ParseDeviceAddress("bogus"); err == nil {
		t.Error("ParseDeviceAddress(bogus) が成功した")
	}
}
