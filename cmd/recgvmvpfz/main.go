// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

// recgvmvpfz は I-O DATA GV-MVP/FZ・FZ-LO（Fujitsu MB86H57A）を
// Linux で使う録画コマンド。純正ファームウェアの手順を usbfs で
// 直接操作する。ファームウェアはメーカーの著作物なので同梱せず、
// 純正ドライバパッケージの gvmvpfz_idle.bin / gvmvpfz_trc.bin を
// フラグで渡す。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/musemugi1980/reccommon/isdbt"
	rects "github.com/musemugi1980/reccommon/ts"
	"recgvmvpfz/internal/mb86h57"
	"recgvmvpfz/internal/stream"
)

const usage = `使い方:
  recgvmvpfz probe  [共通]
  recgvmvpfz card   [共通]
  recgvmvpfz record --channel N [共通] [--out FILE] [--duration SEC] [--raw]
  recgvmvpfz tuner-status --host IP
                   WN-G300TVGR の内蔵チューナーのステータスを Web UI 経由で表示する
  recgvmvpfz tuner-restart --host IP [--force]
                   WN-G300TVGR の内蔵チューナーを Web UI 経由で再起動する
                   （使用中は効かないので SX Virtual Link を切断してから）

共通のフラグ:
  --device PATH    機器ファイル（/dev/bus/usb/BBB/DDD）。空なら自動で探す
  --idle-fw FILE   idle ファームウェア（既定 gvmvpfz_idle.bin）
  --trc-fw FILE    trc ファームウェア（既定 gvmvpfz_trc.bin、record のみ）
  --debug          途中経過を stderr に出す

record のフラグ:
  --channel N      物理チャンネル（必須）
  --out FILE       出力先（既定 "-" = 標準出力）
  --duration SEC   録画秒数（0 なら Ctrl-C まで）
  --raw            Contents Key による復号をしない
`

type commonFlags struct {
	device          string
	idleFW          string
	trcFW           string
	debug           bool
	skipIntSetup    bool
	shutdownVariant string
	forceFFFF       bool
}

func addCommon(fs *flag.FlagSet) *commonFlags {
	c := &commonFlags{}
	fs.StringVar(&c.device, "device", "", "機器ファイルの場所")
	fs.StringVar(&c.idleFW, "idle-fw", "", "idle ファームウェアの場所")
	fs.StringVar(&c.trcFW, "trc-fw", "", "trc ファームウェアの場所")
	fs.BoolVar(&c.debug, "debug", false, "途中経過を出す")
	fs.BoolVar(&c.skipIntSetup, "skip-interrupt-setup", false, "診断用: 認証前の割り込み一括設定を送らない")
	fs.StringVar(&c.shutdownVariant, "shutdown-variant", "", "診断用: 終了時の解放列 (scan9 / scan32 / none。空なら公式どおり)")
	fs.BoolVar(&c.forceFFFF, "force-ffff", false, "診断用: STATE 0xffff でも諦めずに認証を強行する（2026-12-18 の実験では復旧しなかった。状態観察用であり復旧手段ではない）")
	return c
}

// findPath は機器ファイルの場所と Profile を決める。
func findPath(c *commonFlags) (string, mb86h57.Profile, error) {
	if c.device != "" {
		id, err := platReadID(c.device)
		if err != nil {
			return "", mb86h57.Profile{}, err
		}
		p, ok := mb86h57.ProfileFor(id)
		if !ok {
			return "", mb86h57.Profile{}, fmt.Errorf("%s は対応機種ではない (%s)", c.device, id)
		}
		return c.device, p, nil
	}
	for _, p := range mb86h57.Profiles {
		found, err := platFind(p.ID)
		if err != nil {
			return "", mb86h57.Profile{}, err
		}
		if len(found) > 0 {
			return found[0], p, nil
		}
	}
	return "", mb86h57.Profile{}, fmt.Errorf("対応機種が見つからない（FZ / FZ-LO を接続してください）")
}

// openPath は機器ファイルを開き、インターフェースを取る。
// 実機の記述子が読めればエンドポイントはそちらを優先する。
func openPath(path string, profile mb86h57.Profile, c *commonFlags) (*rawDevice, *mb86h57.Device, error) {
	raw, err := platOpen(path)
	if err != nil {
		return nil, nil, err
	}
	if err := raw.Claim(0); err != nil {
		raw.Close()
		return nil, nil, err
	}
	dev := mb86h57.New(raw, profile)
	dev.SkipInterruptSetup = c.skipIntSetup
	dev.ShutdownVariant = c.shutdownVariant
	if eps, err := platEndpoints(raw, path); err == nil {
		dev.ApplyEndpoints(eps)
	}
	if c.debug {
		dev.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
		dev.Logf("%s (%s) EP out=0x%02x ts=0x%02x int=0x%02x",
			profile.Name, path, dev.Profile.EPOut, dev.Profile.EPTS, dev.Profile.EPInt)
	}
	return raw, dev, nil
}

// openDevice は機器を探して開く。
func openDevice(c *commonFlags) (*rawDevice, *mb86h57.Device, error) {
	path, profile, err := findPath(c)
	if err != nil {
		return nil, nil, err
	}
	return openPath(path, profile, c)
}

// ensureUsable は機器が既知の状態にいるか確かめる。
// セッション終了後しばらくするとファームがハングして STATE が
// 0xFFFF に化けることがある。USB バスリセットでは復旧しない
// （dmesg でリセット実行を確認済み）ため、抜き挿しを促す。
func ensureUsable(c *commonFlags, raw *rawDevice, dev *mb86h57.Device) (*rawDevice, *mb86h57.Device, error) {
	st, err := dev.ReadState()
	w, _ := dev.ChipWindow()
	sane := err == nil && (st == 0x0000 || st == 0x0010 || st == 0x0011 || st == 0x0001 || w == "MB8AC018")
	if sane {
		return raw, dev, nil
	}
	if c.forceFFFF {
		fmt.Fprintf(os.Stderr, "force-ffff (診断): STATE 0x%04x / window %q でも続行する\n", st, w)
		return raw, dev, nil
	}
	return nil, nil, fmt.Errorf("機器のファームウェアが応答しない状態です (STATE 0x%04x)。USB バスリセットでは復旧しないため、機器を一度抜き挿ししてください", st)
}

func loadFirmware(flagPath, defaultName string) ([]byte, error) {
	path := flagPath
	if path == "" {
		path = defaultName
	}
	fw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ファームウェア %s を読めない: %w（純正ドライバパッケージから用意してください）", path, err)
	}
	if !bytes.HasPrefix(fw, []byte("MB8AC018")) {
		return nil, fmt.Errorf("%s は MB86H57 用ファームウェアではない", path)
	}
	return fw, nil
}

// bootToIdle は firmware 投入 → Secure Auth → IDLE まで進める。
func bootToIdle(dev *mb86h57.Device, c *commonFlags) error {
	idle, err := loadFirmware(c.idleFW, "gvmvpfz_idle.bin")
	if err != nil {
		return err
	}
	st, err := dev.Boot(idle)
	if err != nil {
		return err
	}
	if st == 0x0001 {
		// 前のプロセスが TRC 状態のまま残した機器は IDLE へ戻す。
		if st, err = dev.ReturnToIdle(); err != nil {
			return err
		}
	}
	switch st {
	case 0x0010:
		if err := dev.Authenticate(); err != nil {
			return err
		}
		_, err := dev.GoIdle()
		return err
	case 0x0011:
		// IDLE でもセキュア窓は使える（retainSecureEP がその証拠）ので、
		// その場で認証し直してセッションを作り直す。
		if err := dev.Authenticate(); err != nil {
			return fmt.Errorf("IDLE 状態での再認証に失敗 (%v)。一度抜き挿ししてから実行してください", err)
		}
		return nil
	case 0xffff:
		if !c.forceFFFF {
			return fmt.Errorf("想定外の STATE 0x%04x", st)
		}
		// 診断: 公式ドライバが再起動直後の 0xffff 表示から初期化
		// (interrupt setup [03] を含む) で 0x0010 へ復帰した例がある
		// (2026-12-17 再起動キャプチャ)。Authenticate は interrupt
		// setup から始まるので、そのまま認証を強行してみる。
		if err := dev.Authenticate(); err != nil {
			return fmt.Errorf("0xffff からの認証強行に失敗: %w", err)
		}
		st2, err := dev.ReadState()
		if err != nil {
			return err
		}
		switch st2 {
		case 0x0010:
			_, err := dev.GoIdle()
			return err
		case 0x0011:
			return nil
		default:
			return fmt.Errorf("認証強行後の STATE が想定外 0x%04x", st2)
		}
	default:
		return fmt.Errorf("想定外の STATE 0x%04x", st)
	}
}

func cmdProbe(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	c := addCommon(fs)
	fs.Parse(args)
	raw, dev, err := openDevice(c)
	if err != nil {
		return err
	}
	defer raw.Close()
	fmt.Printf("機種: %s (%s)\n", dev.Profile.Name, dev.Profile.ID)
	if dev.Profile.Verified {
		fmt.Println("実機確認: 済み")
	} else {
		fmt.Println("実機確認: 未（同系機種として想定）")
	}
	if w, err := dev.ChipWindow(); err == nil {
		fmt.Printf("チップ窓 0x80000: %q\n", w)
	} else {
		fmt.Printf("チップ窓 0x80000: 読めない (%v)\n", err)
	}
	if st, err := dev.ReadState(); err == nil {
		fmt.Printf("STATE: 0x%04x\n", st)
	} else {
		fmt.Printf("STATE: 読めない (%v)\n", err)
	}
	return nil
}

func cmdCard(args []string) error {
	fs := flag.NewFlagSet("card", flag.ExitOnError)
	c := addCommon(fs)
	fs.Parse(args)
	raw, dev, err := openDevice(c)
	if err != nil {
		return err
	}
	if raw, dev, err = ensureUsable(c, raw, dev); err != nil {
		return err
	}
	defer raw.Close()
	if err := bootToIdle(dev, c); err != nil {
		return err
	}
	info, err := dev.InitBCAS()
	if err != nil {
		return err
	}
	fmt.Printf("カード ID: %d (0x%016x)\n", info.CardID, info.CardID)
	fmt.Printf("Contents Key: 取得済み（%d バイト）\n", len(dev.ContentsKey()))
	// 公式の終了処理でセッションを閉じる（IDLE からの解放）。
	dev.Shutdown()
	return nil
}

// startPeriodicPair は純正の周期セキュアコマンド対を、開始
// 直後と以後 31 秒周期で送り続ける goroutine を起こす。
// 戻り値の関数を呼ぶと止まる。各回の status は stderr に出す。
func startPeriodicPair(dev *mb86h57.Device) (stop func()) {
	done := make(chan struct{})
	started := time.Now()
	go func() {
		fire := func() {
			_, status1, status2, err := dev.PeriodicSecure()
			if err != nil {
				fmt.Fprintf(os.Stderr, "keepalive periodic +%s: 失敗: %v\n",
					time.Since(started).Round(time.Second), err)
			} else {
				fmt.Fprintf(os.Stderr, "keepalive periodic +%s: status 0x%08x / 0x%08x\n",
					time.Since(started).Round(time.Second), status1, status2)
			}
		}
		fire()
		tick := time.NewTicker(31 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				fire()
			case <-done:
				return
			}
		}
	}()
	return func() { close(done) }
}

func cmdRecord(args []string) error {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	c := addCommon(fs)
	channel := fs.Int("channel", 0, "物理チャンネル")
	freqKHz := fs.Int("freq-khz", 0, "中心周波数の直接指定 (kHz、UHF チャンネルへ変換。--channel より優先)")
	outPath := fs.String("out", "-", "出力先ファイル")
	duration := fs.Int("duration", 0, "録画秒数（0 なら Ctrl-C まで）")
	rawTS := fs.Bool("raw", false, "復号しない")
	pauseBeforeTRC := fs.Int("pause-before-trc", 0, "診断用: 選局後、TRC 投入前に待つ秒数（5 秒ごとに STATE を表示）")
	pauseAfterTRC := fs.Int("pause-after-trc", 0, "診断用: TRC 投入後、START 前に待つ秒数（5 秒ごとに STATE を表示）")
	keepalive := fs.String("keepalive", "", "診断用: 受信中に定期的に行う操作（start / bcas / bcresp / irqclear / secure1 / poll / periodic、カンマで複数指定可）")
	keepaliveInterval := fs.Int("keepalive-interval", 20, "診断用: --keepalive の間隔（秒。poll は 58ms、periodic は 31 秒で固定）")
	pidFilter := fs.Bool("pid-filter", false, "診断用: START 直後に純正と同じ PID フィルタ登録（ch27 の 42 件）を行う")
	fs.Parse(args)
	if *freqKHz > 0 {
		ch, err := isdbt.UHFChannelForFreqKHz(uint32(*freqKHz))
		if err != nil {
			return err
		}
		*channel = ch
	}
	if *channel <= 0 {
		return fmt.Errorf("--channel が必要です")
	}
	kaModes := map[string]bool{}
	for _, m := range strings.Split(*keepalive, ",") {
		if m = strings.TrimSpace(m); m != "" {
			kaModes[m] = true
		}
	}
	raw, dev, err := openDevice(c)
	if err != nil {
		return err
	}
	if raw, dev, err = ensureUsable(c, raw, dev); err != nil {
		return err
	}
	defer raw.Close()
	if err := bootToIdle(dev, c); err != nil {
		return err
	}
	if kaModes["periodic"] {
		// 診断: 純正の定常状態 (c) はアプリ起動直後から回って
		// いて、TRC 投入より前に周期が確立している。こちらも
		// IDLE 到達直後からコマンド対を 31 秒周期で送り続ける
		// （セキュア窓の競合は Device 側で直列化される）。
		stopPeriodic := startPeriodicPair(dev)
		defer stopPeriodic()
	}
	if _, err := dev.InitBCAS(); err != nil {
		return err
	}
	if err := dev.SetGPIO(); err != nil {
		return err
	}
	reg03, err := dev.InitTuner()
	if err != nil {
		return err
	}
	if reg03 != 0x80 {
		fmt.Fprintf(os.Stderr, "警告: チューナーレジスタ 0x03 = 0x%02x（想定 0x80）\n", reg03)
	}
	locked, strength, err := dev.Tune(*channel)
	if err != nil {
		return err
	}
	if !locked {
		return fmt.Errorf("ch%d にロックしない（信号強度 %d/100）", *channel, strength)
	}
	if *pauseBeforeTRC > 0 {
		// 診断: ハングのタイマーがどの段から数え始めるかを
		// 切り分けるため、選局後・TRC 投入前に STATE を見ながら待つ。
		fmt.Fprintf(os.Stderr, "診断: TRC 投入前に %d 秒待ちます\n", *pauseBeforeTRC)
		for waited := 0; waited < *pauseBeforeTRC; waited += 5 {
			time.Sleep(5 * time.Second)
			st, rerr := dev.ReadState()
			fmt.Fprintf(os.Stderr, "診断 +%ds: STATE 0x%04x (err=%v)\n", waited+5, st, rerr)
		}
	}
	trc, err := loadFirmware(c.trcFW, "gvmvpfz_trc.bin")
	if err != nil {
		return err
	}
	if _, err := dev.LoadTRC(trc); err != nil {
		return err
	}
	if *pauseAfterTRC > 0 {
		// 診断: ハングのタイマー起点が TRC 投入か START かを
		// 切り分けるため、TRC 状態のまま STATE を見ながら待つ。
		fmt.Fprintf(os.Stderr, "診断: START 前に %d 秒待ちます\n", *pauseAfterTRC)
		for waited := 0; waited < *pauseAfterTRC; waited += 5 {
			time.Sleep(5 * time.Second)
			st, rerr := dev.ReadState()
			fmt.Fprintf(os.Stderr, "診断 +%ds: STATE 0x%04x (err=%v)\n", waited+5, st, rerr)
		}
	}

	var out io.Writer = os.Stdout
	var file *os.File
	if *outPath != "-" {
		file, err = os.Create(*outPath)
		if err != nil {
			return err
		}
		defer file.Close()
		out = file
	}

	// 検証済みプローブの順序に合わせる: TS エンドポイントの
	// ハルトを解いてから START を送り、その後に受信を始める。
	_ = raw.ClearHalt(dev.Profile.EPTS)
	if c.debug {
		fmt.Fprintln(os.Stderr, "START コマンドを送ります")
	}
	if c.debug {
		// 診断: 未使用の bulk IN (0x84) に何か出ていないか。
		// EP1 の URB を投げる前なので回収競合はない。
		if b, err := raw.BulkRead(0x84, 512, 300); err == nil {
			fmt.Fprintf(os.Stderr, "診断: EP4 (TRC 後) %d バイト: % x\n", len(b), b)
		} else {
			fmt.Fprintf(os.Stderr, "診断: EP4 (TRC 後) 応答なし (%v)\n", err)
		}
	}
	if err := dev.StartStream(); err != nil {
		return err
	}
	// 終了時は StopStream ではなく、関数末尾で公式の終了処理
	// （Device.Shutdown）を呼ぶ。
	if *pidFilter {
		// 診断: 純正の定常状態 (a) を再現する。START の ACK の
		// 直後に PID フィルタ登録（0x81000 書き込み + キック）を
		// 42 件行ってから受信を始める。
		if err := dev.RegisterPIDFilter(); err != nil {
			return err
		}
		if c.debug {
			fmt.Fprintln(os.Stderr, "診断: PID フィルタを登録しました")
		}
	}
	if c.debug {
		if b, err := raw.BulkRead(0x84, 512, 300); err == nil {
			fmt.Fprintf(os.Stderr, "診断: EP4 (START 後) %d バイト: % x\n", len(b), b)
		} else {
			fmt.Fprintf(os.Stderr, "診断: EP4 (START 後) 応答なし (%v)\n", err)
		}
	}
	if c.debug {
		fmt.Fprintln(os.Stderr, "USB ストリームを開始します")
	}
	strm, err := raw.StartStream(dev.Profile.EPTS, 12, 32768, 128)
	if err != nil {
		return err
	}
	defer strm.Stop()

	var dec *stream.Decryptor
	if !*rawTS {
		dec, err = stream.NewDecryptor(dev.ContentsKey())
		if err != nil {
			return err
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)
	var deadline <-chan time.Time
	if *duration > 0 {
		t := time.NewTimer(time.Duration(*duration) * time.Second)
		defer t.Stop()
		deadline = t.C
	}
	fmt.Fprintf(os.Stderr, "録画中: ch%d（強度 %d/100）\n", *channel, strength)
	var total, received int64
	pz := &rects.Packetizer{}
	// 20 秒ごとに信号強度を読む。純正ソフトが表示用に読むのと
	// 同じ操作で、機器側のウォッチドッグ対策も兼ねる。
	// あわせて受信量の経過を出す（止まった時点が見えるように）。
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	started := time.Now()
	// 診断: keep-alive 候補は専用の間隔で打つ。どれも制御転送
	// だけで、受信中の URB 回収と競合しない形にしてある
	// （START は ACK を読まない）。
	secureFired := false
	var kaCh <-chan time.Time
	if kaModes["start"] || kaModes["bcas"] || kaModes["bcresp"] || kaModes["irqclear"] || kaModes["secure1"] {
		kaTick := time.NewTicker(time.Duration(*keepaliveInterval) * time.Second)
		defer kaTick.Stop()
		kaCh = kaTick.C
	}
	// 純正の定常状態 (b): 状態ポーリングを約 58ms 周期で回す。
	var pollCh <-chan time.Time
	if kaModes["poll"] {
		pollTick := time.NewTicker(58 * time.Millisecond)
		defer pollTick.Stop()
		pollCh = pollTick.C
	}
	var pollCtr uint32
loop:
	for {
		select {
		case <-pollCh:
			if _, ctr, err := dev.PollStatus(); err == nil {
				pollCtr = ctr
			}
		case <-kaCh:
			if kaModes["start"] {
				if err := dev.SendStartNoAck(); err == nil && c.debug {
					fmt.Fprintln(os.Stderr, "keepalive: START を再送しました")
				}
			}
			if kaModes["bcas"] {
				if b, err := dev.ReadBCASState(); err == nil && c.debug {
					fmt.Fprintf(os.Stderr, "keepalive: BCAS_STATE % x\n", b)
				}
			}
			if kaModes["irqclear"] {
				if err := dev.ClearAllInterrupts(); err == nil && c.debug {
					st, _ := dev.ReadState()
					fmt.Fprintf(os.Stderr, "keepalive +%s: IRQ を全クリア（STATE 0x%04x）\n",
						time.Since(started).Round(time.Second), st)
				}
			}
			if kaModes["secure1"] {
				// 診断: 受信開始 30 秒後に 1 回だけ retainSecureEP
				// を呼び直す。EP3 の ACK 待ちが受信 URB の回収と
				// 競合しうるので、結果の解釈では終了報告の
				// ReapError の有無もあわせて見る。
				if !secureFired && time.Since(started) >= 30*time.Second {
					secureFired = true
					if err := dev.RetainSecureEP(); err != nil {
						fmt.Fprintf(os.Stderr, "keepalive: retainSecureEP 失敗: %v\n", err)
					} else if c.debug {
						fmt.Fprintln(os.Stderr, "keepalive: retainSecureEP を再実行しました")
					}
				}
			}
			if kaModes["bcresp"] {
				// 応答が溜まっているときだけ読み出す（制御転送
				// のみで URB 回収と競合しない）。
				if b, err := dev.ReadBCASState(); err == nil && len(b) >= 1 && (b[0]>>4)&0x0F == 3 {
					if resp, err := dev.GetBCASResponse(); err == nil && c.debug {
						n := len(resp)
						if n > 16 {
							n = 16
						}
						fmt.Fprintf(os.Stderr, "keepalive: B-CAS 応答 %d バイト: % x\n", len(resp), resp[:n])
					}
				}
			}
		case <-tick.C:
			if s, err := dev.SignalStrength(); err == nil {
				strength = s
			}
			if c.debug {
				st, _ := dev.ReadState()
				irq, _ := dev.ReadIRQStatus()
				extra := ""
				if kaModes["poll"] {
					extra = fmt.Sprintf("、0x82010 0x%08x", pollCtr)
				}
				fmt.Fprintf(os.Stderr, "経過 %s: 受信 %d バイト（強度 %d/100、STATE 0x%04x、IRQ 0x%04x%s）\n",
					time.Since(started).Round(time.Second), received, strength, st, irq, extra)
			}
		case chunk, ok := <-strm.Chunks:
			if !ok {
				break loop
			}
			received += int64(len(chunk))
			pz.Write(chunk)
			for {
				pkt := pz.Next()
				if pkt == nil {
					break
				}
				if dec != nil {
					dec.Decrypt(pkt)
				}
				if _, err := out.Write(pkt); err != nil {
					return fmt.Errorf("出力に書けない: %w", err)
				}
				total += int64(len(pkt))
			}
		case <-sig:
			break loop
		case <-deadline:
			break loop
		}
	}
	fmt.Fprintf(os.Stderr, "終了: %d バイト（受信 %d バイト、URB エラー %d、捨てた塊 %d）\n",
		total, received, strm.Errors, strm.Dropped)
	if strm.ReapError != nil {
		fmt.Fprintf(os.Stderr, "受信の回収が失敗していました: %v\n", strm.ReapError)
	}
	// 公式の終了処理でセッションを閉じる（2 段階停止 → IDLE
	// → セキュアリソースの解放）。これをしないとプロセス
	// 終了後にファームウェアが応答しなくなる（STATE 0xffff）。
	//
	// 公式ドライバはストリームを読み続けながら停止させる
	// （スキャンの終了では、停止コマンドの前後に機器側
	// バッファの TS が流れ出ている）。こちらは v1〜v8 まで
	// 受信を止めてから終了処理に入っていたため、機器側の
	// DMA が詰まって状態遷移が完了しなかった可能性がある。
	// 終了処理の間は受信を回したままにする（Chunks は
	// 読み手がいなければ Stream 側で捨てられる）。
	dev.Shutdown()
	strm.Stop()
	if c.debug {
		// 診断: ストリームを止めてから EP3 に残っている自発
		// メッセージを回収する。受信中に読むと usbfs の URB
		// 回収が競合するので、必ず停止後に行う。
		for i := 0; i < 16; i++ {
			msg := dev.GetAck(300)
			if len(msg) == 0 {
				break
			}
			fmt.Fprintf(os.Stderr, "EP3 残留 %d: % x\n", i, msg)
		}
	}
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "probe":
		err = cmdProbe(os.Args[2:])
	case "card":
		err = cmdCard(os.Args[2:])
	case "record":
		err = cmdRecord(os.Args[2:])
	case "tuner-status":
		err = runTunerStatus(os.Args[2:])
	case "tuner-restart":
		err = runTunerRestart(os.Args[2:])
	case "-h", "--help", "help":
		fmt.Fprint(os.Stderr, usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "知らないサブコマンドです: %s\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "エラー: %v\n", err)
		os.Exit(1)
	}
}
