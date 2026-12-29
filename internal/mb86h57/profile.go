// SPDX-License-Identifier: MIT
// Copyright (c) 2026 musemugi1980

package mb86h57

import "github.com/musemugi1980/reccommon/usbdev"

// Profile は機種ごとの USB ID とエンドポイントの既定値。
// 開いたあと実機の記述子が読めれば、そちらを優先する（device.go）。
type Profile struct {
	Name     string
	ID       usbdev.ID
	Verified bool // 実機で受信まで確認済みか
	EPOut    uint8
	EPTS     uint8
	EPInt    uint8
}

// Profiles は対応機種の一覧。FZ 系は同じ基板（TAYGETA-2、
// MB86H57A + Sony MJ111）で、ファームウェアも小売 FZ のパッケージの
// ものが FZ-LO / FZ-WH で動くことを確認済み（2026-12-13）。
// 小売 FZ も実機で全手順（認証→B-CAS→選局→受信→復号→終了処理）
// を確認済み（2026-12-16）。導出される AES 鍵は 3 機種とも同一。
// GV-DTX051 は WN-G300TVGR 内蔵チューナーの USB ID で、純正ドライバ
// gvdtx051.sys が gvmvpfz.sys と同一ビルド（名前文字列のみ差）、
// ファームウェア4本もバイト同一と確認済み（2026-12-15、
// TUNER_ACCESS_REVIEW.md）。実機の記述子も取得済みで、エンドポイントは
// FZ 系の値と一致（0x02 OUT / 0x81 IN / 0x83 IN 64B、ほかに未使用の
// 0x84 IN がある）。全手順（認証→B-CAS→選局→受信→復号→終了処理）を
// 実機確認済み（2026-12-19、ch27 30 秒録画 + ffprobe）。
// なお card のセッション終了後に別プロセスで再認証すると CER_START が
// status 1 で拒否される（1 電源サイクル = 1 セッション。FZ 系と同様）。
// GV-M2TV は Mac 専用機種で、本ツールの純正プロトコルの出典
// (sh1ma/wanimochi-tv) の対象機種そのもの。エンドポイント構成は
// FZ 系と一致し (0x02 OUT / 0x81 IN / 0x83 IN 64B、未使用の 0x84 IN)、
// FZ 用の idle / trc ファームウェアがそのまま動くことを実機確認済み
// (2026-12-29、card でカード ID・Contents Key 取得、ch27 30 秒録画
// 276,785 パケット・TEI 0・復号済み・連続性エラー 0)。
var Profiles = []Profile{
	{Name: "GV-MVP/FZ-LO", ID: usbdev.ID{Vendor: 0x04bb, Product: 0x053e},
		Verified: true, EPOut: 0x02, EPTS: 0x81, EPInt: 0x83},
	{Name: "GV-MVP/FZ", ID: usbdev.ID{Vendor: 0x04bb, Product: 0x0533},
		Verified: true, EPOut: 0x02, EPTS: 0x81, EPInt: 0x83},
	{Name: "GV-MVP/FZ/WH", ID: usbdev.ID{Vendor: 0x04bb, Product: 0x0539},
		Verified: true, EPOut: 0x02, EPTS: 0x81, EPInt: 0x83},
	{Name: "GV-DTX051", ID: usbdev.ID{Vendor: 0x04bb, Product: 0x053d},
		Verified: true, EPOut: 0x02, EPTS: 0x81, EPInt: 0x83},
	{Name: "GV-M2TV", ID: usbdev.ID{Vendor: 0x04bb, Product: 0x053a},
		Verified: true, EPOut: 0x02, EPTS: 0x81, EPInt: 0x83},
}

// ProfileFor は USB ID に対応する Profile を返す。
func ProfileFor(id usbdev.ID) (Profile, bool) {
	for _, p := range Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}
