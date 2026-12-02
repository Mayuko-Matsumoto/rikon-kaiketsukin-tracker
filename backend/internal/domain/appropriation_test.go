package domain_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
)

func TestApplyPayment(t *testing.T) {
	t.Parallel()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	dueDate := time.Date(2026, time.November, 30, 0, 0, 0, 0, jst)

	tests := []struct {
		name              string
		expectedPrincipal int64
		accruedLateFee    int64
		totalPaidAmount   int64
		legalDueDate      time.Time
		now               time.Time
		want              domain.AppropriationResult
		wantErr           error
	}{
		{
			name:              "期日内の全額完済: PAIDへ遷移",
			expectedPrincipal: 100000,
			accruedLateFee:    0,
			totalPaidAmount:   100000,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.November, 30, 20, 30, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        0,
				PrincipalPaidAmount:      100000,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 0,
				TotalBillingAmount:       100000,
				RemainingBillingAmount:   0,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusPaid,
			},
		},
		{
			name:              "延滞3日目の全額完済(元本+損害金): PAIDへ遷移",
			expectedPrincipal: 100000,
			accruedLateFee:    120,
			totalPaidAmount:   100120,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.December, 3, 10, 0, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        120,
				PrincipalPaidAmount:      100000,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 0,
				TotalBillingAmount:       100120,
				RemainingBillingAmount:   0,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusPaid,
			},
		},
		{
			name:              "延滞時の一部入金(設計書3.3章例: 50,000円): 損害金120円→元本49,880円充当でOVERDUE維持",
			expectedPrincipal: 100000,
			accruedLateFee:    120,
			totalPaidAmount:   50000,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.December, 3, 10, 0, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        120,
				PrincipalPaidAmount:      49880,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 50120,
				TotalBillingAmount:       100120,
				RemainingBillingAmount:   50120,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusOverdue,
			},
		},
		{
			name:              "延滞時の少額入金(損害金未満100円): 損害金のみ一部充当・元本全額残でOVERDUE",
			expectedPrincipal: 100000,
			accruedLateFee:    120,
			totalPaidAmount:   100,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.December, 3, 10, 0, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        100,
				PrincipalPaidAmount:      0,
				RemainingLateFeeAmount:   20,
				RemainingPrincipalAmount: 100000,
				TotalBillingAmount:       100120,
				RemainingBillingAmount:   100020,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusOverdue,
			},
		},
		{
			name:              "延滞時に元本同額(100,000円)のみ入金: 損害金優先充当のため未払元本120円が残りPAIDにならない",
			expectedPrincipal: 100000,
			accruedLateFee:    120,
			totalPaidAmount:   100000,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.December, 3, 10, 0, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        120,
				PrincipalPaidAmount:      99880,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 120,
				TotalBillingAmount:       100120,
				RemainingBillingAmount:   120,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusOverdue,
			},
		},
		{
			name:              "期日内の一部入金(50,000円): 残額ありのためPENDING",
			expectedPrincipal: 100000,
			accruedLateFee:    0,
			totalPaidAmount:   50000,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.November, 30, 15, 0, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        0,
				PrincipalPaidAmount:      50000,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 50000,
				TotalBillingAmount:       100000,
				RemainingBillingAmount:   50000,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusPending,
			},
		},
		{
			name:              "過払い(105,000円入金): PAIDかつ過払い額4,880円を記録",
			expectedPrincipal: 100000,
			accruedLateFee:    120,
			totalPaidAmount:   105000,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.December, 3, 10, 0, 0, 0, jst),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        120,
				PrincipalPaidAmount:      100000,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 0,
				TotalBillingAmount:       100120,
				RemainingBillingAmount:   0,
				OverpaidAmount:           4880,
				NextStatus:               domain.PaymentStatusPaid,
			},
		},
		{
			name:              "タイムゾーン跨ぎの一部入金: JST 12/1 01:00(=UTC 11/30 16:00)はOVERDUE",
			expectedPrincipal: 100000,
			accruedLateFee:    40,
			totalPaidAmount:   50000,
			legalDueDate:      dueDate,
			now:               time.Date(2026, time.November, 30, 16, 0, 0, 0, time.UTC),
			want: domain.AppropriationResult{
				LateFeePaidAmount:        40,
				PrincipalPaidAmount:      49960,
				RemainingLateFeeAmount:   0,
				RemainingPrincipalAmount: 50040,
				TotalBillingAmount:       100040,
				RemainingBillingAmount:   50040,
				OverpaidAmount:           0,
				NextStatus:               domain.PaymentStatusOverdue,
			},
		},
		{
			name:              "異常系: 予定元本が0以下",
			expectedPrincipal: 0,
			accruedLateFee:    0,
			totalPaidAmount:   0,
			legalDueDate:      dueDate,
			now:               dueDate,
			wantErr:           domain.ErrInvalidPrincipal,
		},
		{
			name:              "異常系: 遅延損害金が負数",
			expectedPrincipal: 100000,
			accruedLateFee:    -1,
			totalPaidAmount:   0,
			legalDueDate:      dueDate,
			now:               dueDate,
			wantErr:           domain.ErrNegativeLateFee,
		},
		{
			name:              "異常系: 支払額が負数",
			expectedPrincipal: 100000,
			accruedLateFee:    0,
			totalPaidAmount:   -1,
			legalDueDate:      dueDate,
			now:               dueDate,
			wantErr:           domain.ErrNegativePaidAmount,
		},
		{
			name:              "異常系: 基準日がゼロ値",
			expectedPrincipal: 100000,
			accruedLateFee:    0,
			totalPaidAmount:   0,
			legalDueDate:      time.Time{},
			now:               dueDate,
			wantErr:           domain.ErrZeroTime,
		},
		{
			name:              "異常系: 合計請求額がint64をオーバーフロー",
			expectedPrincipal: math.MaxInt64,
			accruedLateFee:    1,
			totalPaidAmount:   0,
			legalDueDate:      dueDate,
			now:               dueDate,
			wantErr:           domain.ErrBillingAmountOverflow,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := domain.ApplyPayment(
				tt.expectedPrincipal,
				tt.accruedLateFee,
				tt.totalPaidAmount,
				tt.legalDueDate,
				tt.now,
			)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if got != (domain.AppropriationResult{}) {
					t.Fatalf("expected zero AppropriationResult on error, got %+v", got)
				}
				return
			}

			if got != tt.want {
				t.Errorf("got  = %+v\nwant = %+v", got, tt.want)
			}
		})
	}
}
