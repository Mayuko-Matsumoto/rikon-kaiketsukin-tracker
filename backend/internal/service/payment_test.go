package service_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

type memPaymentRepo struct {
	item         repository.PaymentWithRate
	reportErr    error
	procErr      error
	beforeLockFn func()
}

func (m *memPaymentRepo) ReportPayment(_ context.Context, paymentID string, note *string, reportedAt time.Time) (repository.PaymentRecord, error) {
	if m.reportErr != nil {
		return repository.PaymentRecord{}, m.reportErr
	}
	if m.item.Payment.ID != paymentID {
		return repository.PaymentRecord{}, repository.ErrPaymentNotFound
	}
	if m.item.Payment.Status != domain.PaymentStatusPending && m.item.Payment.Status != domain.PaymentStatusOverdue {
		return repository.PaymentRecord{}, repository.ErrInvalidStatusTransition
	}
	m.item.Payment.Status = domain.PaymentStatusReported
	m.item.Payment.ReportNote = note
	ts := reportedAt
	m.item.Payment.ReportedAt = &ts
	return m.item.Payment, nil
}

func (m *memPaymentRepo) ProcessApproval(_ context.Context, paymentID string, fn func(repository.PaymentWithRate) (repository.ApprovalUpdate, error)) (repository.PaymentRecord, error) {
	if m.procErr != nil {
		return repository.PaymentRecord{}, m.procErr
	}
	if m.item.Payment.ID != paymentID {
		return repository.PaymentRecord{}, repository.ErrPaymentNotFound
	}
	if m.beforeLockFn != nil {
		m.beforeLockFn()
	}
	upd, err := fn(m.item)
	if err != nil {
		return repository.PaymentRecord{}, err
	}
	m.item.Payment.Status = upd.Status
	m.item.Payment.PaidAmount = upd.PaidAmount
	m.item.Payment.LateFeePaidAmount = upd.LateFeePaidAmount
	m.item.Payment.PrincipalPaidAmount = upd.PrincipalPaidAmount
	m.item.Payment.LateFeeCarryoverAmount = upd.LateFeeCarryoverAmount
	m.item.Payment.ApprovedAt = upd.ApprovedAt
	return m.item.Payment, nil
}

func TestPaymentService_ReportPayment(t *testing.T) {
	t.Parallel()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	now := time.Date(2026, time.November, 30, 10, 15, 0, 0, jst)
	const paymentID = "d1a2b3c4-0000-4000-8000-000000000009"

	t.Run("PENDINGから振込報告するとREPORTEDになりメモが永続化される", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				Payment: repository.PaymentRecord{
					ID:     paymentID,
					Status: domain.PaymentStatusPending,
				},
			},
		}
		svc := service.NewPaymentService(repo, func() time.Time { return now })

		note := "  11月分、給与口座より振込完了しました  "
		got, err := svc.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{Note: &note})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.PaymentStatusReported {
			t.Errorf("status = %s, want REPORTED", got.Status)
		}
		if got.ReportNote == nil || *got.ReportNote != "11月分、給与口座より振込完了しました" {
			t.Errorf("report_note = %v", got.ReportNote)
		}
		if !got.ReportedAt.Equal(now) {
			t.Errorf("reported_at = %v, want %v", got.ReportedAt, now)
		}
	})

	t.Run("PAID済みへの再報告はErrInvalidStatusTransition", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				Payment: repository.PaymentRecord{
					ID:     paymentID,
					Status: domain.PaymentStatusPaid,
				},
			},
		}
		svc := service.NewPaymentService(repo, func() time.Time { return now })

		_, err := svc.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{})
		if !errors.Is(err, repository.ErrInvalidStatusTransition) {
			t.Fatalf("error = %v, want ErrInvalidStatusTransition", err)
		}
	})

	t.Run("1000文字超のメモはErrInvalidInput", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				Payment: repository.PaymentRecord{ID: paymentID, Status: domain.PaymentStatusPending},
			},
		}
		svc := service.NewPaymentService(repo, func() time.Time { return now })
		tooLong := strings.Repeat("あ", 1001)

		_, err := svc.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{Note: &tooLong})
		if !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("error = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("NUL文字を含むメモはErrInvalidInput", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				Payment: repository.PaymentRecord{ID: paymentID, Status: domain.PaymentStatusPending},
			},
		}
		svc := service.NewPaymentService(repo, func() time.Time { return now })
		withNul := "振込完了\x00メモ"

		_, err := svc.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{Note: &withNul})
		if !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("error = %v, want ErrInvalidInput", err)
		}
		if repo.item.Payment.Status != domain.PaymentStatusPending {
			t.Errorf("status should remain PENDING on invalid note, got %s", repo.item.Payment.Status)
		}
	})
}

func TestPaymentService_ApproveOrRejectPayment(t *testing.T) {
	t.Parallel()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	const paymentID = "d1a2b3c4-0000-4000-8000-000000000009"
	dueDateUTC := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)

	t.Run("期日内の全額承認でPAIDになり残額0", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
		}
		now := time.Date(2026, time.November, 30, 15, 0, 0, 0, jst)
		svc := service.NewPaymentService(repo, func() time.Time { return now })

		got, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 100000,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.PaymentStatusPaid || got.PaidAmount != 100000 || got.RemainingBillingAmount != 0 || got.ApprovedAt == nil {
			t.Errorf("unexpected response: %+v", got)
		}
		if repo.item.Payment.PrincipalPaidAmount != 100000 || repo.item.Payment.LateFeePaidAmount != 0 {
			t.Errorf("persisted appropriation mismatch: %+v", repo.item.Payment)
		}
	})

	t.Run("延滞3日目の一部入金50,000円→10日後に残額50,320円完済で2段階PAID", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
		}

		// 1回目承認（延滞3日目: 2026-12-03, 50,000円入金）
		day3 := time.Date(2026, time.December, 3, 10, 0, 0, 0, jst)
		svcDay3 := service.NewPaymentService(repo, func() time.Time { return day3 })
		res1, err := svcDay3.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 50000,
		})
		if err != nil {
			t.Fatalf("1st approve error: %v", err)
		}
		if res1.Status != domain.PaymentStatusOverdue || res1.PaidAmount != 50000 || res1.RemainingBillingAmount != 50120 {
			t.Fatalf("1st approve response = %+v", res1)
		}
		if repo.item.Payment.LateFeePaidAmount != 120 || repo.item.Payment.PrincipalPaidAmount != 49880 {
			t.Fatalf("1st persisted appropriation = %+v", repo.item.Payment)
		}

		// 再報告して10日後（延滞13日目: 2026-12-13）に残り 50,320円（未払元本50,120 + 追加損害金200）を完済承認
		day13 := time.Date(2026, time.December, 13, 10, 0, 0, 0, jst)
		svcDay13 := service.NewPaymentService(repo, func() time.Time { return day13 })
		if _, err := svcDay13.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{}); err != nil {
			t.Fatalf("2nd report error: %v", err)
		}
		res2, err := svcDay13.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 50320,
		})
		if err != nil {
			t.Fatalf("2nd approve error: %v", err)
		}
		if res2.Status != domain.PaymentStatusPaid || res2.PaidAmount != 100320 || res2.RemainingBillingAmount != 0 {
			t.Fatalf("2nd approve response = %+v", res2)
		}
		if repo.item.Payment.LateFeePaidAmount != 320 || repo.item.Payment.PrincipalPaidAmount != 100000 {
			t.Fatalf("2nd persisted appropriation = %+v", repo.item.Payment)
		}
	})

	t.Run("損害金未満の少額入金(120円中100円)でも残り20円の未払損害金が消えず維持される", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
		}

		day3 := time.Date(2026, time.December, 3, 10, 0, 0, 0, jst)
		svc := service.NewPaymentService(repo, func() time.Time { return day3 })
		res, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 100,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != domain.PaymentStatusOverdue || res.RemainingBillingAmount != 100020 {
			t.Fatalf("unexpected response: %+v", res)
		}
		if repo.item.Payment.LateFeePaidAmount != 100 || repo.item.Payment.PrincipalPaidAmount != 0 {
			t.Fatalf("persisted appropriation = %+v", repo.item.Payment)
		}

		// 同日にさらに20円だけ再報告・承認しても元本100,000円が残り、損害金合計120円が充当済になる
		if _, err := svc.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{}); err != nil {
			t.Fatalf("2nd report error: %v", err)
		}
		res2, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 20,
		})
		if err != nil {
			t.Fatalf("2nd approve error: %v", err)
		}
		if res2.Status != domain.PaymentStatusOverdue || res2.RemainingBillingAmount != 100000 {
			t.Fatalf("2nd response = %+v", res2)
		}
		if repo.item.Payment.LateFeePaidAmount != 120 || repo.item.Payment.PrincipalPaidAmount != 0 || repo.item.Payment.LateFeeCarryoverAmount != 0 {
			t.Fatalf("2nd persisted appropriation = %+v", repo.item.Payment)
		}
	})

	t.Run("元本充当後に追加損害金未満(200円中100円)の少額承認を行っても残り100円が消失せず翌日の新規損害金へ繰り越される", func(t *testing.T) {
		t.Parallel()

		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
		}

		// 1回目（12/3: 延滞3日, 損害金120円）→ 50,000円承認（損害金120円, 元本49,880円, 未払元本50,120円, 繰越0円）
		day3 := time.Date(2026, time.December, 3, 10, 0, 0, 0, jst)
		svcDay3 := service.NewPaymentService(repo, func() time.Time { return day3 })
		if _, err := svcDay3.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 50000,
		}); err != nil {
			t.Fatalf("1st approve error: %v", err)
		}

		// 2回目（12/13: 10日経過, 未払元本50,120円に対する新規損害金200円）→ 損害金未満の100円だけ承認
		day13 := time.Date(2026, time.December, 13, 10, 0, 0, 0, jst)
		svcDay13 := service.NewPaymentService(repo, func() time.Time { return day13 })
		if _, err := svcDay13.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{}); err != nil {
			t.Fatalf("2nd report error: %v", err)
		}
		res2, err := svcDay13.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 100,
		})
		if err != nil {
			t.Fatalf("2nd approve error: %v", err)
		}
		if res2.Status != domain.PaymentStatusOverdue || res2.RemainingBillingAmount != 50220 {
			t.Fatalf("2nd approve response = %+v, want OVERDUE & remaining=50220", res2)
		}
		if repo.item.Payment.LateFeeCarryoverAmount != 100 || repo.item.Payment.LateFeePaidAmount != 220 || repo.item.Payment.PrincipalPaidAmount != 49880 {
			t.Fatalf("2nd persisted state = %+v", repo.item.Payment)
		}

		// 3回目（12/14: 翌日1日経過, 新規損害金 floor(50120*1460*1/3650000)=20円 + 繰越100円 = 未払損害金120円）
		// 合計残額 = 未払元本50,120 + 未払損害金120 = 50,240円で完済 PAID となること
		day14 := time.Date(2026, time.December, 14, 10, 0, 0, 0, jst)
		svcDay14 := service.NewPaymentService(repo, func() time.Time { return day14 })
		if _, err := svcDay14.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{}); err != nil {
			t.Fatalf("3rd report error: %v", err)
		}
		res3, err := svcDay14.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 50240,
		})
		if err != nil {
			t.Fatalf("3rd approve error: %v", err)
		}
		if res3.Status != domain.PaymentStatusPaid || res3.PaidAmount != 100340 || res3.RemainingBillingAmount != 0 {
			t.Fatalf("3rd approve response = %+v, want PAID & paid=100340 & remaining=0", res3)
		}
		if repo.item.Payment.LateFeeCarryoverAmount != 0 || repo.item.Payment.LateFeePaidAmount != 340 || repo.item.Payment.PrincipalPaidAmount != 100000 {
			t.Fatalf("3rd persisted state = %+v", repo.item.Payment)
		}
	})

	t.Run("時計は行ロック取得後のコールバック内で1度だけ評価される", func(t *testing.T) {
		t.Parallel()

		current := time.Date(2026, time.November, 30, 23, 59, 59, 0, jst)
		clockCalls := 0
		repo := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
			// ロック待ちの間に日付が 12/1 00:00:01 JST へ進んだシナリオを再現
			beforeLockFn: func() {
				current = time.Date(2026, time.December, 1, 0, 0, 1, 0, jst)
			},
		}

		svc := service.NewPaymentService(repo, func() time.Time {
			clockCalls++
			return current
		})
		res, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action: service.ApprovalActionReject,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if clockCalls != 1 {
			t.Errorf("clock calls = %d, want 1", clockCalls)
		}
		// ロック取得後（12/1）の時刻が使われるため OVERDUE・1日分損害金40円加算の100,040円となること
		if res.Status != domain.PaymentStatusOverdue || res.RemainingBillingAmount != 100040 {
			t.Errorf("response = %+v, want OVERDUE & remaining=100040", res)
		}
	})

	t.Run("差し戻し(REJECT): 期日内はPENDING、期日超過はOVERDUEへ戻る", func(t *testing.T) {
		t.Parallel()

		// 期日内
		repoInTime := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
		}
		svcInTime := service.NewPaymentService(repoInTime, func() time.Time {
			return time.Date(2026, time.November, 30, 18, 0, 0, 0, jst)
		})
		res1, err := svcInTime.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action: service.ApprovalActionReject,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res1.Status != domain.PaymentStatusPending || res1.RemainingBillingAmount != 100000 || res1.ApprovedAt != nil {
			t.Errorf("in-time reject = %+v", res1)
		}

		// 期日超過
		repoOverdue := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusReported,
				},
			},
		}
		svcOverdue := service.NewPaymentService(repoOverdue, func() time.Time {
			return time.Date(2026, time.December, 3, 10, 0, 0, 0, jst)
		})
		res2, err := svcOverdue.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action: service.ApprovalActionReject,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res2.Status != domain.PaymentStatusOverdue || res2.RemainingBillingAmount != 100120 {
			t.Errorf("overdue reject = %+v", res2)
		}
	})

	t.Run("異常系: REPORTED以外からの承認・不正アクション・paid_amount<=0・オーバーフロー", func(t *testing.T) {
		t.Parallel()

		repoPending := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					Status:         domain.PaymentStatusPending,
				},
			},
		}
		svc := service.NewPaymentService(repoPending, func() time.Time {
			return time.Date(2026, time.November, 30, 10, 0, 0, 0, jst)
		})

		if _, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 100000,
		}); !errors.Is(err, repository.ErrInvalidStatusTransition) {
			t.Errorf("non-REPORTED approve error = %v, want ErrInvalidStatusTransition", err)
		}

		if _, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 0,
		}); !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("zero paid_amount error = %v, want ErrInvalidInput", err)
		}

		if _, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action: "UNKNOWN",
		}); !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("unknown action error = %v, want ErrInvalidInput", err)
		}

		if _, err := svc.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionReject,
			PaidAmount: 1000,
		}); !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("reject with non-zero paid_amount error = %v, want ErrInvalidInput", err)
		}

		svcNilRepo := service.NewPaymentService(nil, nil)
		if _, err := svcNilRepo.ReportPayment(context.Background(), paymentID, service.ReportPaymentInput{}); !errors.Is(err, service.ErrRepositoryNotConfigured) {
			t.Errorf("nil repo report error = %v, want ErrRepositoryNotConfigured", err)
		}
		if _, err := svcNilRepo.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action: service.ApprovalActionReject,
		}); !errors.Is(err, service.ErrRepositoryNotConfigured) {
			t.Errorf("nil repo approve error = %v, want ErrRepositoryNotConfigured", err)
		}

		repoOverflow := &memPaymentRepo{
			item: repository.PaymentWithRate{
				LateFeeRateBps: 1460,
				Payment: repository.PaymentRecord{
					ID:             paymentID,
					LegalDueDate:   dueDateUTC,
					ExpectedAmount: 100000,
					PaidAmount:     math.MaxInt64,
					Status:         domain.PaymentStatusReported,
				},
			},
		}
		svcOverflow := service.NewPaymentService(repoOverflow, func() time.Time {
			return time.Date(2026, time.November, 30, 10, 0, 0, 0, jst)
		})
		if _, err := svcOverflow.ApproveOrRejectPayment(context.Background(), paymentID, service.ApprovePaymentInput{
			Action:     service.ApprovalActionApprove,
			PaidAmount: 1,
		}); !errors.Is(err, domain.ErrBillingAmountOverflow) {
			t.Errorf("overflow approve error = %v, want ErrBillingAmountOverflow", err)
		}
	})
}
