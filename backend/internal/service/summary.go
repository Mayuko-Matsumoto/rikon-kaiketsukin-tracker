package service

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
)

const (
	dateLayout  = "2006-01-02"
	rateDivisor = 10000.0
)

var jstLocation = time.FixedZone("Asia/Tokyo", 9*60*60)

// ContractSummaryResponse は GET /api/v1/contracts/:id/summary のレスポンス全体。
type ContractSummaryResponse struct {
	Contract       ContractSummary       `json:"contract"`
	CurrentPayment *CurrentPaymentDetail `json:"current_payment"`
	Payments       []PaymentListItem     `json:"payments"`
}

// ContractSummary は契約全体の返済進捗サマリー。
type ContractSummary struct {
	ID                      string  `json:"id"`
	Title                   string  `json:"title"`
	TotalAmount             int64   `json:"total_amount"`
	MonthlyAmount           int64   `json:"monthly_amount"`
	LateFeeRate             float64 `json:"late_fee_rate"`
	PaidTotalAmount         int64   `json:"paid_total_amount"`
	RemainingAmount         int64   `json:"remaining_amount"`
	ProgressPercentage      float64 `json:"progress_percentage"`
	TotalInstallments       int     `json:"total_installments"`
	PaidInstallments        int     `json:"paid_installments"`
	RemainingInstallments   int     `json:"remaining_installments"`
	StartDate               string  `json:"start_date"`
	EstimatedCompletionDate string  `json:"estimated_completion_date"`
}

// CurrentPaymentDetail は現在の対象支払回（未完済のうち最古回）の詳細・遅延損害金・充当内訳。
type CurrentPaymentDetail struct {
	ID                       string               `json:"id"`
	InstallmentNumber        int                  `json:"installment_number"`
	TargetYear               int                  `json:"target_year"`
	TargetMonth              int                  `json:"target_month"`
	Payday                   string               `json:"payday"`
	LegalDueDate             string               `json:"legal_due_date"`
	ExpectedAmount           int64                `json:"expected_amount"`
	PaidAmount               int64                `json:"paid_amount"`
	LateFeePaidAmount        int64                `json:"late_fee_paid_amount"`
	PrincipalPaidAmount      int64                `json:"principal_paid_amount"`
	RemainingPrincipalAmount int64                `json:"remaining_principal_amount"`
	Status                   domain.PaymentStatus `json:"status"`
	OverdueDays              int                  `json:"overdue_days"`
	LateFeeAmount            int64                `json:"late_fee_amount"`
	TotalBillingAmount       int64                `json:"total_billing_amount"`
	RemainingBillingAmount   int64                `json:"remaining_billing_amount"`
	ReportNote               *string              `json:"report_note"`
	ReportedAt               *time.Time           `json:"reported_at"`
}

// PaymentListItem は月次支払い履歴一覧の1行。
type PaymentListItem struct {
	ID                string               `json:"id"`
	InstallmentNumber int                  `json:"installment_number"`
	TargetYear        int                  `json:"target_year"`
	TargetMonth       int                  `json:"target_month"`
	Payday            string               `json:"payday"`
	LegalDueDate      string               `json:"legal_due_date"`
	ExpectedAmount    int64                `json:"expected_amount"`
	PaidAmount        int64                `json:"paid_amount"`
	Status            domain.PaymentStatus `json:"status"`
	ReportNote        *string              `json:"report_note"`
	ReportedAt        *time.Time           `json:"reported_at"`
	ApprovedAt        *time.Time           `json:"approved_at"`
}

// SummaryService は契約進捗サマリーと当月支払ステータスを組み立てるユースケース層。
type SummaryService struct {
	repo repository.ContractRepository
	now  func() time.Time
}

// NewSummaryService は SummaryService を生成する。nowFunc が nil の場合は現在時刻（JST）を使用する。
func NewSummaryService(repo repository.ContractRepository, nowFunc func() time.Time) *SummaryService {
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().In(jstLocation) }
	}
	return &SummaryService{
		repo: repo,
		now:  nowFunc,
	}
}

// toJSTDate は PostgreSQL の DATE 列（pgx により UTC 00:00:00 として返る）を
// カレンダー日付そのまま JST 00:00:00 として正規化する。
func toJSTDate(d time.Time) time.Time {
	y, m, day := d.Date()
	return time.Date(y, m, day, 0, 0, 0, 0, jstLocation)
}

func toJSTTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.In(jstLocation)
	return &v
}

// GetContractSummary は指定された契約IDの進捗サマリー・当月支払詳細・履歴一覧（降順）を返す。
func (s *SummaryService) GetContractSummary(ctx context.Context, contractID string) (ContractSummaryResponse, error) {
	contract, records, err := s.repo.GetContractWithPayments(ctx, contractID)
	if err != nil {
		return ContractSummaryResponse{}, err
	}

	// installment_number 昇順を保証してから集計する（Repository の実装差異に依存しない）
	sortedAsc := make([]repository.PaymentRecord, len(records))
	copy(sortedAsc, records)
	sort.Slice(sortedAsc, func(i, j int) bool {
		return sortedAsc[i].InstallmentNumber < sortedAsc[j].InstallmentNumber
	})

	now := s.now().In(jstLocation)

	var (
		paidTotalAmount    int64
		paidInstallments   int
		currentPayment     *CurrentPaymentDetail
		estimatedCompDate  string
		listItemsAscending = make([]PaymentListItem, 0, len(sortedAsc))
	)

	if len(sortedAsc) > 0 {
		lastDueDate := toJSTDate(sortedAsc[len(sortedAsc)-1].LegalDueDate)
		estimatedCompDate = lastDueDate.Format(dateLayout)
	}

	for _, rec := range sortedAsc {
		paydayJST := toJSTDate(rec.Payday)
		legalDueJST := toJSTDate(rec.LegalDueDate)

		effectiveStatus := rec.Status

		if rec.Status == domain.PaymentStatusPaid {
			paidInstallments++
			paidTotalAmount += rec.ExpectedAmount
		} else {
			// 承認済みの元本充当額を除いた未払元本を損害金の計算基礎とする
			principalPaid := min(rec.PrincipalPaidAmount, rec.ExpectedAmount)
			unpaidPrincipal := rec.ExpectedAmount - principalPaid

			// 延滞日数は常に法的支払期限（legal_due_date）基準で算出
			_, overdueDays, err := domain.CalculateLateFee(
				unpaidPrincipal,
				contract.LateFeeRateBps,
				legalDueJST,
				now,
			)
			if err != nil {
				return ContractSummaryResponse{}, fmt.Errorf("calculate overdue days for installment %d: %w", rec.InstallmentNumber, err)
			}

			// 既払元本への損害金二重計上を防ぐため、承認済みの充当がある場合は
			// max(legal_due_date, approved_at) 以降の経過日数のみ未払元本へ新規加算する
			accrualBase := legalDueJST
			if rec.ApprovedAt != nil && (rec.LateFeePaidAmount > 0 || rec.PrincipalPaidAmount > 0) {
				approvedDay := toJSTDate(rec.ApprovedAt.In(jstLocation))
				if approvedDay.After(accrualBase) {
					accrualBase = approvedDay
				}
			}

			additionalLateFee, _, err := domain.CalculateLateFee(
				unpaidPrincipal,
				contract.LateFeeRateBps,
				accrualBase,
				now,
			)
			if err != nil {
				return ContractSummaryResponse{}, fmt.Errorf("calculate late fee for installment %d: %w", rec.InstallmentNumber, err)
			}

			totalLateFee := rec.LateFeePaidAmount + additionalLateFee
			remainingBilling := unpaidPrincipal + additionalLateFee
			totalBilling := rec.ExpectedAmount + totalLateFee

			paidTotalAmount += principalPaid

			// REPORTED は債権者が差し戻すまでステータスを維持（docs/design.md 4.2 エッジケース1）
			if rec.Status != domain.PaymentStatusReported {
				switch {
				case remainingBilling == 0:
					effectiveStatus = domain.PaymentStatusPaid
				case overdueDays > 0:
					effectiveStatus = domain.PaymentStatusOverdue
				default:
					effectiveStatus = domain.PaymentStatusPending
				}
			}

			// 最初の未完済回を current_payment として選出する
			if currentPayment == nil {
				currentPayment = &CurrentPaymentDetail{
					ID:                       rec.ID,
					InstallmentNumber:        rec.InstallmentNumber,
					TargetYear:               rec.TargetYear,
					TargetMonth:              rec.TargetMonth,
					Payday:                   paydayJST.Format(dateLayout),
					LegalDueDate:             legalDueJST.Format(dateLayout),
					ExpectedAmount:           rec.ExpectedAmount,
					PaidAmount:               rec.PaidAmount,
					LateFeePaidAmount:        rec.LateFeePaidAmount,
					PrincipalPaidAmount:      principalPaid,
					RemainingPrincipalAmount: unpaidPrincipal,
					Status:                   effectiveStatus,
					OverdueDays:              overdueDays,
					LateFeeAmount:            totalLateFee,
					TotalBillingAmount:       totalBilling,
					RemainingBillingAmount:   remainingBilling,
					ReportNote:               rec.ReportNote,
					ReportedAt:               toJSTTimePtr(rec.ReportedAt),
				}
			}
		}

		listItemsAscending = append(listItemsAscending, PaymentListItem{
			ID:                rec.ID,
			InstallmentNumber: rec.InstallmentNumber,
			TargetYear:        rec.TargetYear,
			TargetMonth:       rec.TargetMonth,
			Payday:            paydayJST.Format(dateLayout),
			LegalDueDate:      legalDueJST.Format(dateLayout),
			ExpectedAmount:    rec.ExpectedAmount,
			PaidAmount:        rec.PaidAmount,
			Status:            effectiveStatus,
			ReportNote:        rec.ReportNote,
			ReportedAt:        toJSTTimePtr(rec.ReportedAt),
			ApprovedAt:        toJSTTimePtr(rec.ApprovedAt),
		})
	}

	// payments 一覧は新しい回が上に来るよう降順（DESC）で返す（docs/design.md 2.1 & 3.1）
	paymentsDesc := make([]PaymentListItem, len(listItemsAscending))
	for i := range listItemsAscending {
		paymentsDesc[len(listItemsAscending)-1-i] = listItemsAscending[i]
	}

	if paidTotalAmount > contract.TotalAmount {
		paidTotalAmount = contract.TotalAmount
	}
	remainingAmount := contract.TotalAmount - paidTotalAmount

	var progressPct float64
	if contract.TotalAmount > 0 {
		progressPct = math.Round(float64(paidTotalAmount)*1000.0/float64(contract.TotalAmount)) / 10.0
	}

	remainingInstallments := contract.TotalInstallments - paidInstallments
	if remainingInstallments < 0 {
		remainingInstallments = 0
	}

	return ContractSummaryResponse{
		Contract: ContractSummary{
			ID:                      contract.ID,
			Title:                   contract.Title,
			TotalAmount:             contract.TotalAmount,
			MonthlyAmount:           contract.MonthlyAmount,
			LateFeeRate:             float64(contract.LateFeeRateBps) / rateDivisor,
			PaidTotalAmount:         paidTotalAmount,
			RemainingAmount:         remainingAmount,
			ProgressPercentage:      progressPct,
			TotalInstallments:       contract.TotalInstallments,
			PaidInstallments:        paidInstallments,
			RemainingInstallments:   remainingInstallments,
			StartDate:               toJSTDate(contract.StartDate).Format(dateLayout),
			EstimatedCompletionDate: estimatedCompDate,
		},
		CurrentPayment: currentPayment,
		Payments:       paymentsDesc,
	}, nil
}
