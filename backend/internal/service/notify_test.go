package service_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/line"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

type memLogKey struct {
	paymentID        string
	notifiedDate     string
	notificationType repository.NotificationType
}

type memLogRecord struct {
	id          string
	status      repository.DeliveryStatus
	retryKey    string
	retryCount  int
	messageBody string
}

type memNotifyRepo struct {
	candidates     []repository.NotificationCandidate
	payments       map[string]repository.PaymentRecord
	logs           map[memLogKey]*memLogRecord
	logsByID       map[string]memLogKey
	onBeforeVerify func(paymentID string)
}

func newMemNotifyRepo(cands []repository.NotificationCandidate) *memNotifyRepo {
	payments := make(map[string]repository.PaymentRecord, len(cands))
	for _, c := range cands {
		payments[c.Payment.ID] = c.Payment
	}
	return &memNotifyRepo{
		candidates: cands,
		payments:   payments,
		logs:       make(map[memLogKey]*memLogRecord),
		logsByID:   make(map[string]memLogKey),
	}
}

func (m *memNotifyRepo) FindNotificationCandidates(_ context.Context, targetDate string) ([]repository.NotificationCandidate, error) {
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	targetDay, err := time.ParseInLocation("2006-01-02", targetDate, jst)
	if err != nil {
		return nil, err
	}

	out := make([]repository.NotificationCandidate, 0)
	for _, orig := range m.candidates {
		p := m.payments[orig.Payment.ID]
		payday := time.Date(p.Payday.Year(), p.Payday.Month(), p.Payday.Day(), 0, 0, 0, 0, jst)
		due := time.Date(p.LegalDueDate.Year(), p.LegalDueDate.Month(), p.LegalDueDate.Day(), 0, 0, 0, 0, jst)

		condA1 := payday.Equal(targetDay) && payday.Before(due) && p.Status == domain.PaymentStatusPending
		condA2 := false
		if payday.Before(targetDay) && targetDay.Before(due) && p.Status == domain.PaymentStatusPending {
			if l, ok := m.logs[memLogKey{
				paymentID:        p.ID,
				notifiedDate:     payday.Format("2006-01-02"),
				notificationType: repository.NotificationTypePaydayRemind,
			}]; ok && (l.status == repository.DeliveryStatusFailed || l.status == repository.DeliveryStatusUnknown) {
				condA2 = true
			}
		}
		condB := due.Equal(targetDay) && p.Status == domain.PaymentStatusPending
		condC := due.Before(targetDay) && (p.Status == domain.PaymentStatusPending || p.Status == domain.PaymentStatusOverdue)

		if condA1 || condA2 || condB || condC {
			cand := orig
			cand.Payment = p
			out = append(out, cand)
		}
	}
	return out, nil
}

func (m *memNotifyRepo) ReserveNotification(
	_ context.Context,
	paymentID string,
	notifiedDate string,
	notificationType repository.NotificationType,
	messageBody string,
	_ time.Time,
) (repository.ReservationResult, error) {
	key := memLogKey{
		paymentID:        paymentID,
		notifiedDate:     notifiedDate,
		notificationType: notificationType,
	}
	if existing, ok := m.logs[key]; ok {
		switch existing.status {
		case repository.DeliveryStatusSent, repository.DeliveryStatusPending:
			return repository.ReservationResult{Reserved: false}, nil
		case repository.DeliveryStatusFailed:
			existing.status = repository.DeliveryStatusPending
			existing.retryCount++
			existing.retryKey = uuid.NewString()
			existing.messageBody = messageBody
			return repository.ReservationResult{
				Reserved:       true,
				LogID:          existing.id,
				RetryKey:       existing.retryKey,
				MessageBody:    existing.messageBody,
				PreviousStatus: repository.DeliveryStatusFailed,
			}, nil
		case repository.DeliveryStatusUnknown:
			existing.status = repository.DeliveryStatusPending
			existing.retryCount++
			return repository.ReservationResult{
				Reserved:       true,
				LogID:          existing.id,
				RetryKey:       existing.retryKey,
				MessageBody:    existing.messageBody,
				PreviousStatus: repository.DeliveryStatusUnknown,
			}, nil
		default:
			return repository.ReservationResult{Reserved: false}, nil
		}
	}

	rec := &memLogRecord{
		id:          uuid.NewString(),
		status:      repository.DeliveryStatusPending,
		retryKey:    uuid.NewString(),
		retryCount:  0,
		messageBody: messageBody,
	}
	m.logs[key] = rec
	m.logsByID[rec.id] = key
	return repository.ReservationResult{
		Reserved:    true,
		LogID:       rec.id,
		RetryKey:    rec.retryKey,
		MessageBody: rec.messageBody,
	}, nil
}

func (m *memNotifyRepo) VerifyAndMarkOverdue(
	_ context.Context,
	paymentID string,
	targetDate string,
	_ time.Time,
) (repository.PaymentVerificationResult, error) {
	if m.onBeforeVerify != nil {
		m.onBeforeVerify(paymentID)
	}
	p, ok := m.payments[paymentID]
	if !ok {
		return repository.PaymentVerificationResult{Eligible: false}, nil
	}
	if p.Status == domain.PaymentStatusPaid || p.Status == domain.PaymentStatusReported {
		return repository.PaymentVerificationResult{Eligible: false, Payment: p}, nil
	}

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	targetDay, _ := time.ParseInLocation("2006-01-02", targetDate, jst)
	due := time.Date(p.LegalDueDate.Year(), p.LegalDueDate.Month(), p.LegalDueDate.Day(), 0, 0, 0, 0, jst)
	if p.Status == domain.PaymentStatusPending && due.Before(targetDay) {
		p.Status = domain.PaymentStatusOverdue
		m.payments[paymentID] = p
	}
	return repository.PaymentVerificationResult{Eligible: true, Payment: p}, nil
}

func (m *memNotifyRepo) RevertReservation(_ context.Context, logID string, previousStatus repository.DeliveryStatus, _ time.Time) error {
	key, ok := m.logsByID[logID]
	if !ok {
		return nil
	}
	rec, exists := m.logs[key]
	if !exists || rec.status != repository.DeliveryStatusPending {
		return nil
	}
	if previousStatus == "" {
		delete(m.logs, key)
		delete(m.logsByID, logID)
		return nil
	}
	rec.status = previousStatus
	if rec.retryCount > 0 {
		rec.retryCount--
	}
	return nil
}

func (m *memNotifyRepo) UpdateDeliveryStatus(_ context.Context, logID string, status repository.DeliveryStatus, messageBody string, _ time.Time) error {
	key, ok := m.logsByID[logID]
	if !ok {
		return repository.ErrNotificationLogNotFound
	}
	rec := m.logs[key]
	if rec.status != repository.DeliveryStatusPending {
		return repository.ErrNotificationLogNotFound
	}
	rec.status = status
	if messageBody != "" {
		rec.messageBody = messageBody
	}
	return nil
}

type recordedPush struct {
	userID   string
	message  string
	retryKey string
}

type stubLineClient struct {
	calls     []recordedPush
	outcomes  []line.DeliveryOutcome
	errs      []error
	callIndex int
}

func (s *stubLineClient) PushTextMessage(_ context.Context, lineUserID, message, retryKey string) (line.DeliveryOutcome, error) {
	s.calls = append(s.calls, recordedPush{
		userID:   lineUserID,
		message:  message,
		retryKey: retryKey,
	})
	idx := s.callIndex
	s.callIndex++
	outcome := line.DeliveryOutcomeSent
	if idx < len(s.outcomes) {
		outcome = s.outcomes[idx]
	}
	var err error
	if idx < len(s.errs) {
		err = s.errs[idx]
	}
	return outcome, err
}

func TestNotifyService_ExecuteDailyNotificationBatch(t *testing.T) {
	t.Parallel()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	lineUID := "U0123456789abcdef"

	makeCandidate := func(id string, payday, legalDue time.Time, status domain.PaymentStatus) repository.NotificationCandidate {
		return repository.NotificationCandidate{
			Payment: repository.PaymentRecord{
				ID:                id,
				ContractID:        "c1a2b3c4-0000-4000-8000-000000000001",
				InstallmentNumber: 8,
				TargetYear:        payday.Year(),
				TargetMonth:       int(payday.Month()),
				Payday:            payday,
				LegalDueDate:      legalDue,
				ExpectedAmount:    100000,
				Status:            status,
			},
			ContractTitle:     "離婚解決金分割支払合意",
			LateFeeRateBps:    1460,
			TotalInstallments: 20,
			LineUserID:        &lineUID,
		}
	}

	t.Run("同日にバッチを2回実行しても二重送信されない（冪等性）", func(t *testing.T) {
		t.Parallel()

		cand := makeCandidate(
			"d1a2b3c4-0000-4000-8000-000000000008",
			time.Date(2026, time.October, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.October, 31, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.October, 30, 9, 0, 0, 0, jst)
		})

		res1, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("1st run error: %v", err)
		}
		if res1.ExecutedDate != "2026-10-30" || res1.ProcessedCount != 1 || res1.SkippedCount != 0 {
			t.Fatalf("1st run = %+v", res1)
		}
		if res1.SentNotifications[0].NotificationType != repository.NotificationTypePaydayRemind || res1.SentNotifications[0].DeliveryStatus != repository.DeliveryStatusSent {
			t.Fatalf("1st sent item = %+v", res1.SentNotifications[0])
		}

		// 同日2回目実行は SENT によりスキップされ LINE API は呼ばれない
		res2, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("2nd run error: %v", err)
		}
		if res2.ProcessedCount != 0 || res2.SkippedCount != 1 || len(res2.SentNotifications) != 0 {
			t.Fatalf("2nd run = %+v, want processed=0 skipped=1", res2)
		}
		if len(lineStub.calls) != 1 {
			t.Errorf("line push count = %d, want 1", len(lineStub.calls))
		}
	})

	t.Run("payday==legal_due_dateの月はDUE_TODAYのみ1通送信（PAYDAY_REMINDと重複しない）", func(t *testing.T) {
		t.Parallel()

		cand := makeCandidate(
			"d1a2b3c4-0000-4000-8000-000000000009",
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.November, 30, 9, 0, 0, 0, jst)
		})

		res, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ProcessedCount != 1 || res.SentNotifications[0].NotificationType != repository.NotificationTypeDueToday {
			t.Fatalf("res = %+v, want 1 DUE_TODAY", res)
		}
	})

	t.Run("FAILEDからは新規line_retry_keyで再試行してSENTへ遷移する", func(t *testing.T) {
		t.Parallel()

		cand := makeCandidate(
			"d1a2b3c4-0000-4000-8000-000000000009",
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{
			outcomes: []line.DeliveryOutcome{line.DeliveryOutcomeFailed, line.DeliveryOutcomeSent},
			errs:     []error{fmt.Errorf("line push API returned HTTP 500"), nil},
		}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.November, 30, 9, 0, 0, 0, jst)
		})

		res1, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("1st run error: %v", err)
		}
		if res1.SentNotifications[0].DeliveryStatus != repository.DeliveryStatusFailed {
			t.Fatalf("1st status = %s, want FAILED", res1.SentNotifications[0].DeliveryStatus)
		}

		res2, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("2nd run error: %v", err)
		}
		if res2.SentNotifications[0].DeliveryStatus != repository.DeliveryStatusSent {
			t.Fatalf("2nd status = %s, want SENT", res2.SentNotifications[0].DeliveryStatus)
		}
		if len(lineStub.calls) != 2 {
			t.Fatalf("line calls = %d, want 2", len(lineStub.calls))
		}
		if lineStub.calls[0].retryKey == lineStub.calls[1].retryKey {
			t.Errorf("FAILED retry must issue a new retryKey, both were %q", lineStub.calls[0].retryKey)
		}
	})

	t.Run("UNKNOWNからは同一line_retry_keyを維持して回復しSENTへ遷移する", func(t *testing.T) {
		t.Parallel()

		// 5/29(金)給料日・5/31(日)法的期限 → 5/29にUNKNOWN→5/30(土)の期間内回復で同一キー維持を検証
		cand := makeCandidate(
			"d1a2b3c4-0000-4000-8000-000000000003",
			time.Date(2026, time.May, 29, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.May, 31, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{
			outcomes: []line.DeliveryOutcome{line.DeliveryOutcomeUnknown, line.DeliveryOutcomeSent},
			errs:     []error{context.DeadlineExceeded, nil},
		}
		current := time.Date(2026, time.May, 29, 9, 0, 0, 0, jst)
		svc := service.NewNotifyService(repo, lineStub, func() time.Time { return current })

		res1, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("1st run error: %v", err)
		}
		if res1.SentNotifications[0].NotificationType != repository.NotificationTypePaydayRemind ||
			res1.SentNotifications[0].DeliveryStatus != repository.DeliveryStatusUnknown {
			t.Fatalf("1st run item = %+v", res1.SentNotifications[0])
		}

		// 翌日 5/30（payday < 5/30 < legal_due_date 5/31）の日次実行で PAYDAY_REMIND が同一キーで回復
		current = time.Date(2026, time.May, 30, 9, 0, 0, 0, jst)
		res2, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("2nd run error: %v", err)
		}
		if res2.ProcessedCount != 1 ||
			res2.SentNotifications[0].NotificationType != repository.NotificationTypePaydayRemind ||
			res2.SentNotifications[0].DeliveryStatus != repository.DeliveryStatusSent {
			t.Fatalf("2nd run = %+v", res2)
		}
		if len(lineStub.calls) != 2 {
			t.Fatalf("line calls = %d, want 2", len(lineStub.calls))
		}
		if lineStub.calls[0].retryKey != lineStub.calls[1].retryKey {
			t.Errorf("UNKNOWN recovery must reuse identical retryKey: 1st=%q 2nd=%q", lineStub.calls[0].retryKey, lineStub.calls[1].retryKey)
		}
	})

	t.Run("未完了PAYDAY_REMINDは法的期限当日(5/31)には回復を打ち切りDUE_TODAYを優先する", func(t *testing.T) {
		t.Parallel()

		cand := makeCandidate(
			"d1a2b3c4-0000-4000-8000-000000000003",
			time.Date(2026, time.May, 29, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.May, 31, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{
			outcomes: []line.DeliveryOutcome{line.DeliveryOutcomeFailed, line.DeliveryOutcomeSent},
			errs:     []error{errors.New("500"), nil},
		}
		current := time.Date(2026, time.May, 29, 9, 0, 0, 0, jst)
		svc := service.NewNotifyService(repo, lineStub, func() time.Time { return current })

		if _, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{}); err != nil {
			t.Fatalf("day1 error: %v", err)
		}

		// 法的期限当日 5/31 は DUE_TODAY が 1 通のみ送信される
		current = time.Date(2026, time.May, 31, 9, 0, 0, 0, jst)
		resDue, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("due day error: %v", err)
		}
		if resDue.ProcessedCount != 1 || resDue.SentNotifications[0].NotificationType != repository.NotificationTypeDueToday {
			t.Fatalf("due day res = %+v, want DUE_TODAY", resDue)
		}
	})

	t.Run("予約直後にPAIDへ遷移していた支払いは予約キャンセルして通知除外される", func(t *testing.T) {
		t.Parallel()

		const pid = "d1a2b3c4-0000-4000-8000-000000000009"
		cand := makeCandidate(
			pid,
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		// 候補抽出・予約の直後、FOR UPDATE 再検証の瞬間に債権者承認で PAID になった競合を再現
		repo.onBeforeVerify = func(paymentID string) {
			p := repo.payments[paymentID]
			p.Status = domain.PaymentStatusPaid
			repo.payments[paymentID] = p
		}
		lineStub := &stubLineClient{}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.December, 3, 9, 0, 0, 0, jst)
		})

		res, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ProcessedCount != 0 || res.SkippedCount != 1 {
			t.Fatalf("res = %+v, want processed=0 skipped=1", res)
		}
		if len(lineStub.calls) != 0 {
			t.Errorf("LINE must not be called for PAID payment, got %d calls", len(lineStub.calls))
		}
		if len(repo.logs) != 0 {
			t.Errorf("PENDING reservation must be cancelled, remaining logs = %d", len(repo.logs))
		}
	})

	t.Run("法的期限超過かつPENDINGの支払いはOVERDUEへ更新された上でOVERDUE_REMINDが送信される", func(t *testing.T) {
		t.Parallel()

		const pid = "d1a2b3c4-0000-4000-8000-000000000009"
		cand := makeCandidate(
			pid,
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.December, 3, 9, 0, 0, 0, jst)
		})

		res, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ProcessedCount != 1 || res.SentNotifications[0].NotificationType != repository.NotificationTypeOverdueRemind {
			t.Fatalf("res = %+v", res)
		}
		if repo.payments[pid].Status != domain.PaymentStatusOverdue {
			t.Errorf("payment status = %s, want OVERDUE", repo.payments[pid].Status)
		}
	})

	t.Run("target_dateの任意指定・不正日付エラー・line_user_id未設定スキップ", func(t *testing.T) {
		t.Parallel()

		candNoLine := makeCandidate(
			"d1a2b3c4-0000-4000-8000-000000000009",
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		candNoLine.LineUserID = nil

		repo := newMemNotifyRepo([]repository.NotificationCandidate{candNoLine})
		lineStub := &stubLineClient{}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.January, 1, 9, 0, 0, 0, jst)
		})

		badDate := "2026/11/30"
		if _, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{TargetDate: &badDate}); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("bad target_date err = %v, want ErrInvalidInput", err)
		}

		for _, invalid := range []string{"0000-01-01", "   ", "2026-11-30\x00"} {
			v := invalid
			if _, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{TargetDate: &v}); !errors.Is(err, service.ErrInvalidInput) {
				t.Fatalf("invalid target_date %q err = %v, want ErrInvalidInput", invalid, err)
			}
		}

		validDate := "2026-11-30"
		res, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{TargetDate: &validDate})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ExecutedDate != "2026-11-30" || res.ProcessedCount != 0 || res.SkippedCount != 1 {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("UNKNOWN再確保直後にREPORTED→差し戻しされても元のline_retry_keyが消失せず維持される", func(t *testing.T) {
		t.Parallel()

		const pid = "d1a2b3c4-0000-4000-8000-000000000003"
		cand := makeCandidate(
			pid,
			time.Date(2026, time.May, 29, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.May, 31, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		lineStub := &stubLineClient{
			outcomes: []line.DeliveryOutcome{line.DeliveryOutcomeUnknown, line.DeliveryOutcomeSent},
			errs:     []error{context.DeadlineExceeded, nil},
		}
		current := time.Date(2026, time.May, 29, 9, 0, 0, 0, jst)
		svc := service.NewNotifyService(repo, lineStub, func() time.Time { return current })

		// 1回目(5/29): タイムアウトで UNKNOWN（retryKey=K1）
		if _, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{}); err != nil {
			t.Fatalf("day1 error: %v", err)
		}
		originalKey := lineStub.calls[0].retryKey

		// 2回目(5/30): 再確保直前に REPORTED になり VerifyAndMarkOverdue でスキップ→UNKNOWN へ復元（削除されない）
		current = time.Date(2026, time.May, 30, 9, 0, 0, 0, jst)
		repo.onBeforeVerify = func(paymentID string) {
			p := repo.payments[paymentID]
			p.Status = domain.PaymentStatusReported
			repo.payments[paymentID] = p
		}
		resSkip, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("day2 skip error: %v", err)
		}
		if resSkip.ProcessedCount != 0 || resSkip.SkippedCount != 1 {
			t.Fatalf("day2 skip res = %+v", resSkip)
		}
		if len(repo.logs) != 1 {
			t.Fatalf("UNKNOWN log must be preserved, got %d logs", len(repo.logs))
		}

		// 差し戻し（PENDING 復帰）後に再度バッチ実行しても K1 がそのまま維持される
		repo.onBeforeVerify = nil
		p := repo.payments[pid]
		p.Status = domain.PaymentStatusPending
		repo.payments[pid] = p

		resRecover, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("day2 recover error: %v", err)
		}
		if resRecover.ProcessedCount != 1 || resRecover.SentNotifications[0].DeliveryStatus != repository.DeliveryStatusSent {
			t.Fatalf("day2 recover res = %+v", resRecover)
		}
		if len(lineStub.calls) != 2 || lineStub.calls[1].retryKey != originalKey {
			t.Errorf("retryKey must be preserved as %q, got calls=%+v", originalKey, lineStub.calls)
		}
	})

	t.Run("一部入金承認と競合してもFOR UPDATE検証後の最新残額でLINE通知が送信される", func(t *testing.T) {
		t.Parallel()

		const pid = "d1a2b3c4-0000-4000-8000-000000000009"
		cand := makeCandidate(
			pid,
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC),
			domain.PaymentStatusPending,
		)
		repo := newMemNotifyRepo([]repository.NotificationCandidate{cand})
		approvedAt := time.Date(2026, time.November, 30, 8, 59, 0, 0, jst)
		repo.onBeforeVerify = func(paymentID string) {
			p := repo.payments[paymentID]
			p.PaidAmount = 50000
			p.PrincipalPaidAmount = 50000
			p.ApprovedAt = &approvedAt
			repo.payments[paymentID] = p
		}
		lineStub := &stubLineClient{}
		svc := service.NewNotifyService(repo, lineStub, func() time.Time {
			return time.Date(2026, time.November, 30, 9, 0, 0, 0, jst)
		})

		res, err := svc.ExecuteDailyNotificationBatch(context.Background(), service.NotifyBatchInput{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ProcessedCount != 1 || len(lineStub.calls) != 1 {
			t.Fatalf("unexpected result: res=%+v calls=%d", res, len(lineStub.calls))
		}
		if !strings.Contains(lineStub.calls[0].message, "50000円") {
			t.Errorf("expected latest remaining amount 50000円 in message, got %q", lineStub.calls[0].message)
		}
	})
}
