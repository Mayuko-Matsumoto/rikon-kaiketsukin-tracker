package domain

import (
	"errors"
	"math"
	"time"
)

// PaymentStatus は月次支払いの状態を表す。
type PaymentStatus string

const (
	PaymentStatusPending  PaymentStatus = "PENDING"
	PaymentStatusReported PaymentStatus = "REPORTED"
	PaymentStatusPaid     PaymentStatus = "PAID"
	PaymentStatusOverdue  PaymentStatus = "OVERDUE"
)

var (
	// ErrInvalidPrincipal は予定請求元本が 0 以下の場合のエラー。
	ErrInvalidPrincipal = errors.New("expected principal must be > 0")
	// ErrNegativeLateFee は発生遅延損害金に負数が指定された場合のエラー。
	ErrNegativeLateFee = errors.New("accrued late fee must be >= 0")
	// ErrNegativePaidAmount は累計支払額に負数が指定された場合のエラー。
	ErrNegativePaidAmount = errors.New("total paid amount must be >= 0")
	// ErrBillingAmountOverflow は元本と遅延損害金の合計が int64 を超過した場合のエラー。
	ErrBillingAmountOverflow = errors.New("total billing amount overflows int64")
)

// AppropriationResult は法定充当（①遅延損害金 → ②元本）の計算結果と次回ステータスを保持する。
type AppropriationResult struct {
	LateFeePaidAmount        int64
	PrincipalPaidAmount      int64
	RemainingLateFeeAmount   int64
	RemainingPrincipalAmount int64
	TotalBillingAmount       int64
	RemainingBillingAmount   int64
	OverpaidAmount           int64
	NextStatus               PaymentStatus
}

// ApplyPayment は民法第489条（法定充当）に基づき、累計入金額を「①遅延損害金 → ②元本」の順で充当し、
// 各残額と完済判定後のステータスを返す。
// 遅延損害金と元本がともに完済した場合のみ PaymentStatusPaid を返し、残額がある場合は期日内なら PENDING、
// 法的支払期限（legalDueDate）超過後なら OVERDUE を返す。
func ApplyPayment(expectedPrincipal, accruedLateFee, totalPaidAmount int64, legalDueDate, now time.Time) (AppropriationResult, error) {
	// 1. バリデーション
	if expectedPrincipal <= 0 {
		return AppropriationResult{}, ErrInvalidPrincipal
	}
	if accruedLateFee < 0 {
		return AppropriationResult{}, ErrNegativeLateFee
	}
	if totalPaidAmount < 0 {
		return AppropriationResult{}, ErrNegativePaidAmount
	}
	if legalDueDate.IsZero() || now.IsZero() {
		return AppropriationResult{}, ErrZeroTime
	}
	if expectedPrincipal > math.MaxInt64-accruedLateFee {
		return AppropriationResult{}, ErrBillingAmountOverflow
	}

	// 2. ① 遅延損害金への充当
	lateFeePaid := min(totalPaidAmount, accruedLateFee)
	afterLateFee := totalPaidAmount - lateFeePaid

	// 3. ② 元本への充当
	principalPaid := min(afterLateFee, expectedPrincipal)
	overpaid := afterLateFee - principalPaid

	// 4. 各残額・合計請求額の算出
	remainingLateFee := accruedLateFee - lateFeePaid
	remainingPrincipal := expectedPrincipal - principalPaid
	totalBilling := expectedPrincipal + accruedLateFee
	remainingBilling := remainingLateFee + remainingPrincipal

	// 5. ステータス判定（完済時のみ PAID、未払残額ありは法的期限との比較で PENDING / OVERDUE）
	dueDay, nowDay := normalizeCalendarDays(legalDueDate, now)
	var nextStatus PaymentStatus
	switch {
	case remainingBilling == 0:
		nextStatus = PaymentStatusPaid
	case nowDay.After(dueDay):
		nextStatus = PaymentStatusOverdue
	default:
		nextStatus = PaymentStatusPending
	}

	return AppropriationResult{
		LateFeePaidAmount:        lateFeePaid,
		PrincipalPaidAmount:      principalPaid,
		RemainingLateFeeAmount:   remainingLateFee,
		RemainingPrincipalAmount: remainingPrincipal,
		TotalBillingAmount:       totalBilling,
		RemainingBillingAmount:   remainingBilling,
		OverpaidAmount:           overpaid,
		NextStatus:               nextStatus,
	}, nil
}
