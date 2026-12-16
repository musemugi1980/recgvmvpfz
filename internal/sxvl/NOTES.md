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

## このリポジトリ側で追加したもの

- `session/mux.go` — 複数の転送を同時に投げられる多重化クライアント
  `Mux`。sxvl 側の `Conn` は 1 転送ずつしか扱えないが、recgvmvpfz は
  TS 受信を回しながら制御転送 (周期セキュアコマンド対・信号強度
  ポーリング) と割り込み読みを並行して行うため、公式クライアントと
  同じく連番で応答を照合する受け手が要る。
- バックエンド本体は `internal/sxvldev` (このディレクトリの外)。
