package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

type stubContractRepo struct {
	contract repository.ContractRecord
	payments []repository.PaymentRecord
	err      error
}

func (s stubContractRepo) GetContractWithPayments(context.Context, string) (repository.ContractRecord, []repository.PaymentRecord, error) {
	if s.err != nil {
		return repository.ContractRecord{}, nil, s.err
	}
	return s.contract, s.payments, nil
}

func strPtr(s string) *string {
	return &s
}

func TestSummaryService_GetContractSummary(t *testing.T) {
	t.Parallel()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	baseContract := repository.ContractRecord{
		ID:                "c1a2b3c4-0000-4000-8000-000000000001",
		Title:             "離婚解決金分割支払合意（令和8年3月〜令和9年10月）",
		TotalAmount:       2000000,
		MonthlyAmount:     100000,
		LateFeeRateBps:    1460,
		TotalInstallments: 20,
		StartDate:         time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC),
	}

	t.Run("設計書2.1章相当: 8回完済＋第9回が延滞3日目＋report_note返却＋payments降順", func(t *testing.T) {
		t.Parallel()

		reportedAt := time.Date(2026, time.October, 31, 18, 0, 0, 0, jst)
		approvedAt := time.Date(2026, time.October, 31, 19, 0, 0, 0, jst)

		records := make([]repository.PaymentRecord, 0, 10)
		for i := 1; i <= 8; i++ {
			note := "支払完了メモ"
			records = append(records, repository.PaymentRecord{
				ID:                "d1a2b3c4-0000-4000-8000-00000000000" + string(rune('0'+i)),
				ContractID:        baseContract.ID,
				InstallmentNumber: i,
				TargetYear:        2026,
				TargetMonth:       i + 2,
				Payday:            time.Date(2026, time.Month(i+2), 28, 0, 0, 0, 0, time.UTC),
				LegalDueDate:      time.Date(2026, time.Month(i+2), 30, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:    100000,
				PaidAmount:        100000,
				Status:            domain.PaymentStatusPaid,
				ReportNote:        &note,
				ReportedAt:        &reportedAt,
				ApprovedAt:        &approvedAt,
			})
		}
		// 第9回（DB上はバッチ実行前のPENDINGだが、2026-12-03時点では延滞3日OVERDUEとして算出される）
		records = append(records,
			repository.PaymentRecord{
				ID:                "d1a2b3c4-0000-4000-8000-000000000009",
				ContractID:        baseContract.ID,
				InstallmentNumber: 9,
				TargetYear:        2026,
				TargetMonth:       11,
				Payday:            time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				LegalDueDate:      time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:    100000,
				PaidAmount:        0,
				Status:            domain.PaymentStatusPending,
				ReportNote:        strPtr("振込予定メモ"),
			},
			repository.PaymentRecord{
				ID:                "d1a2b3c4-0000-4000-8000-000000000020",
				ContractID:        baseContract.ID,
				InstallmentNumber: 20,
				TargetYear:        2027,
				TargetMonth:       10,
				Payday:            time.Date(2027, time.October, 29, 0, 0, 0, 0, time.UTC),
				LegalDueDate:      time.Date(2027, time.October, 31, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:    100000,
				PaidAmount:        0,
				Status:            domain.PaymentStatusPending,
			},
		)

		svc := service.NewSummaryService(
			stubContractRepo{contract: baseContract, payments: records},
			func() time.Time { return time.Date(2026, time.December, 3, 9, 0, 0, 0, jst) },
		)

		got, err := svc.GetContractSummary(context.Background(), baseContract.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if got.Contract.PaidTotalAmount != 800000 || got.Contract.RemainingAmount != 1200000 {
			t.Errorf("amounts = (paid=%d, rem=%d), want (800000, 1200000)", got.Contract.PaidTotalAmount, got.Contract.RemainingAmount)
		}
		if got.Contract.ProgressPercentage != 40.0 {
			t.Errorf("progress = %v, want 40.0", got.Contract.ProgressPercentage)
		}
		if got.Contract.LateFeeRate != 0.146 {
			t.Errorf("late_fee_rate = %v, want 0.146", got.Contract.LateFeeRate)
		}
		if got.Contract.EstimatedCompletionDate != "2027-10-31" {
			t.Errorf("estimated_completion_date = %q, want 2027-10-31", got.Contract.EstimatedCompletionDate)
		}
		if got.CurrentPayment == nil {
			t.Fatalf("expected non-nil current_payment")
		}
		cp := got.CurrentPayment
		if cp.InstallmentNumber != 9 || cp.Status != domain.PaymentStatusOverdue {
			t.Errorf("current_payment = (#%d, %s), want (#9, OVERDUE)", cp.InstallmentNumber, cp.Status)
		}
		if cp.OverdueDays != 3 || cp.LateFeeAmount != 120 || cp.TotalBillingAmount != 100120 || cp.RemainingPrincipalAmount != 100000 {
			t.Errorf("current_payment billing = %+v", cp)
		}
		if cp.ReportNote == nil || *cp.ReportNote != "振込予定メモ" {
			t.Errorf("current_payment.report_note = %v, want 振込予定メモ", cp.ReportNote)
		}
		if len(got.Payments) != 10 || got.Payments[0].InstallmentNumber != 20 || got.Payments[len(got.Payments)-1].InstallmentNumber != 1 {
			t.Errorf("payments should be ordered DESC by installment_number, got first=%d last=%d", got.Payments[0].InstallmentNumber, got.Payments[len(got.Payments)-1].InstallmentNumber)
		}
	})

	t.Run("一部入金(50,000円)の承認当日(延滞3日目)は民法第489条充当内訳と残額を正確に返す", func(t *testing.T) {
		t.Parallel()

		approvedAt := time.Date(2026, time.December, 3, 10, 0, 0, 0, jst)
		records := []repository.PaymentRecord{
			{
				ID:                  "d1a2b3c4-0000-4000-8000-000000000009",
				ContractID:          baseContract.ID,
				InstallmentNumber:   9,
				TargetYear:          2026,
				TargetMonth:         11,
				Payday:              time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				LegalDueDate:        time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:      100000,
				PaidAmount:          50000,
				LateFeePaidAmount:   120,
				PrincipalPaidAmount: 49880,
				Status:              domain.PaymentStatusOverdue,
				ApprovedAt:          &approvedAt,
			},
		}

		svc := service.NewSummaryService(
			stubContractRepo{contract: baseContract, payments: records},
			func() time.Time { return time.Date(2026, time.December, 3, 10, 0, 0, 0, jst) },
		)

		got, err := svc.GetContractSummary(context.Background(), baseContract.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cp := got.CurrentPayment
		if cp == nil {
			t.Fatalf("expected non-nil current_payment")
		}
		if cp.OverdueDays != 3 || cp.LateFeeAmount != 120 || cp.LateFeePaidAmount != 120 || cp.PrincipalPaidAmount != 49880 || cp.RemainingPrincipalAmount != 50120 || cp.RemainingBillingAmount != 50120 {
			t.Errorf("partial appropriation mismatch: %+v", cp)
		}
	})

	t.Run("一部入金後に追加入金なく日付が進んでも既払元本への損害金は増えず未払元本のみ加算される", func(t *testing.T) {
		t.Parallel()

		approvedAt := time.Date(2026, time.December, 3, 10, 0, 0, 0, jst)
		records := []repository.PaymentRecord{
			{
				ID:                  "d1a2b3c4-0000-4000-8000-000000000009",
				ContractID:          baseContract.ID,
				InstallmentNumber:   9,
				TargetYear:          2026,
				TargetMonth:         11,
				Payday:              time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				LegalDueDate:        time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:      100000,
				PaidAmount:          50000,
				LateFeePaidAmount:   120,
				PrincipalPaidAmount: 49880,
				Status:              domain.PaymentStatusOverdue,
				ApprovedAt:          &approvedAt,
			},
		}

		// 承認から10日経過（延滞13日目: 2026-12-13）
		// 追加損害金は未払元本 50,120円 × 14.6% × 10日 / 365 = 200円（全額100,000円なら400円になる）
		svc := service.NewSummaryService(
			stubContractRepo{contract: baseContract, payments: records},
			func() time.Time { return time.Date(2026, time.December, 13, 10, 0, 0, 0, jst) },
		)

		got, err := svc.GetContractSummary(context.Background(), baseContract.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cp := got.CurrentPayment
		if cp == nil {
			t.Fatalf("expected non-nil current_payment")
		}
		if cp.OverdueDays != 13 || cp.LateFeeAmount != 320 || cp.RemainingPrincipalAmount != 50120 || cp.RemainingBillingAmount != 50320 {
			t.Errorf("post-partial-payment late fee mismatch: %+v", cp)
		}
	})

	t.Run("期日内に一部入金(50,000円)後に期日超過3日した場合は未払元本50,000円のみ損害金が発生する", func(t *testing.T) {
		t.Parallel()

		approvedAt := time.Date(2026, time.November, 25, 10, 0, 0, 0, jst)
		records := []repository.PaymentRecord{
			{
				ID:                  "d1a2b3c4-0000-4000-8000-000000000009",
				ContractID:          baseContract.ID,
				InstallmentNumber:   9,
				TargetYear:          2026,
				TargetMonth:         11,
				Payday:              time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				LegalDueDate:        time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:      100000,
				PaidAmount:          50000,
				LateFeePaidAmount:   0,
				PrincipalPaidAmount: 50000,
				Status:              domain.PaymentStatusPending,
				ApprovedAt:          &approvedAt,
			},
		}

		// 未払元本 50,000円 × 14.6% × 3日 / 365 = 60円
		svc := service.NewSummaryService(
			stubContractRepo{contract: baseContract, payments: records},
			func() time.Time { return time.Date(2026, time.December, 3, 10, 0, 0, 0, jst) },
		)

		got, err := svc.GetContractSummary(context.Background(), baseContract.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cp := got.CurrentPayment
		if cp == nil {
			t.Fatalf("expected non-nil current_payment")
		}
		if cp.OverdueDays != 3 || cp.LateFeeAmount != 60 || cp.RemainingPrincipalAmount != 50000 || cp.RemainingBillingAmount != 50060 {
			t.Errorf("pre-due partial payment late fee mismatch: %+v", cp)
		}
	})

	t.Run("JST深夜01:00(=UTC前日16:00)でもDBのUTC DATEをJST基準で延滞1日目と判定する", func(t *testing.T) {
		t.Parallel()

		records := []repository.PaymentRecord{
			{
				ID:                "d1a2b3c4-0000-4000-8000-000000000009",
				ContractID:        baseContract.ID,
				InstallmentNumber: 9,
				TargetYear:        2026,
				TargetMonth:       11,
				Payday:            time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				LegalDueDate:      time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:    100000,
				PaidAmount:        0,
				Status:            domain.PaymentStatusPending,
			},
		}

		// UTC 2026-11-30 16:00 == JST 2026-12-01 01:00
		svc := service.NewSummaryService(
			stubContractRepo{contract: baseContract, payments: records},
			func() time.Time { return time.Date(2026, time.November, 30, 16, 0, 0, 0, time.UTC) },
		)

		got, err := svc.GetContractSummary(context.Background(), baseContract.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.CurrentPayment == nil || got.CurrentPayment.OverdueDays != 1 || got.CurrentPayment.LateFeeAmount != 40 {
			t.Errorf("expected 1 day overdue (40 yen) at JST 12/1 01:00, got %+v", got.CurrentPayment)
		}
	})

	t.Run("全回PAID完済時はcurrent_paymentがnilになる", func(t *testing.T) {
		t.Parallel()

		singleContract := baseContract
		singleContract.TotalAmount = 100000
		singleContract.TotalInstallments = 1

		records := []repository.PaymentRecord{
			{
				ID:                "d1a2b3c4-0000-4000-8000-000000000001",
				ContractID:        singleContract.ID,
				InstallmentNumber: 1,
				TargetYear:        2026,
				TargetMonth:       3,
				Payday:            time.Date(2026, time.March, 31, 0, 0, 0, 0, time.UTC),
				LegalDueDate:      time.Date(2026, time.March, 31, 0, 0, 0, 0, time.UTC),
				ExpectedAmount:    100000,
				PaidAmount:        100000,
				Status:            domain.PaymentStatusPaid,
			},
		}

		svc := service.NewSummaryService(
			stubContractRepo{contract: singleContract, payments: records},
			func() time.Time { return time.Date(2026, time.April, 1, 0, 0, 0, 0, jst) },
		)

		got, err := svc.GetContractSummary(context.Background(), singleContract.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.CurrentPayment != nil {
			t.Errorf("expected nil current_payment when all paid, got %+v", got.CurrentPayment)
		}
		if got.Contract.ProgressPercentage != 100.0 || got.Contract.RemainingInstallments != 0 {
			t.Errorf("contract summary = %+v", got.Contract)
		}
	})

	t.Run("存在しない契約IDはErrContractNotFoundを返す", func(t *testing.T) {
		t.Parallel()

		svc := service.NewSummaryService(
			stubContractRepo{err: repository.ErrContractNotFound},
			nil,
		)
		_, err := svc.GetContractSummary(context.Background(), "00000000-0000-4000-8000-000000000000")
		if !errors.Is(err, repository.ErrContractNotFound) {
			t.Fatalf("error = %v, want ErrContractNotFound", err)
		}
	})
}
