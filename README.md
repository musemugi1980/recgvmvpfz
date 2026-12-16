# recgvmvpfz

I-O DATA の USB テレビチューナー GV-MVP/FZ・FZ/WH・FZ-LO を Linux で使う、地上波の録画コマンドです。
Go だけで書いた 1 つのバイナリで、cgo・libusb を使わず、Linux の `usbfs` で機器を直接操作します。

中の SoC（Fujitsu MB86H57A）の純正ファームウェアの手順をそのまま話します:
ファームウェア投入 → Secure Auth（証明書チャレンジ + AES セッション）→ B-CAS 初期化 →
選局 → TRC ファームウェア投入 → EP1 から TS を受け、Contents Key で復号して書き出します。
放送の MULTI2 解除は機器内部で B-CAS カードと直接行われるため、ホスト側で ECM は扱いません。

## 対応機種

| 機種 | USB ID | 放送波 | B-CAS | 実機確認 |
|---|---|---|---|---|
| I-O DATA GV-MVP/FZ-LO | `04bb:053e` | 地デジ + 1seg（1 チューナー） | mini B-CAS（裏面スロット） | **済み**（2026-12-12、ch27 受信・復号・ffprobe まで） |
| I-O DATA GV-MVP/FZ/WH | `04bb:0539` | 地デジ + 1seg（1 チューナー） | mini B-CAS（裏面スロット） | **済み**（2026-12-13。導出される AES 鍵は FZ-LO と同一 = シードはファミリー共通） |
| I-O DATA GV-MVP/FZ | `04bb:0533` | 地デジ + 1seg（1 チューナー） | mini B-CAS（裏面スロット） | **済み**（2026-12-16、90 秒録画 + ffprobe + 終了処理まで。導出鍵も他 2 機種と同一） |

FZ-LO はロジテック LAN-W300NDTV ルータ同梱向けの FZ 派生機種で、「PC では使用できない」と
されていたモデルです。基板は小売 FZ と同じ TAYGETA-2（MB86H57A + Sony MJ111）で、
小売 FZ の純正ファームウェアがそのまま動きます。エンドポイント構成は実機の記述子を
読んで合わせるので、機種ごとの構成差があっても吸収できます。

## 参考にしたプロジェクト

- [sh1ma/wanimochi-tv](https://github.com/sh1ma/wanimochi-tv)（GV-M2TV 用、macOS）: 純正プロトコルの出典。MB86H57/H58 + MJ111 の同系機種で、Secure Auth・B-CAS 中継・TRC 投入・TS 復号の手順はこれの写しです
- [waya0125/recgvmvp](https://github.com/waya0125/recgvmvp) / rechz2w: コマンドの形と usbfs の実装の手本
- [soralis0912/MB8AC031-CFW](https://github.com/soralis0912/MB8AC031-CFW): カスタムファームウェア経路（本ツールは使いません）

## 必要なもの

- 純正ドライバパッケージ（サポートソフト Ver.1.08 `gvmvpfz108.exe`）に入っているファームウェア 2 本
  - `gvmvpfz_idle.bin`（232,000 バイト）
  - `gvmvpfz_trc.bin`（834,944 バイト）
  - ファームウェアはメーカーの著作物なので、このリポジトリには含めていません
- mini B-CAS カード（本体裏面のスロットへ）
- アンテナ

## ビルド

```bash
go build -o recgvmvpfz ./cmd/recgvmvpfz
go test ./...
```

## Windows 版（WinUSB バックエンド、ブランチ feature/winusb-backend）

機器アクセス層は OS ごとに分かれていて、Linux は usbfs、
Windows は WinUSB（`internal/winusb`、cgo / libusb なしで
winusb.dll を直接呼ぶ）を使います。プロトコル本体は共通です。

```bat
go build -o recgvmvpfz.exe ./cmd/recgvmvpfz
```

前提と注意:

- 対象機器には **WinUSB ドライバが割り当たっていること**。
  純正ドライバ（gvmvpfz.sys）が掴んでいる機器は開けません。
  Zadig で WinUSB に付け替えるか、WinUSB 用 INF で割り当てて
  ください（その個体では mAgicTV は使えなくなります）
- `--device` にはデバイスインターフェースのパス
  （`\\?\usb#vid_04bb&pid_0533#...` の形）を渡します。
  省略時は VID/PID で自動探索します
- 状態: 実機確認済み（2026-12-16、Windows PC 直挿しの
  GV-MVP/FZ で probe が窓 `MB8AC018` / STATE 0x0000 を取得。
  列挙・オープン・エンドポイント取得・制御転送まで確認。
  録画の一連は未確認）

## SX Virtual Link バックエンド（ブランチ feature/sxvl-backend）

WN-G300TVGR の内蔵チューナー（GV-DTX051）を、USB 直結ではなく
LAN 越しに使うためのバックエンド（`internal/sxvldev`）。
`--sxvl <WN-G300TVGR の IP>` を付けると、probe / card / record が
SXUPTP（SX Virtual Link）プロトコルで機器サーバー越しに動きます。

```bash
./recgvmvpfz probe --sxvl 192.0.2.199
./recgvmvpfz record --channel 27 --out rec.ts --sxvl 192.0.2.199 --device dev-001/011/0
```

前提と注意:

- `--device` はこの場合、サーバー上のデバイスパス
  （`dev-001/011/0` の形。再起動や再接続で変わる）を指します。
  省略時は GV-DTX051（04bb:053d）を機器一覧から探します
- 接続中はキープアライブ（KA）を維持し、終了時は必ず
  EXEC DISCONNECT を送って機器を解放します。公式クライアント
  （SX Virtual Link）が同じ機器を掴んでいる間は使えません
- プロトコル実装は単独プロジェクト sxvl から取り込んだもの
  （`internal/sxvl/`、経緯は `internal/sxvl/NOTES.md`）
- 状態: 実装と単体テストまで。**実機 end-to-end は未確認**
  （LAN 内のマシン など LAN 内のマシンで確認予定）

## 使い方

```text
recgvmvpfz probe  [共通]
recgvmvpfz card   [共通]
recgvmvpfz record --channel N [共通] [--out FILE] [--duration SEC] [--raw]
recgvmvpfz tuner-status --host IP
                   WN-G300TVGR の内蔵チューナー (GV-DTX051) のステータスを
                   Web UI 経由で表示する（有効（待機中）/ 有効（使用中）/ 無効）
recgvmvpfz tuner-restart --host IP [--force]
                   WN-G300TVGR の内蔵チューナー (GV-DTX051) を Web UI 経由で
                   再起動する。ハング時の復旧用。使用中 (SX Virtual Link 接続中)
                   は効かないため、切断してから実行する（--force で強制送信）

共通のフラグ:
  --device PATH    機器ファイル（/dev/bus/usb/BBB/DDD）。空なら自動で探す
  --sxvl HOST      SX Virtual Link の機器サーバー（WN-G300TVGR の IP）。
                   指定時は USB の代わりに LAN 越しに接続する
  --idle-fw FILE   idle ファームウェア（既定 gvmvpfz_idle.bin）
  --trc-fw FILE    trc ファームウェア（既定 gvmvpfz_trc.bin、record のみ）
  --debug          途中経過を stderr に出す

record のフラグ:
  --channel N      物理チャンネル（必須）
  --out FILE       出力先（既定 "-" = 標準出力）
  --duration SEC   録画秒数（0 なら Ctrl-C まで）
  --raw            Contents Key による復号をしない

診断用のフラグ（record）:
  --keepalive MODES  受信中の定常動作（poll = 公式の 58ms ポーリング、
                     periodic = 約 31 秒ごとのセキュアコマンド対、
                     カンマで複数指定可）
  --pid-filter       START 直後に純正と同じ PID フィルタ登録を行う
  --skip-interrupt-setup  認証前の割り込み一括設定を送らない
```

**長時間録画の注意**: セッション維持に必要な周期セキュアコマンド対は、
現在は診断フラグ `--keepalive poll,periodic` の中にあります。約 60 秒を
超える録画では付けないとファームウェアがハングして受信が止まります
（標準動作への組み込みは未実施）。

### 実行例

```bash
# 機器の確認（ファームウェア不要）
sudo ./recgvmvpfz probe

# B-CAS カードの確認（idle ファームウェアを送って初期化する）
sudo ./recgvmvpfz card --idle-fw /path/to/gvmvpfz_idle.bin

# ch27 を 60 秒録画（長時間録画に必要な定常動作フラグ付き）
sudo ./recgvmvpfz record --channel 27 --duration 60 --out rec.ts \
  --idle-fw /path/to/gvmvpfz_idle.bin --trc-fw /path/to/gvmvpfz_trc.bin \
  --pid-filter --keepalive poll,periodic --debug
```

機器の権限が要るので `sudo` か udev ルールで `/dev/bus/usb` へのアクセスを許可してください。

## 実機確認の結果（FZ-LO、2026-12-12）

Python プローブで段階的に確認した内容を Go に移植しました。テストには実機プローブの
出力（鍵導出、B-CAS コマンドの暗号文、TS 復号）をゴールデンベクタとして入れています。

- 挿した直後の LO ファームウェアが 0xBC レジスタ読みに応答し、0x80000 窓に `MB8AC018`
- 小売 FZ の `gvmvpfz_idle.bin` を投入すると STATE `0x0000 → 0x0010`（Secure）
- Secure Auth 通過（secure_version 0x01、password index 3）→ IDLE `0x0011`
- B-CAS 初期化（INT/IDI 中継）と retainSecureEP で Contents Key を取得
- MJ111 が ch27 に約 500 ms でロック、信号強度 32/100
- TRC ファームウェア投入後に EP1 から約 1.96 MB/s で TS が流れ、
  Contents Key で復号したサンプルを ffprobe が完全な放送 TS として認識
  （Program 1024: mpeg2video 1440x1080、AAC 48 kHz、ARIB 字幕。1seg の Program 1408 も含む）
- **Go バイナリの record を実機で確認（2026-12-12）**: 1 プロセスで
  boot → 認証 → B-CAS → 選局 → TRC → 受信 → 復号まで通し、10 秒で
  17,792,884 バイト（受信 17,793,024 バイト、URB エラー 0、欠落 0）。
  ffprobe の結果は Python 版の検証と一致
- **長時間録画を確認（2026-12-15）**: 当初は受信が約 62 秒で無言で
  止まっていた（ファームウェアの CPU ハング）。公式 Windows
  キャプチャと純正ドライバ `gvmvpfz.sys` の静的解析から、約 31 秒
  ごとのセキュアコマンド対とそのパラメータ導出
  （`SHA1(cmd1 応答平文[16:48] ‖ magicNumber ‖ uint32be(counter))`、
  counter は認証後に 1 から開始）を特定して実装。FZ-LO で 180 秒、
  **FZ/WH で 30 分（3,511,255,040 バイト、URB エラー 0）の完走**を
  確認し、ffprobe でも TS が切れ目なく続いていることを確認した
- **終了処理を確認（2026-12-15）**: 公式の終了シーケンス（解放 →
  受信を回したまま 2 段階停止 → IDLE → 解放）を実装し、両実機で
  健全な IDLE（STATE `0x0011`）へ戻ることを確認した

機器の癖:

- **1 回の電源投入 = 1 セッション**。正規の終了処理でセッションを
  解放すると、機器は健全な IDLE のまま残るが、その電源サイクル内
  では再認証できない（CER_START が status 1 で拒否される。再武装
  コマンドは存在しないことを純正ドライバの解析で確認済み）。
  次の録画の前に機器を抜き挿ししてください
- 終了処理をせずにプロセスが終わると、残ったセッションが数分
  以内にハングして STATE が `0xFFFF` になります。USB バス
  リセットでは復旧せず、健全な状態から実行しても悪化します。
  復旧は抜き挿しのみです

未確認: FZ-LO の 30 分録画（180 秒まで確認済み）、
1seg だけを取り出す方法、周期対の標準動作への組み込み、
Windows 版での録画の一連（probe までは実機確認済み）。

## ライセンス

MIT
