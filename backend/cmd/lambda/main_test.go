package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/gin-gonic/gin"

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
