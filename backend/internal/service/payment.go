package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
)

const (
	maxReportNoteRunes = 1000
	reportSuccessMsg   = "振込報告を受け付けました。債権者の着金確認をお待ちください。"
)

// ApprovalAction は債権者による承認または差し戻し操作を表す。
type ApprovalAction string

const (
	ApprovalActionApprove ApprovalAction = "APPROVE"
	ApprovalActionReject  ApprovalAction = "REJECT"
)

var (
	// ErrInvalidInput はリクエスト入力の業務バリデーションエラー。
	ErrInvalidInput = errors.New("invalid request input")
	// ErrRepositoryNotConfigured は依存リポジトリが未設定のままサービスが呼ばれた場合の内部エラー。
	ErrRepositoryNotConfigured = errors.New("payment repository is not configured")
)

// ReportPaymentInput は POST /api/v1/payments/:id/report の入力。
type ReportPaymentInput struct {
	Note *string
}

// ReportPaymentResponse は POST /api/v1/payments/:id/report のレスポンス（docs/design.md 2.2）。
type ReportPaymentResponse struct {
	ID         string               `json:"id"`
	Status     domain.PaymentStatus `json:"status"`
	ReportNote *string              `json:"report_note"`
	ReportedAt time.Time            `json:"reported_at"`
	Message    string               `json:"message"`
}

// ApprovePaymentInput は PATCH /api/v1/payments/:id/approve の入力。
type ApprovePaymentInput struct {
	Action     ApprovalAction
	PaidAmount int64
}

// ApprovePaymentResponse は PATCH /api/v1/payments/:id/approve のレスポンス（docs/design.md 2.3）。
type ApprovePaymentResponse struct {
	ID                     string               `json:"id"`
	Status                 domain.PaymentStatus `json:"status"`
	PaidAmount             int64                `json:"paid_amount"`
	RemainingBillingAmount int64                `json:"remaining_billing_amount"`
	ApprovedAt             *time.Time           `json:"approved_at"`
}

// PaymentService は支払報告・着金承認・差し戻しのユースケースを担う。
type PaymentService struct {
	repo repository.PaymentRepository
	now  func() time.Time
}

// NewPaymentService は PaymentService を生成する。nowFunc が nil の場合は現在時刻（JST）を使用する。
func NewPaymentService(repo repository.PaymentRepository, nowFunc func() time.Time) *PaymentService {
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().In(jstLocation) }
	}
	return &PaymentService{
		repo: repo,
		now:  nowFunc,
	}
}

// ReportPayment は支払者による振込完了報告を受け付け、report_note を永続化して REPORTED へ遷移させる。
func (s *PaymentService) ReportPayment(
	ctx context.Context,
	paymentID string,
	input ReportPaymentInput,
) (ReportPaymentResponse, error) {
	if s.repo == nil {
		return ReportPaymentResponse{}, ErrRepositoryNotConfigured
	}

	var normalizedNote *string
	if input.Note != nil {
		if strings.ContainsRune(*input.Note, '\x00') {
			return ReportPaymentResponse{}, fmt.Errorf("%w: note must not contain NUL character", ErrInvalidInput)
		}
		trimmed := strings.TrimSpace(*input.Note)
		if utf8.RuneCountInString(trimmed) > maxReportNoteRunes {
			return ReportPaymentResponse{}, fmt.Errorf("%w: note must be <= %d characters", ErrInvalidInput, maxReportNoteRunes)
		}
		if trimmed != "" {
			normalizedNote = &trimmed
		}
	}

	now := s.now().In(jstLocation)
	updated, err := s.repo.ReportPayment(ctx, paymentID, normalizedNote, now)
	if err != nil {
		return ReportPaymentResponse{}, err
	}

	reportedAt := now
	if updated.ReportedAt != nil {
		reportedAt = updated.ReportedAt.In(jstLocation)
	}

	return ReportPaymentResponse{
		ID:         updated.ID,
		Status:     updated.Status,
		ReportNote: updated.ReportNote,
		ReportedAt: reportedAt,
		Message:    reportSuccessMsg,
	}, nil
}

// ApproveOrRejectPayment は債権者による着金承認（民法第489条法定充当）または差し戻しを実行する。
func (s *PaymentService) ApproveOrRejectPayment(
	ctx context.Context,
	paymentID string,
	input ApprovePaymentInput,
) (ApprovePaymentResponse, error) {
	if s.repo == nil {
		return ApprovePaymentResponse{}, ErrRepositoryNotConfigured
	}

	switch input.Action {
	case ApprovalActionApprove:
		if input.PaidAmount <= 0 {
			return ApprovePaymentResponse{}, fmt.Errorf("%w: paid_amount must be > 0 for APPROVE", ErrInvalidInput)
		}
	case ApprovalActionReject:
		if input.PaidAmount != 0 {
			return ApprovePaymentResponse{}, fmt.Errorf("%w: paid_amount must be 0 or omitted for REJECT", ErrInvalidInput)
		}
	default:
		return ApprovePaymentResponse{}, fmt.Errorf("%w: action must be APPROVE or REJECT", ErrInvalidInput)
	}

	var remainingBilling int64

	updated, err := s.repo.ProcessApproval(ctx, paymentID, func(item repository.PaymentWithRate) (repository.ApprovalUpdate, error) {
		// 行ロック取得後に現在時刻を1度だけ読み、請求計算・状態判定・更新日時のすべてで同一時刻を使用する
		now := s.now().In(jstLocation)

		rec := item.Payment
		if rec.Status != domain.PaymentStatusReported {
			return repository.ApprovalUpdate{}, fmt.Errorf(
				"%w: cannot %s from status %s",
				repository.ErrInvalidStatusTransition,
				input.Action,
				rec.Status,
			)
		}

		snap, err := calculatePaymentBilling(rec, item.LateFeeRateBps, now)
		if err != nil {
			return repository.ApprovalUpdate{}, fmt.Errorf("calculate billing before %s: %w", input.Action, err)
		}

		legalDueJST := toJSTDate(rec.LegalDueDate)

		if input.Action == ApprovalActionReject {
			nextStatus := domain.PaymentStatusPending
			if snap.OverdueDays > 0 {
				nextStatus = domain.PaymentStatusOverdue
			}
			remainingBilling = snap.RemainingBillingAmount
			return repository.ApprovalUpdate{
				Status:                 nextStatus,
				PaidAmount:             rec.PaidAmount,
				LateFeePaidAmount:      rec.LateFeePaidAmount,
				PrincipalPaidAmount:    rec.PrincipalPaidAmount,
				LateFeeCarryoverAmount: rec.LateFeeCarryoverAmount,
				ApprovedAt:             rec.ApprovedAt,
				UpdatedAt:              now,
			}, nil
		}

		// APPROVE: 今回着金額を未払分（①未払遅延損害金 → ②未払元本）へ民法第489条準拠で充当する
		if rec.PaidAmount > math.MaxInt64-input.PaidAmount {
			return repository.ApprovalUpdate{}, domain.ErrBillingAmountOverflow
		}

		var (
			deltaLateFeePaid   int64
			deltaPrincipalPaid int64
			remainingLateFee   int64
			nextStatus         domain.PaymentStatus
		)

		if snap.RemainingPrincipalAmount > 0 {
			appRes, err := domain.ApplyPayment(
				snap.RemainingPrincipalAmount,
				snap.UnpaidLateFeeAmount,
				input.PaidAmount,
				legalDueJST,
				now,
			)
			if err != nil {
				return repository.ApprovalUpdate{}, fmt.Errorf("apply payment: %w", err)
			}
			deltaLateFeePaid = appRes.LateFeePaidAmount
			deltaPrincipalPaid = appRes.PrincipalPaidAmount
			remainingLateFee = appRes.RemainingLateFeeAmount
			remainingBilling = appRes.RemainingBillingAmount
			nextStatus = appRes.NextStatus
		} else {
			// 理論上は発生しにくいが、元本が0で未払損害金のみ残るケースも安全に充当する
			deltaLateFeePaid = min(input.PaidAmount, snap.UnpaidLateFeeAmount)
			remainingLateFee = snap.UnpaidLateFeeAmount - deltaLateFeePaid
			remainingBilling = remainingLateFee
			if remainingBilling == 0 {
				nextStatus = domain.PaymentStatusPaid
			} else if snap.OverdueDays > 0 {
				nextStatus = domain.PaymentStatusOverdue
			} else {
				nextStatus = domain.PaymentStatusPending
			}
		}

		if rec.LateFeePaidAmount > math.MaxInt64-deltaLateFeePaid ||
			rec.PrincipalPaidAmount > math.MaxInt64-deltaPrincipalPaid {
			return repository.ApprovalUpdate{}, domain.ErrBillingAmountOverflow
		}

		approvedAt := now
		return repository.ApprovalUpdate{
			Status:                 nextStatus,
			PaidAmount:             rec.PaidAmount + input.PaidAmount,
			LateFeePaidAmount:      rec.LateFeePaidAmount + deltaLateFeePaid,
			PrincipalPaidAmount:    rec.PrincipalPaidAmount + deltaPrincipalPaid,
			LateFeeCarryoverAmount: remainingLateFee,
			ApprovedAt:             &approvedAt,
			UpdatedAt:              now,
		}, nil
	})
	if err != nil {
		return ApprovePaymentResponse{}, err
	}

	return ApprovePaymentResponse{
		ID:                     updated.ID,
		Status:                 updated.Status,
		PaidAmount:             updated.PaidAmount,
		RemainingBillingAmount: remainingBilling,
		ApprovedAt:             toJSTTimePtr(updated.ApprovedAt),
	}, nil
}
