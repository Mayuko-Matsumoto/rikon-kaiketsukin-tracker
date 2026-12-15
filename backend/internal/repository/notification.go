package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
)

// NotificationType は notification_logs.notification_type の種別を表す。
type NotificationType string

const (
	NotificationTypePaydayRemind  NotificationType = "PAYDAY_REMIND"
	NotificationTypeDueToday      NotificationType = "DUE_TODAY"
	NotificationTypeOverdueRemind NotificationType = "OVERDUE_REMIND"
)

// DeliveryStatus は notification_logs.delivery_status の配信状態を表す。
type DeliveryStatus string

const (
	DeliveryStatusPending DeliveryStatus = "PENDING"
	DeliveryStatusSent    DeliveryStatus = "SENT"
	DeliveryStatusFailed  DeliveryStatus = "FAILED"
	DeliveryStatusUnknown DeliveryStatus = "UNKNOWN"
)

var (
	// ErrNotificationLogNotFound は更新対象の通知ログが存在しない（または想定ステータスでない）場合のエラー。
	ErrNotificationLogNotFound = errors.New("notification log not found or not pending")
)

// NotificationCandidate は日次バッチで抽出された通知候補（支払＋親契約情報）。
type NotificationCandidate struct {
	Payment           PaymentRecord
	ContractTitle     string
	LateFeeRateBps    int64
	TotalInstallments int
	LineUserID        *string
}

// ReservationResult は送信権の原子的予約結果を表す。
// Reserved が false の場合は既送信・処理中・他ワーカー競合によりスキップすべきことを示す。
// PreviousStatus は予約前の状態（新規 INSERT 時は空文字、再確保時は FAILED / UNKNOWN）を保持する。
type ReservationResult struct {
	Reserved       bool
	LogID          string
	RetryKey       string
	MessageBody    string
	PreviousStatus DeliveryStatus
}

// PaymentVerificationResult は送信直前の最新支払レコード検証・延滞更新の結果を表す。
type PaymentVerificationResult struct {
	Eligible bool
	Payment  PaymentRecord
}

// NotificationRepository は日次通知バッチの永続化操作（候補抽出・原子的予約・延滞更新・結果記録）を担う。
type NotificationRepository interface {
	FindNotificationCandidates(ctx context.Context, targetDate string) ([]NotificationCandidate, error)
	ReserveNotification(
		ctx context.Context,
		paymentID string,
		notifiedDate string,
		notificationType NotificationType,
		messageBody string,
		now time.Time,
	) (ReservationResult, error)
	VerifyAndMarkOverdue(
		ctx context.Context,
		paymentID string,
		targetDate string,
		now time.Time,
	) (PaymentVerificationResult, error)
	RevertReservation(ctx context.Context, logID string, previousStatus DeliveryStatus, now time.Time) error
	UpdateDeliveryStatus(ctx context.Context, logID string, status DeliveryStatus, messageBody string, now time.Time) error
}

// PostgresNotificationRepository は pgxpool を用いた NotificationRepository 実装。
type PostgresNotificationRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresNotificationRepository は PostgresNotificationRepository を生成する。
func NewPostgresNotificationRepository(pool *pgxpool.Pool) *PostgresNotificationRepository {
	return &PostgresNotificationRepository{pool: pool}
}

// FindNotificationCandidates は docs/design.md 4.2（条件 A-1 / A-2 / B / C）に基づき通知候補を抽出する。
func (r *PostgresNotificationRepository) FindNotificationCandidates(
	ctx context.Context,
	targetDate string,
) ([]NotificationCandidate, error) {
	const query = `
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
			c.title,
			ROUND(c.late_fee_rate * 10000)::BIGINT AS late_fee_rate_bps,
			c.total_installments,
			c.line_user_id
		FROM payments p
		INNER JOIN contracts c ON c.id = p.contract_id
		WHERE
			(p.payday = $1::date AND p.payday < p.legal_due_date AND p.status = 'PENDING')
			OR (
				p.payday < $1::date
				AND $1::date < p.legal_due_date
				AND p.status = 'PENDING'
				AND EXISTS (
					SELECT 1
					FROM notification_logs nl
					WHERE nl.payment_id = p.id
						AND nl.notified_date = p.payday
						AND nl.notification_type = 'PAYDAY_REMIND'
						AND nl.delivery_status IN ('FAILED', 'UNKNOWN')
				)
			)
			OR (p.legal_due_date = $1::date AND p.status = 'PENDING')
			OR (p.legal_due_date < $1::date AND p.status IN ('PENDING', 'OVERDUE'))
		ORDER BY p.legal_due_date ASC, p.installment_number ASC
	`

	rows, err := r.pool.Query(ctx, query, targetDate)
	if err != nil {
		return nil, fmt.Errorf("query notification candidates: %w", err)
	}
	defer rows.Close()

	candidates := make([]NotificationCandidate, 0)
	for rows.Next() {
		var c NotificationCandidate
		var rawStatus string
		if err := rows.Scan(
			&c.Payment.ID,
			&c.Payment.ContractID,
			&c.Payment.InstallmentNumber,
			&c.Payment.TargetYear,
			&c.Payment.TargetMonth,
			&c.Payment.Payday,
			&c.Payment.LegalDueDate,
			&c.Payment.ExpectedAmount,
			&c.Payment.PaidAmount,
			&c.Payment.LateFeePaidAmount,
			&c.Payment.PrincipalPaidAmount,
			&c.Payment.LateFeeCarryoverAmount,
			&rawStatus,
			&c.Payment.ReportNote,
			&c.Payment.ReportedAt,
			&c.Payment.ApprovedAt,
			&c.ContractTitle,
			&c.LateFeeRateBps,
			&c.TotalInstallments,
			&c.LineUserID,
		); err != nil {
			return nil, fmt.Errorf("scan notification candidate: %w", err)
		}
		c.Payment.Status = domain.PaymentStatus(rawStatus)
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notification candidates: %w", err)
	}

	return candidates, nil
}

// ReserveNotification は notification_logs の複合ユニーク制約と条件付き UPDATE を用いて送信権を原子的に確保する。
//   - 新規: PENDING / 新規 UUID で INSERT
//   - SENT / PENDING: 二重送信防止のため Reserved=false でスキップ
//   - FAILED: 新規 UUID を発行し retry_count+1 で PENDING へ再確保
//   - UNKNOWN: 既存の line_retry_key と message_body を維持したまま retry_count+1 で PENDING へ再確保
func (r *PostgresNotificationRepository) ReserveNotification(
	ctx context.Context,
	paymentID string,
	notifiedDate string,
	notificationType NotificationType,
	messageBody string,
	now time.Time,
) (ReservationResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return ReservationResult{}, fmt.Errorf("begin reserve notification tx: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	newRetryKey := uuid.NewString()

	const insertQuery = `
		INSERT INTO notification_logs (
			payment_id,
			notified_date,
			notification_type,
			delivery_status,
			line_retry_key,
			retry_count,
			message_body,
			created_at,
			updated_at
		)
		VALUES ($1, $2::date, $3, 'PENDING', $4::uuid, 0, $5, $6, $6)
		ON CONFLICT (payment_id, notified_date, notification_type) DO NOTHING
		RETURNING id::text, line_retry_key::text, message_body
	`

	var res ReservationResult
	err = tx.QueryRow(
		ctx,
		insertQuery,
		paymentID,
		notifiedDate,
		string(notificationType),
		newRetryKey,
		messageBody,
		now,
	).Scan(&res.LogID, &res.RetryKey, &res.MessageBody)
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return ReservationResult{}, fmt.Errorf("commit new reservation tx: %w", err)
		}
		res.Reserved = true
		return res, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ReservationResult{}, fmt.Errorf("insert notification reservation: %w", err)
	}

	// 既存ログが存在する場合は行ロックで状態を確認し、FAILED / UNKNOWN のみ条件付き UPDATE で再確保する
	const selectExistingQuery = `
		SELECT id::text, delivery_status, line_retry_key::text, message_body
		FROM notification_logs
		WHERE payment_id = $1 AND notified_date = $2::date AND notification_type = $3
		FOR UPDATE
	`
	var (
		existingID     string
		existingStatus string
		existingKey    string
		existingBody   string
	)
	if err := tx.QueryRow(ctx, selectExistingQuery, paymentID, notifiedDate, string(notificationType)).Scan(
		&existingID,
		&existingStatus,
		&existingKey,
		&existingBody,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// 競合直後に他ワーカーがキャンセル削除したケースは安全にスキップ
			return ReservationResult{Reserved: false}, nil
		}
		return ReservationResult{}, fmt.Errorf("select existing notification log: %w", err)
	}

	switch DeliveryStatus(existingStatus) {
	case DeliveryStatusSent, DeliveryStatusPending:
		return ReservationResult{Reserved: false}, nil

	case DeliveryStatusFailed:
		retryKey := uuid.NewString()
		const updateFailedQuery = `
			UPDATE notification_logs
			SET delivery_status = 'PENDING',
			    retry_count = retry_count + 1,
			    line_retry_key = $2::uuid,
			    message_body = $3,
			    updated_at = $4
			WHERE id = $1 AND delivery_status = 'FAILED'
			RETURNING id::text, line_retry_key::text, message_body
		`
		if err := tx.QueryRow(ctx, updateFailedQuery, existingID, retryKey, messageBody, now).Scan(
			&res.LogID,
			&res.RetryKey,
			&res.MessageBody,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ReservationResult{Reserved: false}, nil
			}
			return ReservationResult{}, fmt.Errorf("re-reserve failed notification: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return ReservationResult{}, fmt.Errorf("commit failed retry reservation tx: %w", err)
		}
		res.Reserved = true
		res.PreviousStatus = DeliveryStatusFailed
		return res, nil

	case DeliveryStatusUnknown:
		// UNKNOWN は LINE 側へ前回到達済みの可能性があるため、既存の line_retry_key と本文を維持して再送する
		const updateUnknownQuery = `
			UPDATE notification_logs
			SET delivery_status = 'PENDING',
			    retry_count = retry_count + 1,
			    updated_at = $2
			WHERE id = $1 AND delivery_status = 'UNKNOWN'
			RETURNING id::text, line_retry_key::text, message_body
		`
		if err := tx.QueryRow(ctx, updateUnknownQuery, existingID, now).Scan(
			&res.LogID,
			&res.RetryKey,
			&res.MessageBody,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ReservationResult{Reserved: false}, nil
			}
			return ReservationResult{}, fmt.Errorf("re-reserve unknown notification: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return ReservationResult{}, fmt.Errorf("commit unknown recovery reservation tx: %w", err)
		}
		res.Reserved = true
		res.PreviousStatus = DeliveryStatusUnknown
		return res, nil

	default:
		return ReservationResult{Reserved: false}, nil
	}
}

// VerifyAndMarkOverdue は payments 行を FOR UPDATE でロックして最新ステータスを再検証し、
// PAID / REPORTED に遷移済みの支払いを除外するとともに、法的期限超過かつ PENDING の支払いを OVERDUE へ更新する。
func (r *PostgresNotificationRepository) VerifyAndMarkOverdue(
	ctx context.Context,
	paymentID string,
	targetDate string,
	now time.Time,
) (PaymentVerificationResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return PaymentVerificationResult{}, fmt.Errorf("begin verify payment tx: %w", err)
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
	if err := tx.QueryRow(ctx, selectQuery, paymentID).Scan(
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
		if errors.Is(err, pgx.ErrNoRows) {
			return PaymentVerificationResult{Eligible: false}, nil
		}
		return PaymentVerificationResult{}, fmt.Errorf("select payment for notify verification: %w", err)
	}
	p.Status = domain.PaymentStatus(rawStatus)

	if p.Status == domain.PaymentStatusPaid || p.Status == domain.PaymentStatusReported {
		return PaymentVerificationResult{Eligible: false, Payment: p}, nil
	}

	// 法的支払期限超過かつ PENDING の場合は条件付き UPDATE で OVERDUE へ遷移
	if p.Status == domain.PaymentStatusPending {
		const markOverdueQuery = `
			UPDATE payments
			SET status = 'OVERDUE',
			    updated_at = $2
			WHERE id = $1 AND status = 'PENDING' AND legal_due_date < $3::date
		`
		cmdTag, err := tx.Exec(ctx, markOverdueQuery, paymentID, now, targetDate)
		if err != nil {
			return PaymentVerificationResult{}, fmt.Errorf("mark payment overdue: %w", err)
		}
		if cmdTag.RowsAffected() > 0 {
			p.Status = domain.PaymentStatusOverdue
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return PaymentVerificationResult{}, fmt.Errorf("commit verify payment tx: %w", err)
	}

	return PaymentVerificationResult{
		Eligible: true,
		Payment:  p,
	}, nil
}

// RevertReservation は送信前に検証エラーまたは PAID / REPORTED 遷移が判明した場合に PENDING 予約を巻き戻す。
// 新規 INSERT 予約（previousStatus==""）のみ削除し、FAILED / UNKNOWN からの再確保だった場合は
// line_retry_key と回復履歴を失わないよう元の delivery_status へ復元する。
func (r *PostgresNotificationRepository) RevertReservation(
	ctx context.Context,
	logID string,
	previousStatus DeliveryStatus,
	now time.Time,
) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()

	if previousStatus == "" {
		const deleteQuery = `
			DELETE FROM notification_logs
			WHERE id = $1 AND delivery_status = 'PENDING'
		`
		if _, err := r.pool.Exec(cleanupCtx, deleteQuery, logID); err != nil {
			return fmt.Errorf("delete new notification reservation: %w", err)
		}
		return nil
	}

	const restoreQuery = `
		UPDATE notification_logs
		SET delivery_status = $2,
		    retry_count = GREATEST(0, retry_count - 1),
		    updated_at = $3
		WHERE id = $1 AND delivery_status = 'PENDING'
	`
	if _, err := r.pool.Exec(cleanupCtx, restoreQuery, logID, string(previousStatus), now); err != nil {
		return fmt.Errorf("restore previous notification status: %w", err)
	}
	return nil
}

// UpdateDeliveryStatus は LINE 送信結果（SENT / FAILED / UNKNOWN）と確定本文を notification_logs へ記録する。
// 外部 API のタイムアウト直後でも確実に結果を永続化できるよう、親コンテキストのキャンセルから独立した短いタイムアウトを使用する。
func (r *PostgresNotificationRepository) UpdateDeliveryStatus(
	ctx context.Context,
	logID string,
	status DeliveryStatus,
	messageBody string,
	now time.Time,
) error {
	updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()

	const updateQuery = `
		UPDATE notification_logs
		SET delivery_status = $2,
		    message_body = COALESCE(NULLIF($3, ''), message_body),
		    updated_at = $4
		WHERE id = $1 AND delivery_status = 'PENDING'
	`
	cmdTag, err := r.pool.Exec(updateCtx, updateQuery, logID, string(status), messageBody, now)
	if err != nil {
		return fmt.Errorf("update notification delivery status: %w", err)
	}
	if cmdTag.RowsAffected() == 0 {
		return ErrNotificationLogNotFound
	}
	return nil
}
