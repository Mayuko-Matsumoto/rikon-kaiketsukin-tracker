package domain

import (
	"errors"
	"math/big"
	"time"
)

const (
	daysPerYear   int64 = 365
	rateScaleBps  int64 = 10000 // 年利 NUMERIC(5,4) を整数化する倍率（例: 14.60% = 1460）
	secondsPerDay int64 = 86400
)

var (
	// ErrNegativePrincipal は未払元本に負数が指定された場合のエラー。
	ErrNegativePrincipal = errors.New("unpaid principal must be >= 0")
	// ErrInvalidRate は年利率（万分率）が 0〜10000 の範囲外の場合のエラー。
	ErrInvalidRate = errors.New("annual rate (bps) must be between 0 and 10000")
	// ErrZeroTime は基準日または現在日にゼロ値の time.Time が指定された場合のエラー。
	ErrZeroTime = errors.New("date must not be zero")
	// ErrLateFeeOverflow は算出した遅延損害金が int64 の表現範囲を超えた場合のエラー。
	ErrLateFeeOverflow = errors.New("calculated late fee overflows int64")
)

// normalizeCalendarDays は now を legalDueDate のタイムゾーンに揃えたうえで、
// 両者のカレンダー日付（年月日のみ・UTC 00:00:00）を返す。
func normalizeCalendarDays(legalDueDate, now time.Time) (dueDay, nowDay time.Time) {
	nowInDueLoc := now.In(legalDueDate.Location())

	dueY, dueM, dueD := legalDueDate.Date()
	nowY, nowM, nowD := nowInDueLoc.Date()

	dueDay = time.Date(dueY, dueM, dueD, 0, 0, 0, 0, time.UTC)
	nowDay = time.Date(nowY, nowM, nowD, 0, 0, 0, 0, time.UTC)
	return dueDay, nowDay
}

// CalculateLateFee は法的支払期限（legalDueDate）を基準に、延滞日数と遅延損害金（1円未満切り捨て）を算出する。
// 浮動小数点誤差を防ぐため、年利率は万分率（例：年14.60% = 1460）の整数で受け取り、整数演算で計算する。
// 日数差は legalDueDate のタイムゾーンに now を合わせたうえでカレンダー日付（年月日）単位で算出する。
func CalculateLateFee(unpaidPrincipal int64, annualRateBps int64, legalDueDate, now time.Time) (int64, int, error) {
	// 1. バリデーション
	if unpaidPrincipal < 0 {
		return 0, 0, ErrNegativePrincipal
	}
	if annualRateBps < 0 || annualRateBps > rateScaleBps {
		return 0, 0, ErrInvalidRate
	}
	if legalDueDate.IsZero() || now.IsZero() {
		return 0, 0, ErrZeroTime
	}

	// 2. 日付の正規化（now を legalDueDate のタイムゾーンに揃えてから年月日のみの UTC 00:00:00 に変換）
	dueDay, nowDay := normalizeCalendarDays(legalDueDate, now)

	// 3. 延滞判定：期日以内 または 未払元本が 0 円なら延滞なし
	if !nowDay.After(dueDay) || unpaidPrincipal == 0 {
		return 0, 0, nil
	}

	// 4. 延滞日数の算出（Unix秒差分で292年オーバーフローを回避）
	overdueDays64 := (nowDay.Unix() - dueDay.Unix()) / secondsPerDay

	// 5. 遅延損害金の整数演算（math/big.Int で中間乗算のオーバーフローを防止、1円未満切り捨て）
	//    lateFee = (unpaidPrincipal * annualRateBps * overdueDays) / (365 * 10000)
	numerator := big.NewInt(unpaidPrincipal)
	numerator.Mul(numerator, big.NewInt(annualRateBps))
	numerator.Mul(numerator, big.NewInt(overdueDays64))

	denominator := big.NewInt(daysPerYear * rateScaleBps)
	lateFeeBig := new(big.Int).Quo(numerator, denominator)
	if !lateFeeBig.IsInt64() {
		return 0, 0, ErrLateFeeOverflow
	}

	return lateFeeBig.Int64(), int(overdueDays64), nil
}
