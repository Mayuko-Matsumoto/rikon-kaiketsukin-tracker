package service

import (
	"fmt"
	"math"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
)

// paymentBillingSnapshot はある時点（now）における支払レコードの損害金・未払元本・残額の計算スナップショット。
// SummaryService と PaymentService で完全に同一の計算式を共有するために使用する。
type paymentBillingSnapshot struct {
	PrincipalPaidAmount      int64
	RemainingPrincipalAmount int64
	LateFeePaidAmount        int64
	UnpaidLateFeeAmount      int64
	TotalLateFeeAmount       int64
	TotalBillingAmount       int64
	RemainingBillingAmount   int64
	OverdueDays              int
	EffectiveStatus          domain.PaymentStatus
}

const secondsPerDay int64 = 86400

// overdueDaysSince は法的支払期限（JST 日付）から now（JST 換算）までの経過暦日数を返す。
// 期限以内であれば 0 を返す。
func overdueDaysSince(legalDueJST, now time.Time) (int, error) {
	if legalDueJST.IsZero() || now.IsZero() {
		return 0, domain.ErrZeroTime
	}
	nowInJST := now.In(jstLocation)
	dueDay := time.Date(legalDueJST.Year(), legalDueJST.Month(), legalDueJST.Day(), 0, 0, 0, 0, time.UTC)
	nowDay := time.Date(nowInJST.Year(), nowInJST.Month(), nowInJST.Day(), 0, 0, 0, 0, time.UTC)
	if !nowDay.After(dueDay) {
		return 0, nil
	}
	return int((nowDay.Unix() - dueDay.Unix()) / secondsPerDay), nil
}

func calculatePaymentBilling(
	rec repository.PaymentRecord,
	annualRateBps int64,
	now time.Time,
) (paymentBillingSnapshot, error) {
	if rec.LateFeePaidAmount < 0 || rec.PrincipalPaidAmount < 0 || rec.PaidAmount < 0 {
		return paymentBillingSnapshot{}, domain.ErrNegativePaidAmount
	}
	if rec.LateFeeCarryoverAmount < 0 {
		return paymentBillingSnapshot{}, domain.ErrNegativeLateFee
	}

	legalDueJST := toJSTDate(rec.LegalDueDate)

	if rec.Status == domain.PaymentStatusPaid {
		if rec.ExpectedAmount > math.MaxInt64-rec.LateFeePaidAmount {
			return paymentBillingSnapshot{}, domain.ErrBillingAmountOverflow
		}
		return paymentBillingSnapshot{
			PrincipalPaidAmount:      rec.ExpectedAmount,
			RemainingPrincipalAmount: 0,
			LateFeePaidAmount:        rec.LateFeePaidAmount,
			UnpaidLateFeeAmount:      0,
			TotalLateFeeAmount:       rec.LateFeePaidAmount,
			TotalBillingAmount:       rec.ExpectedAmount + rec.LateFeePaidAmount,
			RemainingBillingAmount:   0,
			OverdueDays:              0,
			EffectiveStatus:          domain.PaymentStatusPaid,
		}, nil
	}

	principalPaid := min(rec.PrincipalPaidAmount, rec.ExpectedAmount)
	unpaidPrincipal := rec.ExpectedAmount - principalPaid

	// 延滞日数は損害金計算とは分離し、法的支払期限（legal_due_date）からの JST 暦日数差を直接算出する
	overdueDays, err := overdueDaysSince(legalDueJST, now)
	if err != nil {
		return paymentBillingSnapshot{}, fmt.Errorf("calculate overdue days: %w", err)
	}

	// 遅延損害金の起算日は「法的支払期限」と「前回承認日（JST）」の新しい方とする。
	// 前回承認時に未払のまま残った損害金は late_fee_carryover_amount として引き継ぐため、
	// 元本充当の有無・分割承認の回数にかかわらず1本の計算式で未払損害金を正確に算出できる。
	accrualBase := legalDueJST
	if rec.ApprovedAt != nil {
		approvedDay := toJSTDate(rec.ApprovedAt.In(jstLocation))
		if approvedDay.After(accrualBase) {
			accrualBase = approvedDay
		}
	}

	additionalLateFee, _, err := domain.CalculateLateFee(
		unpaidPrincipal,
		annualRateBps,
		accrualBase,
		now,
	)
	if err != nil {
		return paymentBillingSnapshot{}, fmt.Errorf("calculate additional late fee: %w", err)
	}
	if rec.LateFeeCarryoverAmount > math.MaxInt64-additionalLateFee {
		return paymentBillingSnapshot{}, domain.ErrLateFeeOverflow
	}
	unpaidLateFee := rec.LateFeeCarryoverAmount + additionalLateFee

	if rec.LateFeePaidAmount > math.MaxInt64-unpaidLateFee {
		return paymentBillingSnapshot{}, domain.ErrLateFeeOverflow
	}
	totalLateFee := rec.LateFeePaidAmount + unpaidLateFee

	if unpaidPrincipal > math.MaxInt64-unpaidLateFee || rec.ExpectedAmount > math.MaxInt64-totalLateFee {
		return paymentBillingSnapshot{}, domain.ErrBillingAmountOverflow
	}
	remainingBilling := unpaidPrincipal + unpaidLateFee
	totalBilling := rec.ExpectedAmount + totalLateFee

	effectiveStatus := rec.Status
	if rec.Status != domain.PaymentStatusReported {
		switch {
		case remainingBilling == 0:
			effectiveStatus = domain.PaymentStatusPaid
		case overdueDays > 0:
			effectiveStatus = domain.PaymentStatusOverdue
		default:
			effectiveStatus = domain.PaymentStatusPending
		}
	}

	return paymentBillingSnapshot{
		PrincipalPaidAmount:      principalPaid,
		RemainingPrincipalAmount: unpaidPrincipal,
		LateFeePaidAmount:        rec.LateFeePaidAmount,
		UnpaidLateFeeAmount:      unpaidLateFee,
		TotalLateFeeAmount:       totalLateFee,
		TotalBillingAmount:       totalBilling,
		RemainingBillingAmount:   remainingBilling,
		OverdueDays:              overdueDays,
		EffectiveStatus:          effectiveStatus,
	}, nil
}
