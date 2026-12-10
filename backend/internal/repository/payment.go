package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
)

var (
	// ErrPaymentNotFound は指定された支払IDのレコードが存在しない場合のエラー。
	ErrPaymentNotFound = errors.New("payment not found")
	// ErrInvalidStatusTransition は許可されていないステータス遷移が要求された場合のエラー。
	ErrInvalidStatusTransition = errors.New("invalid payment status transition")
)

// PaymentWithRate は支払レコードと親契約の遅延損害金年利率（万分率）をまとめた構造体。
type PaymentWithRate struct {
	Payment        PaymentRecord
	LateFeeRateBps int64
}

// ApprovalUpdate は承認・差し戻し時に payments テーブルへ反映する更新値。
type ApprovalUpdate struct {
	Status                 domain.PaymentStatus
	PaidAmount             int64
	LateFeePaidAmount      int64
	PrincipalPaidAmount    int64
	LateFeeCarryoverAmount int64
	ApprovedAt             *time.Time
	UpdatedAt              time.Time
}

// PaymentRepository は支払レコードの更新（振込報告・着金承認・差し戻し）を担うデータアクセスインターフェース。
type PaymentRepository interface {
	ReportPayment(ctx context.Context, paymentID string, note *string, reportedAt time.Time) (PaymentRecord, error)
	ProcessApproval(ctx context.Context, paymentID string, fn func(PaymentWithRate) (ApprovalUpdate, error)) (PaymentRecord, error)
}

// PostgresPaymentRepository は pgxpool を用いたトランザクション＋行ロック付き PaymentRepository 実装。
type PostgresPaymentRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresPaymentRepository は PostgresPaymentRepository を生成する。
func NewPostgresPaymentRepository(pool *pgxpool.Pool) *PostgresPaymentRepository {
	return &PostgresPaymentRepository{pool: pool}
}

// ReportPayment は対象支払行を FOR UPDATE でロックし、PENDING / OVERDUE の場合のみ REPORTED へ更新する。
func (r *PostgresPaymentRepository) ReportPayment(
	ctx context.Context,
	paymentID string,
	note *string,
	reportedAt time.Time,
) (PaymentRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return PaymentRecord{}, fmt.Errorf("begin report transaction: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	const selectQuery = `
		SELECT
			id::text,
			contract_id::text,
			installment_number,
			target_year,
			target_month,
			payday,
			legal_due_date,
			expected_amount,
			paid_amount,
			late_fee_paid_amount,
			principal_paid_amount,
			late_fee_carryover_amount,
			status,
			report_note,
			reported_at,
			approved_at
		FROM payments
		WHERE id = $1
		FOR UPDATE
	`

	var p PaymentRecord
	var rawStatus string
	err = tx.QueryRow(ctx, selectQuery, paymentID).Scan(
		&p.ID,
		&p.ContractID,
		&p.InstallmentNumber,
		&p.TargetYear,
		&p.TargetMonth,
		&p.Payday,
		&p.LegalDueDate,
		&p.ExpectedAmount,
		&p.PaidAmount,
		&p.LateFeePaidAmount,
		&p.PrincipalPaidAmount,
		&p.LateFeeCarryoverAmount,
		&rawStatus,
		&p.ReportNote,
		&p.ReportedAt,
		&p.ApprovedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PaymentRecord{}, ErrPaymentNotFound
		}
		return PaymentRecord{}, fmt.Errorf("select payment for report: %w", err)
	}
	p.Status = domain.PaymentStatus(rawStatus)

	if p.Status != domain.PaymentStatusPending && p.Status != domain.PaymentStatusOverdue {
		return PaymentRecord{}, fmt.Errorf("%w: cannot report from status %s", ErrInvalidStatusTransition, p.Status)
	}

	const updateQuery = `
		UPDATE payments
		SET status = $2,
		    report_note = $3,
		    reported_at = $4,
		    updated_at = $4
		WHERE id = $1
	`
	cmdTag, err := tx.Exec(ctx, updateQuery, paymentID, string(domain.PaymentStatusReported), note, reportedAt)
	if err != nil {
		return PaymentRecord{}, fmt.Errorf("update payment report: %w", err)
	}
	if cmdTag.RowsAffected() == 0 {
		return PaymentRecord{}, ErrPaymentNotFound
	}

	if err := tx.Commit(ctx); err != nil {
		return PaymentRecord{}, fmt.Errorf("commit report transaction: %w", err)
	}

	p.Status = domain.PaymentStatusReported
	p.ReportNote = note
	ts := reportedAt
	p.ReportedAt = &ts
	return p, nil
}

// ProcessApproval は対象支払行を FOR UPDATE OF p でロックした状態でコールバック fn を実行し、
// 算出された承認・差し戻し結果を同一トランザクション内で原子的（atomic）に永続化する。
func (r *PostgresPaymentRepository) ProcessApproval(
	ctx context.Context,
	paymentID string,
	fn func(PaymentWithRate) (ApprovalUpdate, error),
) (PaymentRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return PaymentRecord{}, fmt.Errorf("begin approval transaction: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	const selectQuery = `
		SELECT
			p.id::text,
			p.contract_id::text,
			p.installment_number,
			p.target_year,
			p.target_month,
			p.payday,
			p.legal_due_date,
			p.expected_amount,
			p.paid_amount,
			p.late_fee_paid_amount,
			p.principal_paid_amount,
			p.late_fee_carryover_amount,
			p.status,
			p.report_note,
			p.reported_at,
			p.approved_at,
			ROUND(c.late_fee_rate * 10000)::BIGINT AS late_fee_rate_bps
		FROM payments p
		INNER JOIN contracts c ON c.id = p.contract_id
		WHERE p.id = $1
		FOR UPDATE OF p
	`

	var item PaymentWithRate
	var rawStatus string
	err = tx.QueryRow(ctx, selectQuery, paymentID).Scan(
		&item.Payment.ID,
		&item.Payment.ContractID,
		&item.Payment.InstallmentNumber,
		&item.Payment.TargetYear,
		&item.Payment.TargetMonth,
		&item.Payment.Payday,
		&item.Payment.LegalDueDate,
		&item.Payment.ExpectedAmount,
		&item.Payment.PaidAmount,
		&item.Payment.LateFeePaidAmount,
		&item.Payment.PrincipalPaidAmount,
		&item.Payment.LateFeeCarryoverAmount,
		&rawStatus,
		&item.Payment.ReportNote,
		&item.Payment.ReportedAt,
		&item.Payment.ApprovedAt,
		&item.LateFeeRateBps,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PaymentRecord{}, ErrPaymentNotFound
		}
		return PaymentRecord{}, fmt.Errorf("select payment for approval: %w", err)
	}
	item.Payment.Status = domain.PaymentStatus(rawStatus)

	upd, err := fn(item)
	if err != nil {
		return PaymentRecord{}, err
	}

	const updateQuery = `
		UPDATE payments
		SET status = $2,
		    paid_amount = $3,
		    late_fee_paid_amount = $4,
		    principal_paid_amount = $5,
		    late_fee_carryover_amount = $6,
		    approved_at = $7,
		    updated_at = $8
		WHERE id = $1
	`
	cmdTag, err := tx.Exec(
		ctx,
		updateQuery,
		paymentID,
		string(upd.Status),
		upd.PaidAmount,
		upd.LateFeePaidAmount,
		upd.PrincipalPaidAmount,
		upd.LateFeeCarryoverAmount,
		upd.ApprovedAt,
		upd.UpdatedAt,
	)
	if err != nil {
		return PaymentRecord{}, fmt.Errorf("update payment approval: %w", err)
	}
	if cmdTag.RowsAffected() == 0 {
		return PaymentRecord{}, ErrPaymentNotFound
	}

	if err := tx.Commit(ctx); err != nil {
		return PaymentRecord{}, fmt.Errorf("commit approval transaction: %w", err)
	}

	updated := item.Payment
	updated.Status = upd.Status
	updated.PaidAmount = upd.PaidAmount
	updated.LateFeePaidAmount = upd.LateFeePaidAmount
	updated.PrincipalPaidAmount = upd.PrincipalPaidAmount
	updated.LateFeeCarryoverAmount = upd.LateFeeCarryoverAmount
	updated.ApprovedAt = upd.ApprovedAt
	return updated, nil
}
