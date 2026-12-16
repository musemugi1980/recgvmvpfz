# internal/sxvl — sxvl プロジェクトからの取り込み

このディレクトリの `discovery` / `jcp` / `session` パッケージは、
SX Virtual Link (SXUPTP) クライアントの単独プロジェクト
**sxvl** (musemugi1980/sxvl、ローカルでは `~/workspace/sxvl`) の
`internal/discovery`・`internal/jcp`・`internal/session` を
取り込んだもの。取り込み時点の sxvl HEAD は `56de613`
(2026-12-17、M3 完了時点)。

## なぜ取り込み (vendor) なのか

- sxvl 側のパッケージは `sxvl/internal/...` にあり、Go の internal
  ルールで他モジュール (recgvmvpfz) からは import できない。
  replace ディレクティブでもこの制限は回避できない。
- recgvmvpfz は将来ユーザーが公開する予定で、兄弟ディレクトリへの
  相対 replace は公開後のビルドを壊す。
- そのため、ビルド再現性 (この VM でも LAN 内のマシン でも単独で
  build できる) を優先して取り込みを選んだ。プロトコル仕様の
  正本は sxvl 側の `capture/FINDINGS.md` / `CONNECT_FINDINGS.md` /
  `BULK_FINDINGS.md` で、フレーミングを変えるときは sxvl 側と
  両方を直すこと。

取り込んだファイルは import パス以外、sxvl 側と同一 (テストの
フィクスチャ含む)。

## 2026-12-17 の追随 (TCP refused 修正)

LAN 内のマシン からの実機 probe が TCP 19540 connection refused で
失敗した件の修正を、sxvl 本家の作業ツリーから取り込んだ:

- `jcp/deviceinfo.go` — デバイス情報パケット (1024 バイト) の
  パース/構築。ワードスワップされた記述子を正規形に戻す。
- `jcp/claim.go` — `Claim`: 自側 UDP 19540 にバインドした JCP
  クライアント + `WaitDeviceInfo`。サーバーは EXEC CONNECT の
  約 300ms 後に情報パケットをクライアントの UDP 19540 へ送り、
  その後に TCP リスナを開くとみられるため、この姿勢が要る。
- `session` の `dialTCP` / `DialRetry` — TCP ダイヤルのリトライ
  (200ms 間隔)。`session/mux.go` の `DialMuxRetry` もこれを使う。
- バックエンド (`internal/sxvldev`) は Open で Claim を使い、
  情報パケット受信 → DialMuxRetry の順に進む。エンドポイントは
  情報パケットの記述子を正とし、GET_DESCRIPTOR は予備。

## このリポジトリ側で追加したもの

- `session/mux.go` — 複数の転送を同時に投げられる多重化クライアント
  `Mux`。sxvl 側の `Conn` は 1 転送ずつしか扱えないが、recgvmvpfz は
  TS 受信を回しながら制御転送 (周期セキュアコマンド対・信号強度
  ポーリング) と割り込み読みを並行して行うため、公式クライアントと
  同じく連番で応答を照合する受け手が要る。
- バックエンド本体は `internal/sxvldev` (このディレクトリの外)。

## 2026-12-17 の追随 (受信 0 バイト / 終了後 0xffff の修正)

自前クライアントの録画キャプチャ (sxvl 側 `capture/OURS_ANALYSIS.md`)
の解析で、ワイヤ上の振る舞いが公式クライアントと違う箇所が
特定できたため、このリポジトリ側で直した (Mux と sxvldev は
元々こちら側の追加で、sxvl 本家には対応する変更はない。
本家の `Conn.BulkRead` は最初から期限なしで待つ実装):

- `session/mux.go` — `BulkReadContext` を追加。context で取り消すと
  対象のキャンセルフレームを 1 回送って `ErrCanceled` を返す。
- `internal/sxvldev/stream.go` — ストリーム受信を「バルク IN
  1 本ピンポン・期限なし」に変更。以前の「12 本同時 + 1 秒期限で
  キャンセル→投げ直し」は実機で受信 0 バイトの再現条件だった。
- `internal/sxvldev/sxvldev.go` — Close で DISCONNECT の前に
  1 秒の静定待ち (closeSettle) を入れた。終了後 STATE 0xffff の
  仮説 (解放直後のサーバー側再列挙との競合) への対策で、
  実機での効果は未検証。
