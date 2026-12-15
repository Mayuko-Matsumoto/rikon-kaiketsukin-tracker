package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

type stubBatchNotifier struct {
	resp      service.NotifyBatchResponse
	err       error
	lastInput service.NotifyBatchInput
}

func (s *stubBatchNotifier) ExecuteDailyNotificationBatch(_ context.Context, input service.NotifyBatchInput) (service.NotifyBatchResponse, error) {
	s.lastInput = input
	if s.err != nil {
		return service.NotifyBatchResponse{}, s.err
	}
	return s.resp, nil
}

func TestBatchAuthMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("シークレット未設定時はfail-closedで503を返す", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		r.POST("/api/v1/batch/notify", handler.BatchAuthMiddleware(""), func(c *gin.Context) {
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})

	t.Run("ヘッダー未指定または不一致は401、一致時は通過する", func(t *testing.T) {
		t.Parallel()

		const secret = "batch-secret-token"
		r := gin.New()
		r.POST("/api/v1/batch/notify", handler.BatchAuthMiddleware(secret), func(c *gin.Context) {
			c.Status(http.StatusOK)
		})

		cases := []struct {
			name       string
			headerVal  string
			wantStatus int
		}{
			{name: "未指定", headerVal: "", wantStatus: http.StatusUnauthorized},
			{name: "不一致", headerVal: "wrong-secret", wantStatus: http.StatusUnauthorized},
			{name: "一致", headerVal: secret, wantStatus: http.StatusOK},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", nil)
			if tc.headerVal != "" {
				req.Header.Set("X-Batch-Secret", tc.headerVal)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("[%s] status = %d, want %d", tc.name, rec.Code, tc.wantStatus)
			}
			if strings.Contains(rec.Body.String(), secret) {
				t.Errorf("[%s] response leaked batch secret", tc.name)
			}
		}
	})
}

func TestNotifyHandler_Execute(t *testing.T) {
	t.Parallel()

	t.Run("正常系: 空ボディおよびtarget_date指定で200 OKを返す", func(t *testing.T) {
		t.Parallel()

		stub := &stubBatchNotifier{
			resp: service.NotifyBatchResponse{
				ExecutedDate:   "2026-10-30",
				ProcessedCount: 1,
				SentNotifications: []service.SentNotificationItem{
					{
						PaymentID:        "d1a2b3c4-0000-4000-8000-000000000008",
						NotificationType: repository.NotificationTypePaydayRemind,
						DeliveryStatus:   repository.DeliveryStatusSent,
					},
				},
				SkippedCount: 0,
			},
		}
		r := gin.New()
		h := handler.NewNotifyHandler(stub)
		r.POST("/api/v1/batch/notify", h.Execute)

		// 空ボディ
		reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", nil)
		recEmpty := httptest.NewRecorder()
		r.ServeHTTP(recEmpty, reqEmpty)
		if recEmpty.Code != http.StatusOK {
			t.Fatalf("empty body status = %d, want 200 (body: %s)", recEmpty.Code, recEmpty.Body.String())
		}

		// target_date 指定
		reqWithDate := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", bytes.NewBufferString(`{"target_date":"2026-10-30"}`))
		reqWithDate.Header.Set("Content-Type", "application/json")
		recWithDate := httptest.NewRecorder()
		r.ServeHTTP(recWithDate, reqWithDate)
		if recWithDate.Code != http.StatusOK {
			t.Fatalf("with date status = %d, want 200 (body: %s)", recWithDate.Code, recWithDate.Body.String())
		}
		if stub.lastInput.TargetDate == nil || *stub.lastInput.TargetDate != "2026-10-30" {
			t.Errorf("lastInput.TargetDate = %v, want 2026-10-30", stub.lastInput.TargetDate)
		}

		var got service.NotifyBatchResponse
		if err := json.Unmarshal(recWithDate.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if got.ExecutedDate != "2026-10-30" || got.ProcessedCount != 1 {
			t.Errorf("unexpected response: %+v", got)
		}
	})

	t.Run("異常系: 不正JSON400・不正入力400・未設定503・内部エラーは詳細非露出で500", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name       string
			body       string
			svcErr     error
			wantStatus int
		}{
			{name: "不正JSON", body: `{bad`, wantStatus: http.StatusBadRequest},
			{name: "不正日付", body: `{"target_date":"bad"}`, svcErr: service.ErrInvalidInput, wantStatus: http.StatusBadRequest},
			{name: "依存未設定", body: `{}`, svcErr: service.ErrNotifyServiceNotConfigured, wantStatus: http.StatusServiceUnavailable},
			{name: "内部DBエラー", body: `{}`, svcErr: errors.New("secret postgres failure"), wantStatus: http.StatusInternalServerError},
		}

		for _, tc := range cases {
			r := gin.New()
			h := handler.NewNotifyHandler(&stubBatchNotifier{err: tc.svcErr})
			r.POST("/api/v1/batch/notify", h.Execute)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("[%s] status = %d, want %d (body: %s)", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "secret") {
				t.Errorf("[%s] response leaked internal error: %s", tc.name, rec.Body.String())
			}
		}

		// 64 KiB 超のリクエストボディは 413 Request Entity Too Large を返す
		rLarge := gin.New()
		hLarge := handler.NewNotifyHandler(&stubBatchNotifier{})
		rLarge.POST("/api/v1/batch/notify", hLarge.Execute)
		oversized := `{"target_date":"` + strings.Repeat("a", 70000) + `"}`
		reqLarge := httptest.NewRequest(http.MethodPost, "/api/v1/batch/notify", bytes.NewBufferString(oversized))
		reqLarge.Header.Set("Content-Type", "application/json")
		recLarge := httptest.NewRecorder()
		rLarge.ServeHTTP(recLarge, reqLarge)
		if recLarge.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("oversized body status = %d, want 413 (body: %s)", recLarge.Code, recLarge.Body.String())
		}
	})
}
