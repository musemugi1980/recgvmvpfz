// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

// Package sxvldev は SX Virtual Link (SXUPTP) 越しの USB 機器を、
// usbfs.Device (Linux) / winusb.Device (Windows) と同じ表面で開く
// バックエンド。WN-G300TVGR の内蔵チューナー GV-DTX051 を、
// LAN 越しに Linux から駆動するために使う。
//
// 開くときの流れは公式クライアントのキャプチャ (sxvl プロジェクトの
// capture/CONNECT_FINDINGS.md) の再現:
// 発見 (ユニキャスト) → 自側 UDP 19540 にバインドしたソケットで
// JCP 機器一覧 → EXEC SCANNER CONNECT: → デバイス情報パケット
// (1024 バイト) の到着を待つ → TCP 19540 セッション (リスナが
// 開くまでリトライ) → キープアライブ (KA) をセッション中維持。
// サーバーは EXEC の約 300ms 後に情報パケットをクライアントの
// UDP 19540 へ送り、その直後に TCP を開くため、バインド無し・
// 待ち無しでは TCP が connection refused になる (2026-12-17 に
// LAN 内のマシン から実機で確認した失敗の修正)。
// 閉じるときは EXEC SCANNER DISCONNECT: を必ず送り、機器を
// 掴んだまま残さない。
package sxvldev

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"recgvmvpfz/internal/sxvl/discovery"
	"recgvmvpfz/internal/sxvl/jcp"
	"recgvmvpfz/internal/sxvl/session"
	"recgvmvpfz/internal/usbdev"
)

const (
	// defaultKAPort は EXEC CONNECT の "LT" で知らせるサーバー側
	// キープアライブポート。公式クライアントのキャプチャ値。
	defaultKAPort = 49235
	// KA の間隔と初回までの遅延 (公式クライアントの実測どおり)。
	kaInterval = 8 * time.Second
	kaDelay    = 1 * time.Second
	// infoWaitTimeout は EXEC CONNECT 後にデバイス情報パケットを
	// 待つ上限。実機では約 300ms で届く。
	infoWaitTimeout = 3 * time.Second
	// tcpDialBudget は TCP 19540 へのダイヤルをリトライする上限。
	// サーバーのリスナは情報パケット送信後に開く。
	tcpDialBudget = 3 * time.Second
	// closeSettle は Close で DISCONNECT を送る前に置く静定待ち。
	// 実機では、ファームウェアを起動したセッション (card / record)
	// の終了直後に DISCONNECT すると、次回 probe で STATE 0xffff
	// (ファームウェア無応答) になっていることが繰り返し起きた
	// (probe だけのセッションでは起きない)。サーバーは切断の
	// たびに機器を再列挙しているらしく (デバイスパスが接続ごとに
	// 005→011→015→017 と変わる)、セッション解放 (3,1) の直後に
	// その再列挙 (USB リセット相当) が当たるとファームウェア側の
	// 後始末が完了しない、というのが現時点の仮説。KA を生かした
	// まま少し待ってから DISCONNECT する (sxvl の
	// capture/OURS_ANALYSIS.md 参照)。
	closeSettle = time.Second
)

// Close で DISCONNECT の前に STATE (レジスタ 0x82008) が健全な
// IDLE = 0x0000 に落ちるまで待つポーリングのパラメータ。
// 公式クライアントは録画後も SXVL セッションを張ったままにし、
// 解放後のファームウェア再初期化 (Shutdown の最後の STATE 読みは
// 0x0011 で、0x0000 への遷移はその後に起きる) を時間切れなく
// 待っている。自前は起動セッションのたびに切断するので、その
// 遷移が済む前に再列挙が当たるのが 0xffff 化の本命候補であり、
// ここで遷移完了を観測してから切断する (sxvl の
// capture/TAIL_DIFF.md 参照)。テストから差し替えられるよう var。
var (
	closeStatePollInterval = 250 * time.Millisecond
	closeStateTimeout      = 15 * time.Second
)

// Options は Open の指定。
type Options struct {
	// Host は機器サーバーの IP (または名前)。必須。
	Host string
	// DevicePath は対象のデバイスパス (例 "dev-001/011/0")。
	// 空なら VID/PID に一致する機器を探す。
	DevicePath string
	// VID / PID は DevicePath が空のときの対象。両方 0 なら一覧の先頭。
	VID, PID uint16
	// Port は発見 / JCP / TCP 共通のポート。0 なら 19540。
	Port int
	// Timeout は発見・JCP・TCP 接続の期限。0 なら 10 秒。
	Timeout time.Duration
	// Logf は途中経過の出力先 (nil なら何も出さない)。
	Logf func(format string, args ...any)
}

// Device は SXVL 越しに開いた USB 機器 1 台ぶん。
// mb86h57.Transport を満たし、usbfs.Device と同じ表面
// (Claim / Close / BulkRead / StartStream / Endpoints) を持つ。
type Device struct {
	host      string
	serverIP  net.IP
	path      string // デバイスパス (例 "dev-001/011/0")
	devAddr   uint8  // パス中間の数 (10 進)
	vid, pid  uint16
	serverRec *discovery.ServerRecord
	jcpDevice *jcp.Device

	claim       *jcp.Claim
	jcpClient   *jcp.Client
	scannerArgs jcp.ScannerArgs
	logf        func(format string, args ...any)
	// deviceInfo は EXEC CONNECT 後に届いたデバイス情報パケット
	// (届かなかったら nil)。
	deviceInfo *jcp.DeviceInfo

	mux *session.Mux

	kaConn *net.UDPConn
	kaDest *net.UDPAddr
	kaDone chan struct{}
	kaWG   sync.WaitGroup

	epsOnce sync.Once
	eps     []usbdev.Endpoint
	epsErr  error

	closeOnce sync.Once
	closeErr  error
}

func (o *Options) withDefaults() {
	if o.Port == 0 {
		o.Port = session.DefaultPort
	}
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Second
	}
}

// ParseDeviceAddress はデバイスパス (例 "dev-001/011/0") の中間の
// 数を 10 進で解釈し、転送フレームのデバイスアドレスバイトにする
// (sxvl の BULK_FINDINGS §3: 005→0x05、014→0x0e の相関で確定)。
func ParseDeviceAddress(path string) (uint8, error) {
	parts := strings.Split(path, "/")
	if len(parts) != 3 {
		return 0, fmt.Errorf("デバイスパス %q の形が違う", path)
	}
	n, err := strconv.ParseUint(parts[1], 10, 8)
	if err != nil {
		return 0, fmt.Errorf("デバイスパス %q の中間の数が読めない: %w", path, err)
	}
	return uint8(n), nil
}

// Open は機器サーバーへ接続し、対象機器を確保して SXUPTP
// セッションを張る。途中で失敗したら、確保済みの場合は必ず
// DISCONNECT を送ってから戻る。
func Open(ctx context.Context, o Options) (*Device, error) {
	o.withDefaults()
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	serverIP, err := resolveIPv4(o.Host)
	if err != nil {
		return nil, err
	}

	// 発見 (ユニキャスト) でサーバーの MAC を得る。
	dctx, cancel := context.WithTimeout(ctx, o.Timeout)
	res, err := discovery.Discover(dctx, discovery.Options{
		Targets: []string{serverIP.String()},
		Port:    o.Port,
	})
	cancel()
	if err != nil {
		return nil, fmt.Errorf("sxvl: %v を発見できない: %w", serverIP, err)
	}
	var rec *discovery.ServerRecord
	for _, r := range res.Records {
		if r.IP.Equal(serverIP) {
			rec = r
			break
		}
		if rec == nil {
			rec = r
		}
	}
	if rec == nil {
		return nil, fmt.Errorf("sxvl: %v から発見応答がない", serverIP)
	}
	logf("sxvl: server %s (%s, %s) mac %v", rec.Name, rec.Model, rec.Version, rec.MAC)

	// JCP は公式クライアントと同じく、自側 UDP 19540 にバインド
	// したソケットから話す。サーバーは EXEC CONNECT のあと、この
	// ポートへデバイス情報パケットを送ってくる (sxvl の
	// internal/sxvl/jcp/claim.go 参照)。19540 が使用中なら
	// DialClaim がその旨のエラーにする。
	claim, err := jcp.DialClaim(serverIP, o.Port, o.Timeout)
	if err != nil {
		return nil, fmt.Errorf("sxvl: JCP へ接続できない: %w", err)
	}
	clientIP := claim.ClientIP()
	d := &Device{
		host:      o.Host,
		serverIP:  serverIP,
		serverRec: rec,
		claim:     claim,
		jcpClient: claim.Client,
		kaDone:    make(chan struct{}),
		logf:      logf,
	}
	cleanup := func() {
		_ = claim.Close()
		if d.kaConn != nil {
			_ = d.kaConn.Close()
		}
	}

	devices, err := d.jcpClient.GetUSBDeviceList()
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("sxvl: %v の機器一覧を取れない: %w", serverIP, err)
	}
	dev := pickDevice(devices, o)
	if dev == nil {
		cleanup()
		return nil, fmt.Errorf("sxvl: %v に対象機器がない (%d 台が一覧にある)", serverIP, len(devices))
	}
	d.jcpDevice = dev
	d.path = dev.Path
	d.vid, d.pid = dev.VID, dev.PID
	devAddr, err := ParseDeviceAddress(dev.Path)
	if err != nil {
		cleanup()
		return nil, err
	}
	d.devAddr = devAddr
	logf("sxvl: device %s %q %04x:%04x serial %q (in use by %v)",
		dev.Path, dev.Name, dev.VID, dev.PID, dev.Serial, dev.InUseBy)

	// KA 用の自側ソケット (送信元はエフェメラル、公式クライアントと同じ)。
	kaConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("sxvl: キープアライブのソケットを開けない: %w", err)
	}
	d.kaConn = kaConn
	d.kaDest = &net.UDPAddr{IP: serverIP, Port: defaultKAPort}
	d.scannerArgs = jcp.ScannerArgs{
		ServerMAC:     rec.MAC,
		ClientIP:      clientIP,
		DevicePath:    dev.Path,
		KeepAlivePort: defaultKAPort,
	}

	if _, err := d.jcpClient.ScannerConnect(d.scannerArgs); err != nil {
		cleanup()
		return nil, fmt.Errorf("sxvl: EXEC SCANNER CONNECT に失敗: %w", err)
	}
	// ここからは確保済み。失敗したら必ず DISCONNECT する。
	d.kaWG.Add(1)
	go d.keepAliveLoop()

	// サーバーがデバイス情報パケット (1024 バイト) を自側 UDP
	// 19540 へ送ってくるのを待つ。実機では約 300ms で届き、
	// サーバーはその後に TCP リスナを開く。届かなくても致命的
	// にはしないが、TCP が開けないときの切り分け材料として
	// 受信有無をログとエラーに残す。
	info, ierr := claim.WaitDeviceInfo(infoWaitTimeout)
	switch {
	case ierr != nil:
		logf("sxvl: デバイス情報パケットを解釈できない (続行する): %v", ierr)
	case info != nil:
		d.deviceInfo = info
		logf("sxvl: デバイス情報パケットを受信 (serial %q)", info.Serial)
	default:
		logf("sxvl: デバイス情報パケットは来なかった (TCP 接続を試みる)")
	}

	mux, err := session.DialMuxRetry(net.JoinHostPort(serverIP.String(), strconv.Itoa(o.Port)), o.Timeout, tcpDialBudget)
	if err != nil {
		d.disconnect()
		cleanup()
		gotInfo := "なし"
		if d.deviceInfo != nil {
			gotInfo = "あり"
		}
		return nil, fmt.Errorf("sxvl: TCP セッションを開けない (デバイス情報パケット受信: %s): %w", gotInfo, err)
	}
	mux.SetDeviceAddress(devAddr)
	d.mux = mux
	return d, nil
}

// pickDevice は一覧から対象を選ぶ: パス一致 → VID/PID 一致 →
// (VID/PID 未指定なら) 先頭。
func pickDevice(devices []*jcp.Device, o Options) *jcp.Device {
	if o.DevicePath != "" {
		for _, dev := range devices {
			if dev.Path == o.DevicePath {
				return dev
			}
		}
		return nil
	}
	if o.VID != 0 || o.PID != 0 {
		for _, dev := range devices {
			if dev.VID == o.VID && dev.PID == o.PID {
				return dev
			}
		}
		return nil
	}
	if len(devices) > 0 {
		return devices[0]
	}
	return nil
}

func resolveIPv4(host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return ip4, nil
		}
		return nil, fmt.Errorf("sxvl: %q は IPv4 ではない", host)
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("sxvl: %q を解決できない", host)
	}
	for _, ip := range ips {
		if ip4 := ip.To4(); ip4 != nil {
			return ip4, nil
		}
	}
	return nil, fmt.Errorf("sxvl: %q に IPv4 アドレスがない", host)
}

// keepAliveLoop は KA フレームを送り続ける。サーバーからのエコーは
// 別 goroutine で読み捨てる (ソケットの受け口が詰まらないように)。
func (d *Device) keepAliveLoop() {
	defer d.kaWG.Done()
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := d.kaConn.ReadFromUDP(buf); err != nil {
				return // ソケットが閉じられた
			}
		}
	}()
	frame := jcp.BuildKeepAliveFrame(d.path)
	send := func() {
		_, _ = d.kaConn.WriteToUDP(frame, d.kaDest)
	}
	timer := time.NewTimer(kaDelay)
	defer timer.Stop()
	for {
		select {
		case <-d.kaDone:
			return
		case <-timer.C:
			send()
			timer.Reset(kaInterval)
		}
	}
}

// disconnect は EXEC SCANNER DISCONNECT: を送る (Close と、
// Open の失敗時の後片付けの両方から使う)。
func (d *Device) disconnect() error {
	close(d.kaDone)
	_, err := d.jcpClient.ScannerDisconnect(d.scannerArgs)
	d.kaWG.Wait()
	return err
}

// Path は "sxvl://<host>/<デバイスパス>" 形式の識別子 (ログ用)。
func (d *Device) Path() string {
	return fmt.Sprintf("sxvl://%s/%s", d.serverIP, d.path)
}

// DevicePath はサーバー上のデバイスパス。
func (d *Device) DevicePath() string { return d.path }

// ServerName は発見で得たサーバー名。
func (d *Device) ServerName() string { return d.serverRec.Name }

// VID / PID は JCP の機器一覧で報告された対象機器の ID。
func (d *Device) VID() uint16 { return d.vid }
func (d *Device) PID() uint16 { return d.pid }

// Claim は SXVL では Open で確保済みなので何もしない
// (usbfs との表面の互換のためにある)。
func (d *Device) Claim(number uint32) error { return nil }

// readState は STATE レジスタ (0x82008) を制御読みで読む
// (mb86h57.ReadState と同じエンコーディング: ベンダ要求 0xBC、
// wValue = (reg>>8)&0xF00 = 0x0800、wIndex = reg&0xFFFF = 0x2008、
// 戻りは big-endian 16 ビット)。
func (d *Device) readState() (uint16, error) {
	buf := make([]byte, 2)
	n, err := d.Control(0xC0, 0xBC, 0x0800, 0x2008, buf, 2000)
	if err != nil {
		return 0, err
	}
	if n < 2 {
		return 0, errors.New("sxvl: STATE の読みが短い")
	}
	return uint16(buf[0])<<8 | uint16(buf[1]), nil
}

// waitStateIdle は STATE が 0x0000 (健全な IDLE) に落ちるまで
// ポーリングする。セキュアセッション解放 (3,1) の直後、
// ファームウェアは再初期化の途中 (STATE 0x0011) にあり、その
// 完了前に DISCONNECT の再列挙が当たるのが終了後 0xffff 化の
// 本命候補 (TAIL_DIFF.md)。ここで遷移の完了を観測してから
// 切断する。読みが失敗する間も「まだ落ちていない」として待ち、
// closeStateTimeout を過ぎたら諦めて切断に進む (機器を掴んだ
// ままにはしない)。KA はこの間も生きている。
func (d *Device) waitStateIdle() {
	deadline := time.Now().Add(closeStateTimeout)
	var last uint16
	seen := false
	for {
		st, err := d.readState()
		if err == nil {
			if !seen || st != last {
				d.logf("sxvl: close: STATE 0x%04x", st)
				last, seen = st, true
			}
			if st == 0x0000 {
				return
			}
		}
		if time.Now().After(deadline) {
			if seen {
				d.logf("sxvl: close: STATE 0x%04x のまま %v 待ったが 0x0000 に落ちないため切断する",
					last, closeStateTimeout)
			} else {
				d.logf("sxvl: close: STATE を読めないまま %v 待ったため切断する",
					closeStateTimeout)
			}
			return
		}
		time.Sleep(closeStatePollInterval)
	}
}

// Close はセッションを閉じる: STATE が健全な IDLE に落ちるのを
// 待ってから静定待ちを置き、KA を止め、EXEC DISCONNECT を送り、
// TCP とソケットを閉じる。公式クライアントと同じく、
// DISCONNECT の直後に TCP を閉じる順序にする。
func (d *Device) Close() error {
	d.closeOnce.Do(func() {
		if d.mux != nil {
			// セッションを張った場合のみ、ファームウェア側の
			// 後始末 (解放後の再初期化) が済むのを STATE で
			// 確認してから切断する (waitStateIdle、closeSettle)。
			d.waitStateIdle()
			time.Sleep(closeSettle)
		}
		err := d.disconnect()
		if d.mux != nil {
			_ = d.mux.Close()
		}
		if d.kaConn != nil {
			_ = d.kaConn.Close()
		}
		_ = d.claim.Close()
		d.closeErr = err
	})
	return d.closeErr
}

func msTimeout(timeoutMS uint32) time.Duration {
	if timeoutMS == 0 {
		return 5 * time.Second // winusb の Control と同じ既定
	}
	return time.Duration(timeoutMS) * time.Millisecond
}

// wrapErr は session の期限切れを usbdev.ErrTimeout に翻訳する。
func wrapErr(err error) error {
	if errors.Is(err, session.ErrTimeout) {
		return fmt.Errorf("sxvl: %w", usbdev.ErrTimeout)
	}
	return err
}

// Control は制御転送を 1 回行う。requestType の bit 7 が立っていれば
// data に受け取る (IN)、そうでなければ data を送る (OUT)。
func (d *Device) Control(requestType, request byte, value, index uint16, data []byte, timeoutMS uint32) (int, error) {
	if len(data) > 0xffff {
		return 0, errors.New("制御転送のデータが長すぎる")
	}
	setup := session.Setup{
		RequestType: requestType, Request: request,
		Value: value, Index: index, Length: uint16(len(data)),
	}
	timeout := msTimeout(timeoutMS)
	if requestType&0x80 != 0 {
		resp, err := d.mux.ControlTransfer(setup, timeout)
		if err != nil {
			return 0, wrapErr(err)
		}
		return copy(data, resp), nil
	}
	if _, err := d.mux.ControlOut(setup, data, timeout); err != nil {
		return 0, wrapErr(err)
	}
	return len(data), nil
}

// BulkWrite はバルク OUT エンドポイントへ data を書く。
// 塊分けと ack 待ちは session.Mux 側で行う。
func (d *Device) BulkWrite(endpoint uint8, data []byte, timeoutMS uint32) (int, error) {
	if err := d.mux.BulkWrite(endpoint, data, msTimeout(timeoutMS)); err != nil {
		return 0, wrapErr(err)
	}
	return len(data), nil
}

// BulkRead はバルク IN エンドポイントから 1 回だけ読む (単発確認用)。
func (d *Device) BulkRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	resp, err := d.mux.BulkRead(endpoint, uint32(length), msTimeout(timeoutMS))
	if err != nil {
		return nil, wrapErr(err)
	}
	return resp, nil
}

// InterruptRead は割り込み IN エンドポイントから最大 length バイト読む。
// 期限までに何も来なければ usbdev.ErrTimeout を返す (Mux 側で
// 対象転送のキャンセルフレームを送って打ち切る)。
func (d *Device) InterruptRead(endpoint uint8, length int, timeoutMS uint32) ([]byte, error) {
	resp, err := d.mux.InterruptRead(endpoint, uint32(length), msTimeout(timeoutMS))
	if err != nil {
		return nil, wrapErr(err)
	}
	return resp, nil
}

// ClearHalt は標準リクエスト CLEAR_FEATURE (ENDPOINT_HALT) の
// 制御 OUT 転送でエンドポイントの停止を解く。SXUPTP には専用の
// フレームは無く、通常の制御転送としてサーバーへ流す
// (実機での効果は未検証。呼び出し側はどちらにせよ失敗を無視する)。
func (d *Device) ClearHalt(endpoint uint8) error {
	setup := session.Setup{
		RequestType: 0x02, Request: 0x01, // CLEAR_FEATURE
		Value: 0, Index: uint16(endpoint), Length: 0,
	}
	_, err := d.mux.ControlOut(setup, nil, 2*time.Second)
	return wrapErr(err)
}

// Endpoints はコンフィギュレーション記述子から、最初の
// インターフェースのエンドポイントを返す。記述子の出どころは
// EXEC CONNECT 後に届いたデバイス情報パケットを正とする
// (サーバー自身が列挙用に用意したもので、実機では TCP 列挙で
// 取れる記述子と一致することを CONNECT_FINDINGS.md §3 で確認
// 済み)。情報パケットが無い・読めない場合のみ、公式クライアント
// の列挙と同じく TCP セッション越しの GET_DESCRIPTOR に
// フォールバックする。失敗したら呼び出し側は Profile の既定値に
// フォールバックする。
func (d *Device) Endpoints() ([]usbdev.Endpoint, error) {
	d.epsOnce.Do(func() {
		d.eps, d.epsErr = d.readEndpoints()
	})
	return d.eps, d.epsErr
}

func (d *Device) readEndpoints() ([]usbdev.Endpoint, error) {
	if d.deviceInfo != nil && len(d.deviceInfo.ConfigDescriptor) > 0 {
		if eps, err := parseConfigEndpoints(d.deviceInfo.ConfigDescriptor); err == nil {
			return eps, nil
		}
	}
	head, err := d.mux.ControlTransfer(session.Setup{
		RequestType: 0x80, Request: 0x06, Value: 0x0200, Index: 0, Length: 9,
	}, 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("sxvl: コンフィギュレーション記述子を取れない: %w", err)
	}
	if len(head) < 3 || head[1] != 2 {
		return nil, errors.New("sxvl: コンフィギュレーション記述子の形が違う")
	}
	total := int(head[2])
	full := head
	if total > len(head) {
		full, err = d.mux.ControlTransfer(session.Setup{
			RequestType: 0x80, Request: 0x06, Value: 0x0200, Index: 0, Length: uint16(total),
		}, 5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("sxvl: コンフィギュレーション記述子を取れない: %w", err)
		}
	}
	return parseConfigEndpoints(full)
}

// parseConfigEndpoints はコンフィギュレーション記述子の列から、
// 最初のインターフェースのエンドポイントを抜く
// (usbfs.ReadEndpoints と同じ歩き方)。
func parseConfigEndpoints(raw []byte) ([]usbdev.Endpoint, error) {
	var eps []usbdev.Endpoint
	seenInterface := false
	for off := 0; off+2 <= len(raw); {
		l, typ := int(raw[off]), raw[off+1]
		if l < 2 || off+l > len(raw) {
			break
		}
		switch typ {
		case 4: // インターフェース記述子
			if seenInterface {
				return eps, nil // 最初のインターフェースだけ
			}
			seenInterface = true
		case 5: // エンドポイント記述子
			if seenInterface && l >= 7 {
				eps = append(eps, usbdev.Endpoint{
					Address:   raw[off+2],
					Interrupt: raw[off+3]&0x03 == 0x03,
					MaxPacket: int(raw[off+4]) | int(raw[off+5])<<8,
				})
			}
		}
		off += l
	}
	if len(eps) == 0 {
		return nil, errors.New("sxvl: エンドポイントが見つからない")
	}
	return eps, nil
}
