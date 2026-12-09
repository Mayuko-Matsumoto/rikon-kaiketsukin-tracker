package router_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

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

func TestNew_Routes(t *testing.T) {
	t.Parallel()

	r, err := router.New(router.Dependencies{
		Pinger:         stubPinger{},
		SummaryService: stubSummaryService{},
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
}
