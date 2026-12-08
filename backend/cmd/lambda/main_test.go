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

			h, err := newLambdaHandler(tt.pinger)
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
