package domain_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
)

func TestCalculateLateFee(t *testing.T) {
	t.Parallel()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)

	tests := []struct {
		name            string
		unpaidPrincipal int64
		annualRateBps   int64
		legalDueDate    time.Time
		now             time.Time
		wantFee         int64
		wantDays        int
		wantErr         error
	}{
		{
			name:            "期日前: 延滞なし(0円・0日)",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.November, 29, 23, 59, 59, 0, jst),
			wantFee:         0,
			wantDays:        0,
		},
		{
			name:            "期日当日23:59:59: 法的期限内のため延滞なし(0円・0日)",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.November, 30, 23, 59, 59, 0, jst),
			wantFee:         0,
			wantDays:        0,
		},
		{
			name:            "延滞1日目(翌日00:00): 100,000円・年14.6% = 40円",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 1, 0, 0, 0, 0, jst),
			wantFee:         40,
			wantDays:        1,
		},
		{
			name:            "延滞3日目(設計書例): 100,000円・年14.6% = 120円",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 3, 9, 0, 0, 0, jst),
			wantFee:         120,
			wantDays:        3,
		},
		{
			name:            "延滞365日: ちょうど年利14.6%分の14,600円",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2027, time.November, 30, 12, 0, 0, 0, jst),
			wantFee:         14600,
			wantDays:        365,
		},
		{
			name:            "1円未満切り捨て確認: 100,000円・年3.0%(300bps)・1日 = 8.219... -> 8円",
			unpaidPrincipal: 100000,
			annualRateBps:   300,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 1, 9, 0, 0, 0, jst),
			wantFee:         8,
			wantDays:        1,
		},
		{
			name:            "タイムゾーン跨ぎ: JST 11/30期日に対し UTC 11/30 16:00(=JST 12/1 01:00)は延滞1日",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.November, 30, 16, 0, 0, 0, time.UTC),
			wantFee:         40,
			wantDays:        1,
		},
		{
			name:            "未払元本0円: 期日超過でも0円・0日",
			unpaidPrincipal: 0,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 5, 0, 0, 0, 0, jst),
			wantFee:         0,
			wantDays:        0,
		},
		{
			name:            "年利0%: 期日超過3日でも損害金は0円・延滞日数は3日",
			unpaidPrincipal: 100000,
			annualRateBps:   0,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 3, 0, 0, 0, 0, jst),
			wantFee:         0,
			wantDays:        3,
		},
		{
			name:            "異常系: 未払元本が負数",
			unpaidPrincipal: -1,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 1, 0, 0, 0, 0, jst),
			wantErr:         domain.ErrNegativePrincipal,
		},
		{
			name:            "異常系: 年利率が負数",
			unpaidPrincipal: 100000,
			annualRateBps:   -1,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 1, 0, 0, 0, 0, jst),
			wantErr:         domain.ErrInvalidRate,
		},
		{
			name:            "異常系: 年利率が10000bps(100%)超過",
			unpaidPrincipal: 100000,
			annualRateBps:   10001,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Date(2026, time.December, 1, 0, 0, 0, 0, jst),
			wantErr:         domain.ErrInvalidRate,
		},
		{
			name:            "異常系: legalDueDateがゼロ値",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Time{},
			now:             time.Date(2026, time.December, 1, 0, 0, 0, 0, jst),
			wantErr:         domain.ErrZeroTime,
		},
		{
			name:            "異常系: nowがゼロ値",
			unpaidPrincipal: 100000,
			annualRateBps:   1460,
			legalDueDate:    time.Date(2026, time.November, 30, 0, 0, 0, 0, jst),
			now:             time.Time{},
			wantErr:         domain.ErrZeroTime,
		},
		{
			name:            "異常系: 計算結果がint64をオーバーフロー",
			unpaidPrincipal: math.MaxInt64,
			annualRateBps:   10000,
			legalDueDate:    time.Date(2026, time.January, 1, 0, 0, 0, 0, jst),
			now:             time.Date(2028, time.January, 1, 0, 0, 0, 0, jst),
			wantErr:         domain.ErrLateFeeOverflow,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotFee, gotDays, err := domain.CalculateLateFee(tt.unpaidPrincipal, tt.annualRateBps, tt.legalDueDate, tt.now)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if gotFee != 0 || gotDays != 0 {
					t.Fatalf("expected (0, 0) on error, got (%d, %d)", gotFee, gotDays)
				}
				return
			}

			if gotFee != tt.wantFee {
				t.Errorf("lateFee = %d, want = %d", gotFee, tt.wantFee)
			}
			if gotDays != tt.wantDays {
				t.Errorf("overdueDays = %d, want = %d", gotDays, tt.wantDays)
			}
		})
	}
}
