package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

type stubSummaryGetter struct {
	resp service.ContractSummaryResponse
	err  error
}

func (s stubSummaryGetter) GetContractSummary(context.Context, string) (service.ContractSummaryResponse, error) {
	if s.err != nil {
		return service.ContractSummaryResponse{}, s.err
	}
	return s.resp, nil
}

func TestSummaryHandler_GetSummary(t *testing.T) {
	t.Parallel()

	const validContractID = "c1a2b3c4-0000-4000-8000-000000000001"
	note := "10月分振込完了"

	sampleResp := service.ContractSummaryResponse{
		Contract: service.ContractSummary{
			ID:                      validContractID,
			Title:                   "離婚解決金分割支払合意（令和8年3月〜令和9年10月）",
			TotalAmount:             2000000,
			MonthlyAmount:           100000,
			LateFeeRate:             0.146,
			PaidTotalAmount:         800000,
			RemainingAmount:         1200000,
			ProgressPercentage:      40.0,
			TotalInstallments:       20,
			PaidInstallments:        8,
			RemainingInstallments:   12,
			StartDate:               "2026-03-01",
			EstimatedCompletionDate: "2027-10-31",
		},
		CurrentPayment: &service.CurrentPaymentDetail{
			ID:                       "d1a2b3c4-0000-4000-8000-000000000009",
			InstallmentNumber:        9,
			TargetYear:               2026,
			TargetMonth:              11,
			Payday:                   "2026-11-30",
			LegalDueDate:             "2026-11-30",
			ExpectedAmount:           100000,
			PaidAmount:               0,
			LateFeePaidAmount:        0,
			PrincipalPaidAmount:      0,
			RemainingPrincipalAmount: 100000,
			Status:                   domain.PaymentStatusOverdue,
			OverdueDays:              3,
			LateFeeAmount:            120,
			TotalBillingAmount:       100120,
			RemainingBillingAmount:   100120,
			ReportNote:               &note,
		},
		Payments: []service.PaymentListItem{
			{
				ID:                "d1a2b3c4-0000-4000-8000-000000000009",
				InstallmentNumber: 9,
				TargetYear:        2026,
				TargetMonth:       11,
				Payday:            "2026-11-30",
				LegalDueDate:      "2026-11-30",
				ExpectedAmount:    100000,
				PaidAmount:        0,
				Status:            domain.PaymentStatusOverdue,
				ReportNote:        &note,
			},
		},
	}

	t.Run("正常系: 200 OK で current_payment.report_note と payments[].report_note を含むJSONを返す", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		h := handler.NewSummaryHandler(stubSummaryGetter{resp: sampleResp})
		r.GET("/api/v1/contracts/:id/summary", h.GetSummary)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/contracts/"+validContractID+"/summary", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}

		var got service.ContractSummaryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to unmarshal body: %v", err)
		}
		if got.Contract.ID != validContractID || got.Contract.LateFeeRate != 0.146 {
			t.Errorf("contract mismatch: %+v", got.Contract)
		}
		if got.CurrentPayment == nil || got.CurrentPayment.ReportNote == nil || *got.CurrentPayment.ReportNote != note {
			t.Errorf("current_payment.report_note mismatch: %+v", got.CurrentPayment)
		}
		if len(got.Payments) != 1 || got.Payments[0].ReportNote == nil || *got.Payments[0].ReportNote != note {
			t.Errorf("payments[].report_note mismatch: %+v", got.Payments)
		}
	})

	t.Run("異常系: 不正UUIDは400 Bad Request", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		h := handler.NewSummaryHandler(stubSummaryGetter{resp: sampleResp})
		r.GET("/api/v1/contracts/:id/summary", h.GetSummary)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/contracts/not-a-uuid/summary", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("異常系: 存在しない契約IDは404 Not Found", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		h := handler.NewSummaryHandler(stubSummaryGetter{err: repository.ErrContractNotFound})
		r.GET("/api/v1/contracts/:id/summary", h.GetSummary)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/contracts/"+validContractID+"/summary", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("異常系: 内部DBエラー時はエラー詳細を露出せず500 Internal Server Error", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		h := handler.NewSummaryHandler(stubSummaryGetter{err: errors.New("pq: secret internal sql error")})
		r.GET("/api/v1/contracts/:id/summary", h.GetSummary)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/contracts/"+validContractID+"/summary", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 (body: %s)", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("response body must not leak internal error: %s", rec.Body.String())
		}
	})
}
