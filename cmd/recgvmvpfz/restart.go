package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// WN-G300TVGR の Web UI 経由で内蔵 TV チューナー (GV-DTX051) を
// 扱うサブコマンド群 (tuner-status / tuner-restart)。
//
// 管理画面の TV チューナー設定ページ (netusb_tv.htm) 内の状態変数
// st が、チューナーの有効/無効 (state: 0=有効, 1=無効) と使用中か
// どうか (time: 1=使用中) を持つ。画面のステータス表示はこの
// 2 値から決まる。「再起動」ボタンはフォーム POST で
// againStartButton=1 を送るだけだが、使用中 (time=1) の間は
// サーバー側でも再起動が効かないことを実機で確認済み。
// radioEnable の現在値も state から決まる (有効なら 1)。

var tunerStateRe = regexp.MustCompile(`state:"(\d+)",time:"(\d+)"`)

// parseTunerState は netusb_tv.htm の本文から st の state/time を取る。
func parseTunerState(page string) (state, time string, ok bool) {
	m := tunerStateRe.FindStringSubmatch(page)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// radioEnableValue は st.state から POST すべき radioEnable を決める。
func radioEnableValue(state string) string {
	if state == "1" {
		return "0"
	}
	return "1"
}

// tunerStatusLabel は st の 2 値から管理画面のステータス表示を再現する。
func tunerStatusLabel(state, inUse string) string {
	if state == "1" {
		return "無効"
	}
	if inUse == "1" {
		return "有効（使用中）"
	}
	return "有効（待機中）"
}

// fetchTunerState は netusb_tv.htm を取得して st の 2 値を返す。
func fetchTunerState(client *http.Client, host string) (state, inUse string, err error) {
	resp, err := client.Get("http://" + host + "/netusb_tv.htm")
	if err != nil {
		return "", "", fmt.Errorf("チューナー設定ページを取得できない: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", fmt.Errorf("チューナー設定ページを読めない: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("チューナー設定ページが HTTP %d を返した", resp.StatusCode)
	}
	state, inUse, ok := parseTunerState(string(body))
	if !ok {
		return "", "", fmt.Errorf("ページからチューナーの状態を読めなかった（WN-G300TVGR の画面ではない可能性）")
	}
	return state, inUse, nil
}

func runTunerStatus(args []string) error {
	fs := flag.NewFlagSet("tuner-status", flag.ExitOnError)
	host := fs.String("host", "", "WN-G300TVGR の IP アドレス（必須）")
	fs.Parse(args)
	if *host == "" {
		return fmt.Errorf("--host に WN-G300TVGR の IP アドレスを指定してください")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	state, inUse, err := fetchTunerState(client, *host)
	if err != nil {
		return err
	}
	fmt.Printf("WN-G300TVGR (%s) の TV チューナー\n", *host)
	fmt.Printf("  種類: 地上デジタル波TVチューナー (GV-DTX051)\n")
	fmt.Printf("  ステータス: %s\n", tunerStatusLabel(state, inUse))
	return nil
}

func runTunerRestart(args []string) error {
	fs := flag.NewFlagSet("tuner-restart", flag.ExitOnError)
	host := fs.String("host", "", "WN-G300TVGR の IP アドレス（必須）")
	force := fs.Bool("force", false, "使用中でも再起動 POST を送る")
	fs.Parse(args)
	if *host == "" {
		return fmt.Errorf("--host に WN-G300TVGR の IP アドレスを指定してください")
	}
	base := "http://" + *host + "/netusb_tv.htm"
	client := &http.Client{Timeout: 15 * time.Second}

	state, inUse, err := fetchTunerState(client, *host)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "現在のステータス: %s\n", tunerStatusLabel(state, inUse))
	if state == "1" {
		fmt.Fprintln(os.Stderr, "注意: TV チューナーは現在「無効」になっています")
	}
	if inUse == "1" && !*force {
		return fmt.Errorf("TV チューナーの使用中のため再起動できません。SX Virtual Link を切断してから実行してください（--force で強制送信できます）")
	}

	form := url.Values{
		"page":             {"netusbtv"},
		"selectNumber":     {""},
		"againStartButton": {"1"},
		"radioEnable":      {radioEnableValue(state)},
	}
	preq, err := http.NewRequest(http.MethodPost, base, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	presp, err := client.Do(preq)
	if err != nil {
		return fmt.Errorf("再起動 POST に失敗: %w", err)
	}
	io.Copy(io.Discard, presp.Body)
	presp.Body.Close()
	if presp.StatusCode != http.StatusOK {
		return fmt.Errorf("再起動 POST が HTTP %d を返した", presp.StatusCode)
	}
	fmt.Fprintf(os.Stderr, "TV チューナーの再起動を要求しました (%s)\n", *host)
	fmt.Fprintln(os.Stderr, "数十秒待ってから SX Virtual Link を再接続し、probe で STATE 0x0000 に戻ったことを確認してください")
	return nil
}
