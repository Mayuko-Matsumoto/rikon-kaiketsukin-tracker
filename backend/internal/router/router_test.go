package router_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/router"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

func init() {
	gin.SetMode(gin.TestMode)
}

type stubPinger struct {
	err error
}

func (s stubPinger) Ping(context.Context) error {
	return s.err
}

type stubSummaryService struct{}

func (stubSummaryService) GetContractSummary(context.Context, string) (service.ContractSummaryResponse, error) {
	return service.ContractSummaryResponse{
		Payments: []service.PaymentListItem{},
	}, nil
}

type stubPaymentService struct{}

func (stubPaymentService) ReportPayment(context.Context, string, service.ReportPaymentInput) (service.ReportPaymentResponse, error) {
	return service.ReportPaymentResponse{Status: domain.PaymentStatusReported}, nil
}

func (stubPaymentService) ApproveOrRejectPayment(context.Context, string, service.ApprovePaymentInput) (service.ApprovePaymentResponse, error) {
	return service.ApprovePaymentResponse{Status: domain.PaymentStatusPaid}, nil
}

type stubNotifyService struct{}

func (stubNotifyService) ExecuteDailyNotificationBatch(context.Context, service.NotifyBatchInput) (service.NotifyBatchResponse, error) {
	return service.NotifyBatchResponse{
		ExecutedDate:      "2026-10-30",
		SentNotifications: []service.SentNotificationItem{},
	}, nil
}

func TestNew_Routes(t *testing.T) {
	t.Parallel()

	r, err := router.New(router.Dependencies{
		Pinger:         stubPinger{},
		SummaryService: stubSummaryService{},
		PaymentService: stubPaymentService{},
		NotifyService:  stubNotifyService{},
		BatchSecret:    "test-batch-secret",
	})
	if err != nil {
		t.Fatalf("router.New returned unexpected error: %v", err)
	}

	t.Run("GET /health", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want = %d", rec.Code, http.StatusOK)
		}
	})

	t.Run("GET /api/v1/contracts/:id/summary", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/contracts/c1a2b3c4-0000-4000-8000-000000000001/summary", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want = %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	t.Run("POST /api/v1/payments/:id/report", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/d1a2b3c4-0000-4000-8000-000000000009/report", bytes.NewBufferString(`{"note":"完了"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want = %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	t.Run("PATCH /api/v1/payments/:id/approve", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/payments/d1a2b3c4-0000-4000-8000-000000000009/approve", bytes.NewBufferString(`{"action":"APPROVE","paid_amount":100000}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want = %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	t.Run("POST /api/v1/batch/notify（未認証は401、X-Batch-Secret一致で200）", func(t *testing.T) {
		t.Parallel()
		unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", nil)
		unauthRec := httptest.NewRecorder()
		r.ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth status = %d, want = %d", unauthRec.Code, http.StatusUnauthorized)
		}

		authReq := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", bytes.NewBufferString(`{"target_date":"2026-10-30"}`))
		authReq.Header.Set("Content-Type", "application/json")
		authReq.Header.Set("X-Batch-Secret", "test-batch-secret")
		authRec := httptest.NewRecorder()
		r.ServeHTTP(authRec, authReq)
		if authRec.Code != http.StatusOK {
			t.Fatalf("auth status = %d, want = %d (body: %s)", authRec.Code, http.StatusOK, authRec.Body.String())
		}
	})
}
