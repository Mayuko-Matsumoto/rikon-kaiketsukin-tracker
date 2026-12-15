package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/router"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

func init() {
	gin.SetMode(gin.TestMode)
}

type mockPinger struct {
	err error
}

func (m mockPinger) Ping(context.Context) error {
	return m.err
}

func TestNewLambdaHandler_Health(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		pinger     handler.Pinger
		wantStatus int
		wantBody   handler.HealthResponse
	}{
		{
			name:       "API Gateway v2経由でGET /healthが200 OKを返す",
			pinger:     mockPinger{err: nil},
			wantStatus: http.StatusOK,
			wantBody: handler.HealthResponse{
				Status: "ok",
				DB:     "ok",
			},
		},
		{
			name:       "DB障害時はAPI Gateway v2経由で503を返す",
			pinger:     mockPinger{err: errors.New("connection failed")},
			wantStatus: http.StatusServiceUnavailable,
			wantBody: handler.HealthResponse{
				Status: "unhealthy",
				DB:     "unreachable",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h, err := newLambdaHandler(router.Dependencies{Pinger: tt.pinger})
			if err != nil {
				t.Fatalf("newLambdaHandler returned error: %v", err)
			}

			req := events.APIGatewayV2HTTPRequest{
				Version: "2.0",
				RawPath: "/health",
				RequestContext: events.APIGatewayV2HTTPRequestContext{
					HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
						Method: http.MethodGet,
						Path:   "/health",
					},
				},
			}

			resp, err := h(context.Background(), req)
			if err != nil {
				t.Fatalf("handler returned unexpected error: %v", err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want = %d (body: %s)", resp.StatusCode, tt.wantStatus, resp.Body)
			}

			var got handler.HealthResponse
			if err := json.Unmarshal([]byte(resp.Body), &got); err != nil {
				t.Fatalf("failed to unmarshal body %q: %v", resp.Body, err)
			}
			if got != tt.wantBody {
				t.Errorf("body = %+v, want = %+v", got, tt.wantBody)
			}
		})
	}
}

type stubSummaryGetter struct{}

func (stubSummaryGetter) GetContractSummary(context.Context, string) (service.ContractSummaryResponse, error) {
	return service.ContractSummaryResponse{
		Contract: service.ContractSummary{
			ID:    "c1a2b3c4-0000-4000-8000-000000000001",
			Title: "テスト契約",
		},
		Payments: []service.PaymentListItem{},
	}, nil
}

func TestNewLambdaHandler_SummaryRoute(t *testing.T) {
	t.Parallel()

	h, err := newLambdaHandler(router.Dependencies{
		Pinger:         mockPinger{},
		SummaryService: stubSummaryGetter{},
	})
	if err != nil {
		t.Fatalf("newLambdaHandler returned error: %v", err)
	}

	req := events.APIGatewayV2HTTPRequest{
		Version: "2.0",
		RawPath: "/api/v1/contracts/c1a2b3c4-0000-4000-8000-000000000001/summary",
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method: http.MethodGet,
				Path:   "/api/v1/contracts/c1a2b3c4-0000-4000-8000-000000000001/summary",
			},
		},
	}

	resp, err := h(context.Background(), req)
	if err != nil {
		t.Fatalf("handler returned unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want = %d (body: %s)", resp.StatusCode, http.StatusOK, resp.Body)
	}
}

type stubPaymentMutator struct{}

func (stubPaymentMutator) ReportPayment(context.Context, string, service.ReportPaymentInput) (service.ReportPaymentResponse, error) {
	return service.ReportPaymentResponse{
		ID:     "d1a2b3c4-0000-4000-8000-000000000009",
		Status: domain.PaymentStatusReported,
	}, nil
}

func (stubPaymentMutator) ApproveOrRejectPayment(context.Context, string, service.ApprovePaymentInput) (service.ApprovePaymentResponse, error) {
	return service.ApprovePaymentResponse{
		ID:     "d1a2b3c4-0000-4000-8000-000000000009",
		Status: domain.PaymentStatusPaid,
	}, nil
}

func TestNewLambdaHandler_PaymentRoutes(t *testing.T) {
	t.Parallel()

	h, err := newLambdaHandler(router.Dependencies{
		Pinger:         mockPinger{},
		PaymentService: stubPaymentMutator{},
	})
	if err != nil {
		t.Fatalf("newLambdaHandler returned error: %v", err)
	}

	reportReq := events.APIGatewayV2HTTPRequest{
		Version: "2.0",
		RawPath: "/api/v1/payments/d1a2b3c4-0000-4000-8000-000000000009/report",
		Headers: map[string]string{"content-type": "application/json"},
		Body:    `{"note":"振込完了"}`,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method: http.MethodPost,
				Path:   "/api/v1/payments/d1a2b3c4-0000-4000-8000-000000000009/report",
			},
		},
	}
	reportResp, err := h(context.Background(), reportReq)
	if err != nil {
		t.Fatalf("report handler returned unexpected error: %v", err)
	}
	if reportResp.StatusCode != http.StatusOK {
		t.Fatalf("report status = %d, want = %d (body: %s)", reportResp.StatusCode, http.StatusOK, reportResp.Body)
	}

	approveReq := events.APIGatewayV2HTTPRequest{
		Version: "2.0",
		RawPath: "/api/v1/payments/d1a2b3c4-0000-4000-8000-000000000009/approve",
		Headers: map[string]string{"content-type": "application/json"},
		Body:    `{"action":"APPROVE","paid_amount":100000}`,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method: http.MethodPatch,
				Path:   "/api/v1/payments/d1a2b3c4-0000-4000-8000-000000000009/approve",
			},
		},
	}
	approveResp, err := h(context.Background(), approveReq)
	if err != nil {
		t.Fatalf("approve handler returned unexpected error: %v", err)
	}
	if approveResp.StatusCode != http.StatusOK {
		t.Fatalf("approve status = %d, want = %d (body: %s)", approveResp.StatusCode, http.StatusOK, approveResp.Body)
	}
}

type stubBatchNotifier struct{}

func (stubBatchNotifier) ExecuteDailyNotificationBatch(context.Context, service.NotifyBatchInput) (service.NotifyBatchResponse, error) {
	return service.NotifyBatchResponse{
		ExecutedDate:      "2026-10-30",
		ProcessedCount:    0,
		SentNotifications: []service.SentNotificationItem{},
		SkippedCount:      0,
	}, nil
}

func TestNewLambdaHandler_BatchNotifyRoute(t *testing.T) {
	t.Parallel()

	h, err := newLambdaHandler(router.Dependencies{
		Pinger:        mockPinger{},
		NotifyService: stubBatchNotifier{},
		BatchSecret:   "lambda-batch-secret",
	})
	if err != nil {
		t.Fatalf("newLambdaHandler returned error: %v", err)
	}

	req := events.APIGatewayV2HTTPRequest{
		Version: "2.0",
		RawPath: "/api/v1/batch/notify",
		Headers: map[string]string{
			"content-type":   "application/json",
			"x-batch-secret": "lambda-batch-secret",
		},
		Body: `{"target_date":"2026-10-30"}`,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method: http.MethodPost,
				Path:   "/api/v1/batch/notify",
			},
		},
	}

	resp, err := h(context.Background(), req)
	if err != nil {
		t.Fatalf("batch handler returned unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch status = %d, want = %d (body: %s)", resp.StatusCode, http.StatusOK, resp.Body)
	}
}
