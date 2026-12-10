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

// ErrContractNotFound は指定された契約IDのレコードが存在しない場合のエラー。
var ErrContractNotFound = errors.New("contract not found")

// ContractRecord は contracts テーブルから取得する契約マスタ情報。
// 年利率は浮動小数点誤差を防ぐため万分率（bps: 例 0.1460 -> 1460）の整数で保持する。
type ContractRecord struct {
	ID                string
	Title             string
	TotalAmount       int64
	MonthlyAmount     int64
	LateFeeRateBps    int64
	TotalInstallments int
	StartDate         time.Time
}

// PaymentRecord は payments テーブルから取得する月次支払い情報。
type PaymentRecord struct {
	ID                     string
	ContractID             string
	InstallmentNumber      int
	TargetYear             int
	TargetMonth            int
	Payday                 time.Time
	LegalDueDate           time.Time
	ExpectedAmount         int64
	PaidAmount             int64
	LateFeePaidAmount      int64
	PrincipalPaidAmount    int64
	LateFeeCarryoverAmount int64
	Status                 domain.PaymentStatus
	ReportNote             *string
	ReportedAt             *time.Time
	ApprovedAt             *time.Time
}

// ContractRepository は契約および月次支払い履歴を取得するデータアクセスインターフェース。
type ContractRepository interface {
	GetContractWithPayments(ctx context.Context, contractID string) (ContractRecord, []PaymentRecord, error)
}

// PostgresContractRepository は pgxpool を用いた ContractRepository 実装。
type PostgresContractRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresContractRepository は PostgresContractRepository を生成する。
func NewPostgresContractRepository(pool *pgxpool.Pool) *PostgresContractRepository {
	return &PostgresContractRepository{pool: pool}
}

// GetContractWithPayments は契約1件と、それに紐づく全月次支払いレコード（installment_number 昇順）を取得する。
func (r *PostgresContractRepository) GetContractWithPayments(
	ctx context.Context,
	contractID string,
) (ContractRecord, []PaymentRecord, error) {
	const contractQuery = `
		SELECT
			id::text,
			title,
			total_amount,
			monthly_amount,
			ROUND(late_fee_rate * 10000)::BIGINT AS late_fee_rate_bps,
			total_installments,
			start_date
		FROM contracts
		WHERE id = $1
	`

	var c ContractRecord
	err := r.pool.QueryRow(ctx, contractQuery, contractID).Scan(
		&c.ID,
		&c.Title,
		&c.TotalAmount,
		&c.MonthlyAmount,
		&c.LateFeeRateBps,
		&c.TotalInstallments,
		&c.StartDate,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ContractRecord{}, nil, ErrContractNotFound
		}
		return ContractRecord{}, nil, fmt.Errorf("query contract: %w", err)
	}

	const paymentsQuery = `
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
		WHERE contract_id = $1
		ORDER BY installment_number ASC
	`

	rows, err := r.pool.Query(ctx, paymentsQuery, contractID)
	if err != nil {
		return ContractRecord{}, nil, fmt.Errorf("query payments: %w", err)
	}
	defer rows.Close()

	payments := make([]PaymentRecord, 0, c.TotalInstallments)
	for rows.Next() {
		var p PaymentRecord
		var rawStatus string
		if err := rows.Scan(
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
		); err != nil {
			return ContractRecord{}, nil, fmt.Errorf("scan payment: %w", err)
		}
		p.Status = domain.PaymentStatus(rawStatus)
		payments = append(payments, p)
	}
	if err := rows.Err(); err != nil {
		return ContractRecord{}, nil, fmt.Errorf("iterate payments: %w", err)
	}

	return c, payments, nil
}
