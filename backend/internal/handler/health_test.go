package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
)

type mockPinger struct {
	err error
}

func (m mockPinger) Ping(context.Context) error {
	return m.err
}

func init() {
	gin.SetMode(gin.TestMode)
}

func TestHealthHandler_Health(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		pinger     handler.Pinger
		wantStatus int
		wantBody   handler.HealthResponse
	}{
		{
			name:       "DB疎通正常時は200 OK",
			pinger:     mockPinger{err: nil},
			wantStatus: http.StatusOK,
			wantBody: handler.HealthResponse{
				Status: "ok",
				DB:     "ok",
			},
		},
		{
			name:       "DB疎通失敗時は内部エラー詳細を露出せず503 Service Unavailable",
			pinger:     mockPinger{err: errors.New("dial tcp 127.0.0.1:5439: connection refused")},
			wantStatus: http.StatusServiceUnavailable,
			wantBody: handler.HealthResponse{
				Status: "unhealthy",
				DB:     "unreachable",
			},
		},
		{
			name:       "Pinger未設定(nil)時は503 Service Unavailable",
			pinger:     nil,
			wantStatus: http.StatusServiceUnavailable,
			wantBody: handler.HealthResponse{
				Status: "unhealthy",
				DB:     "not_configured",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := gin.New()
			h := handler.NewHealthHandler(tt.pinger)
			r.GET("/health", h.Health)

			req := httptest.NewRequest(http.MethodGet, "/health", nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want = %d (body: %s)", rec.Code, tt.wantStatus, rec.Body.String())
			}

			var got handler.HealthResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("failed to unmarshal body %q: %v", rec.Body.String(), err)
			}
			if got != tt.wantBody {
				t.Errorf("body = %+v, want = %+v", got, tt.wantBody)
			}
		})
	}
}
