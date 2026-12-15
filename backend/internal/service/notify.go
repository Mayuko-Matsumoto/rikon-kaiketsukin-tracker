package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/line"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
)

var (
	// ErrNotifyServiceNotConfigured はバッチ実行に必要な依存（Repository / LINE Client）が未設定の場合のエラー。
	ErrNotifyServiceNotConfigured = errors.New("notification batch dependencies are not configured")
)

// NotifyBatchInput は POST /api/v1/batch/notify の入力。
type NotifyBatchInput struct {
	// TargetDate は任意指定の実行対象日（YYYY-MM-DD, JST）。nil または空文字なら現在日（JST）を使用する。
	TargetDate *string
}

// SentNotificationItem はバッチ実行で送信処理を行った 1 件の結果（docs/design.md 2.4）。
type SentNotificationItem struct {
	PaymentID        string                      `json:"payment_id"`
	NotificationType repository.NotificationType `json:"notification_type"`
	DeliveryStatus   repository.DeliveryStatus   `json:"delivery_status"`
}

// NotifyBatchResponse は POST /api/v1/batch/notify のレスポンス（docs/design.md 2.4）。
type NotifyBatchResponse struct {
	ExecutedDate      string                 `json:"executed_date"`
	ProcessedCount    int                    `json:"processed_count"`
	SentNotifications []SentNotificationItem `json:"sent_notifications"`
	SkippedCount      int                    `json:"skipped_count"`
}

// NotifyService は日次リマインド・延滞督促バッチのユースケースを担う。
type NotifyService struct {
	repo       repository.NotificationRepository
	lineClient line.Client
	now        func() time.Time
}

// NewNotifyService は NotifyService を生成する。nowFunc が nil の場合は現在時刻（JST）を使用する。
func NewNotifyService(
	repo repository.NotificationRepository,
	lineClient line.Client,
	nowFunc func() time.Time,
) *NotifyService {
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().In(jstLocation) }
	}
	return &NotifyService{
		repo:       repo,
		lineClient: lineClient,
		now:        nowFunc,
	}
}

// ExecuteDailyNotificationBatch は指定日（省略時は JST 当日）の通知候補を抽出し、
// 原子的予約・最新支払状態検証・LINE 冪等送信・配信結果記録を順次実行する。
func (s *NotifyService) ExecuteDailyNotificationBatch(
	ctx context.Context,
	input NotifyBatchInput,
) (NotifyBatchResponse, error) {
	if s.repo == nil || s.lineClient == nil {
		return NotifyBatchResponse{}, ErrNotifyServiceNotConfigured
	}

	now := s.now().In(jstLocation)
	todayJST := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, jstLocation)
	targetDay := todayJST
	if input.TargetDate != nil && *input.TargetDate != "" {
		if strings.ContainsRune(*input.TargetDate, '\x00') {
			return NotifyBatchResponse{}, fmt.Errorf("%w: target_date must not contain NUL character", ErrInvalidInput)
		}
		raw := strings.TrimSpace(*input.TargetDate)
		if raw == "" {
			return NotifyBatchResponse{}, fmt.Errorf("%w: target_date must be YYYY-MM-DD", ErrInvalidInput)
		}
		parsed, err := time.ParseInLocation(dateLayout, raw, jstLocation)
		if err != nil || parsed.Year() < 1 {
			return NotifyBatchResponse{}, fmt.Errorf("%w: target_date must be YYYY-MM-DD", ErrInvalidInput)
		}
		if parsed.After(todayJST) {
			return NotifyBatchResponse{}, fmt.Errorf("%w: target_date must not be in the future", ErrInvalidInput)
		}
		targetDay = parsed
	}
	targetDateStr := targetDay.Format(dateLayout)

	candidates, err := s.repo.FindNotificationCandidates(ctx, targetDateStr, now)
	if err != nil {
		return NotifyBatchResponse{}, fmt.Errorf("find notification candidates: %w", err)
	}

	sentItems := make([]SentNotificationItem, 0, len(candidates))
	skippedCount := 0

	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return NotifyBatchResponse{}, fmt.Errorf("batch context cancelled before processing payment %s: %w", cand.Payment.ID, err)
		}

		// 送信先 LINE ユーザーID が未登録の契約は予約を作成せずスキップする
		if cand.LineUserID == nil || strings.TrimSpace(*cand.LineUserID) == "" {
			slog.WarnContext(
				ctx,
				"skipping notification because line_user_id is empty",
				"payment_id", cand.Payment.ID,
				"contract_id", cand.Payment.ContractID,
			)
			skippedCount++
			continue
		}

		notifType, notifiedDateStr, eligible := decideNotificationTarget(cand.Payment, targetDay)
		if !eligible {
			skippedCount++
			continue
		}

		// 予約用の仮本文を組み立て（UNKNOWN 回復時以外は Step c の最新レコード検証後に最新金額で再生成する）
		initialMsgBody, err := buildNotificationMessage(cand, notifType, targetDay)
		if err != nil {
			return NotifyBatchResponse{}, fmt.Errorf("build notification message for payment %s: %w", cand.Payment.ID, err)
		}

		// Step b: 送信権の原子的予約（新規 INSERT / FAILED 再試行 / UNKNOWN 回復）
		reserveNow := s.now().In(jstLocation)
		reservation, err := s.repo.ReserveNotification(
			ctx,
			cand.Payment.ID,
			notifiedDateStr,
			notifType,
			initialMsgBody,
			reserveNow,
		)
		if err != nil {
			return NotifyBatchResponse{}, fmt.Errorf("reserve notification for payment %s: %w", cand.Payment.ID, err)
		}
		if reservation.NeedsReconciliation {
			slog.WarnContext(
				ctx,
				"notification retry key expired (over 24h); manual reconciliation required",
				"payment_id", cand.Payment.ID,
				"log_id", reservation.LogID,
				"notification_type", string(notifType),
			)
			sentItems = append(sentItems, SentNotificationItem{
				PaymentID:        cand.Payment.ID,
				NotificationType: notifType,
				DeliveryStatus:   repository.DeliveryStatusNeedsReconciliation,
			})
			continue
		}
		if !reservation.Reserved {
			skippedCount++
			continue
		}

		// Step c: FOR UPDATE で最新支払ステータスを再検証し、PAID / REPORTED 遷移済みは除外、期限超過 PENDING は OVERDUE へ更新
		verifyNow := s.now().In(jstLocation)
		verification, err := s.repo.VerifyAndMarkOverdue(ctx, cand.Payment.ID, targetDateStr, verifyNow)
		if err != nil {
			if revertErr := s.repo.RevertReservation(ctx, reservation.LogID, reservation.LeaseOwner, reservation.PreviousStatus, s.now().In(jstLocation)); revertErr != nil {
				slog.ErrorContext(
					ctx,
					"failed to revert reservation after verification error",
					"payment_id", cand.Payment.ID,
					"log_id", reservation.LogID,
					"previous_status", string(reservation.PreviousStatus),
					"error", revertErr,
				)
			}
			return NotifyBatchResponse{}, fmt.Errorf("verify payment %s before notify: %w", cand.Payment.ID, err)
		}
		if !verification.Eligible {
			if revertErr := s.repo.RevertReservation(ctx, reservation.LogID, reservation.LeaseOwner, reservation.PreviousStatus, s.now().In(jstLocation)); revertErr != nil {
				slog.ErrorContext(
					ctx,
					"failed to revert reservation for ineligible payment",
					"payment_id", cand.Payment.ID,
					"log_id", reservation.LogID,
					"previous_status", string(reservation.PreviousStatus),
					"error", revertErr,
				)
			}
			skippedCount++
			continue
		}

		// Step d: X-Line-Retry-Key 付きで LINE Messaging API 呼び出し
		// UNKNOWN / 期限切れ PENDING 回復時は同一リトライキー・同一本文を維持し、
		// それ以外は FOR UPDATE で取得した最新残額から本文を再生成し、LINE 呼び出し前に DB へ確定保存する
		messageToSend := reservation.MessageBody
		if !reservation.ReuseOriginalBody {
			latestCand := cand
			latestCand.Payment = verification.Payment
			latestBody, err := buildNotificationMessage(latestCand, notifType, targetDay)
			if err != nil {
				if revertErr := s.repo.RevertReservation(ctx, reservation.LogID, reservation.LeaseOwner, reservation.PreviousStatus, s.now().In(jstLocation)); revertErr != nil {
					slog.ErrorContext(
						ctx,
						"failed to revert reservation after latest message build error",
						"payment_id", cand.Payment.ID,
						"log_id", reservation.LogID,
						"previous_status", string(reservation.PreviousStatus),
						"error", revertErr,
					)
				}
				return NotifyBatchResponse{}, fmt.Errorf("build latest notification message for payment %s: %w", cand.Payment.ID, err)
			}
			messageToSend = latestBody
			if err := s.repo.SavePreparedMessage(ctx, reservation.LogID, reservation.LeaseOwner, messageToSend, s.now().In(jstLocation)); err != nil {
				if revertErr := s.repo.RevertReservation(ctx, reservation.LogID, reservation.LeaseOwner, reservation.PreviousStatus, s.now().In(jstLocation)); revertErr != nil {
					slog.ErrorContext(
						ctx,
						"failed to revert reservation after prepared message save error",
						"payment_id", cand.Payment.ID,
						"log_id", reservation.LogID,
						"previous_status", string(reservation.PreviousStatus),
						"error", revertErr,
					)
				}
				return NotifyBatchResponse{}, fmt.Errorf("save prepared message for payment %s: %w", cand.Payment.ID, err)
			}
		}
		if strings.TrimSpace(messageToSend) == "" {
			messageToSend = initialMsgBody
		}

		outcome, pushErr := s.lineClient.PushTextMessage(
			ctx,
			strings.TrimSpace(*cand.LineUserID),
			messageToSend,
			reservation.RetryKey,
		)
		deliveryStatus := mapOutcomeToDeliveryStatus(outcome)
		if pushErr != nil {
			slog.WarnContext(
				ctx,
				"line push notification did not complete cleanly",
				"payment_id", cand.Payment.ID,
				"log_id", reservation.LogID,
				"notification_type", string(notifType),
				"delivery_status", string(deliveryStatus),
				"error", pushErr,
			)
		}

		recordNow := s.now().In(jstLocation)
		if err := s.repo.UpdateDeliveryStatus(ctx, reservation.LogID, reservation.LeaseOwner, deliveryStatus, messageToSend, recordNow); err != nil {
			slog.ErrorContext(
				ctx,
				"failed to persist notification delivery status (manual recovery may be required)",
				"payment_id", cand.Payment.ID,
				"log_id", reservation.LogID,
				"notification_type", string(notifType),
				"target_delivery_status", string(deliveryStatus),
				"error", err,
			)
			return NotifyBatchResponse{}, fmt.Errorf("record delivery status for payment %s: %w", cand.Payment.ID, err)
		}

		sentItems = append(sentItems, SentNotificationItem{
			PaymentID:        cand.Payment.ID,
			NotificationType: notifType,
			DeliveryStatus:   deliveryStatus,
		})
	}

	return NotifyBatchResponse{
		ExecutedDate:      targetDateStr,
		ProcessedCount:    len(sentItems),
		SentNotifications: sentItems,
		SkippedCount:      skippedCount,
	}, nil
}

// decideNotificationTarget は docs/design.md 4.2 の優先順位に従い通知種別と notified_date を決定する。
//   - legal_due_date < targetDay  -> (OVERDUE_REMIND, targetDay)
//   - legal_due_date == targetDay -> (DUE_TODAY, targetDay) ※ payday == legal_due_date の重複送信を防止
//   - payday <= targetDay < legal_due_date -> (PAYDAY_REMIND, payment.payday) ※ 期間内回復も含む
func decideNotificationTarget(
	p repository.PaymentRecord,
	targetDay time.Time,
) (repository.NotificationType, string, bool) {
	paydayJST := toJSTDate(p.Payday)
	legalDueJST := toJSTDate(p.LegalDueDate)
	targetDateStr := targetDay.Format(dateLayout)

	switch {
	case legalDueJST.Before(targetDay):
		return repository.NotificationTypeOverdueRemind, targetDateStr, true
	case legalDueJST.Equal(targetDay):
		return repository.NotificationTypeDueToday, targetDateStr, true
	case !targetDay.Before(paydayJST) && targetDay.Before(legalDueJST):
		return repository.NotificationTypePaydayRemind, paydayJST.Format(dateLayout), true
	default:
		return "", "", false
	}
}

func mapOutcomeToDeliveryStatus(outcome line.DeliveryOutcome) repository.DeliveryStatus {
	switch outcome {
	case line.DeliveryOutcomeSent:
		return repository.DeliveryStatusSent
	case line.DeliveryOutcomeUnknown:
		return repository.DeliveryStatusUnknown
	default:
		return repository.DeliveryStatusFailed
	}
}

func buildNotificationMessage(
	cand repository.NotificationCandidate,
	notifType repository.NotificationType,
	targetDay time.Time,
) (string, error) {
	snap, err := calculatePaymentBilling(cand.Payment, cand.LateFeeRateBps, targetDay)
	if err != nil {
		return "", err
	}

	legalDueStr := toJSTDate(cand.Payment.LegalDueDate).Format(dateLayout)
	switch notifType {
	case repository.NotificationTypePaydayRemind:
		return fmt.Sprintf(
			"【お振込のリマインド】%s（第%d回/%d年%d月分）の給与支給基準日です。法的支払期限（%s 23:59）までに残額 %d円 のお振込とアプリからの振込報告をお願いいたします。",
			cand.ContractTitle,
			cand.Payment.InstallmentNumber,
			cand.Payment.TargetYear,
			cand.Payment.TargetMonth,
			legalDueStr,
			snap.RemainingBillingAmount,
		), nil

	case repository.NotificationTypeDueToday:
		return fmt.Sprintf(
			"【本日が法的支払期限です】%s（第%d回/%d年%d月分）の支払期限は本日 %s 23:59 です。残額 %d円 をお振込のうえ、アプリから振込報告を行ってください。",
			cand.ContractTitle,
			cand.Payment.InstallmentNumber,
			cand.Payment.TargetYear,
			cand.Payment.TargetMonth,
			legalDueStr,
			snap.RemainingBillingAmount,
		), nil

	default:
		return fmt.Sprintf(
			"【支払期限超過のご連絡（延滞%d日目）】%s（第%d回/%d年%d月分・期限 %s）が未完済です。未払元本 %d円・未払遅延損害金 %d円（合計未払額 %d円）を速やかにお振込ください。",
			snap.OverdueDays,
			cand.ContractTitle,
			cand.Payment.InstallmentNumber,
			cand.Payment.TargetYear,
			cand.Payment.TargetMonth,
			legalDueStr,
			snap.RemainingPrincipalAmount,
			snap.UnpaidLateFeeAmount,
			snap.RemainingBillingAmount,
		), nil
	}
}
