package router_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/router"
)

type stubPinger struct {
	err error
}

func (s stubPinger) Ping(context.Context) error {
	return s.err
}

func init() {
	gin.SetMode(gin.TestMode)
}

func TestNew_HealthRoute(t *testing.T) {
	t.Parallel()

	r, err := router.New(stubPinger{})
	if err != nil {
		t.Fatalf("router.New returned unexpected error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want = %d", rec.Code, http.StatusOK)
	}
}
