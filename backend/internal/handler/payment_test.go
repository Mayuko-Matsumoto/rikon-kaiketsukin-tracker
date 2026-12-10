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
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

type stubPaymentMutator struct {
	reportResp  service.ReportPaymentResponse
	reportErr   error
	approveResp service.ApprovePaymentResponse
	approveErr  error
}

func (s stubPaymentMutator) ReportPayment(context.Context, string, service.ReportPaymentInput) (service.ReportPaymentResponse, error) {
	if s.reportErr != nil {
		return service.ReportPaymentResponse{}, s.reportErr
	}
	return s.reportResp, nil
}

func (s stubPaymentMutator) ApproveOrRejectPayment(context.Context, string, service.ApprovePaymentInput) (service.ApprovePaymentResponse, error) {
	if s.approveErr != nil {
		return service.ApprovePaymentResponse{}, s.approveErr
	}
	return s.approveResp, nil
}

func TestPaymentHandler_Report(t *testing.T) {
	t.Parallel()

	const validID = "d1a2b3c4-0000-4000-8000-000000000009"
	note := "振込完了"
	now := time.Date(2026, time.November, 30, 10, 15, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))

	t.Run("正常系: 200 OK で REPORTED レスポンスを返す", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		h := handler.NewPaymentHandler(stubPaymentMutator{
			reportResp: service.ReportPaymentResponse{
				ID:         validID,
				Status:     domain.PaymentStatusReported,
				ReportNote: &note,
				ReportedAt: now,
				Message:    "振込報告を受け付けました。",
			},
		})
		r.POST("/api/v1/payments/:id/report", h.Report)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/"+validID+"/report", bytes.NewBufferString(`{"note":"振込完了"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		var got service.ReportPaymentResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		if got.Status != domain.PaymentStatusReported || got.ReportNote == nil || *got.ReportNote != note {
			t.Errorf("unexpected response: %+v", got)
		}
	})

	t.Run("異常系: 不正UUIDは400、不正遷移は409、存在しないIDは404、DBエラーは内部詳細を隠して500", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name       string
			pathID     string
			body       string
			svcErr     error
			wantStatus int
		}{
			{name: "不正UUID", pathID: "bad-uuid", body: `{}`, wantStatus: http.StatusBadRequest},
			{name: "不正JSON", pathID: validID, body: `{bad`, wantStatus: http.StatusBadRequest},
			{name: "バリデーションエラー", pathID: validID, body: `{}`, svcErr: service.ErrInvalidInput, wantStatus: http.StatusBadRequest},
			{name: "未存在", pathID: validID, body: `{}`, svcErr: repository.ErrPaymentNotFound, wantStatus: http.StatusNotFound},
			{name: "不正ステータス遷移", pathID: validID, body: `{}`, svcErr: repository.ErrInvalidStatusTransition, wantStatus: http.StatusConflict},
			{name: "内部DBエラー", pathID: validID, body: `{}`, svcErr: errors.New("secret sql error"), wantStatus: http.StatusInternalServerError},
		}

		for _, tc := range cases {
			r := gin.New()
			h := handler.NewPaymentHandler(stubPaymentMutator{reportErr: tc.svcErr})
			r.POST("/api/v1/payments/:id/report", h.Report)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/"+tc.pathID+"/report", bytes.NewBufferString(tc.body))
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
	})
}

func TestPaymentHandler_Approve(t *testing.T) {
	t.Parallel()

	const validID = "d1a2b3c4-0000-4000-8000-000000000009"
	now := time.Date(2026, time.November, 30, 15, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))

	t.Run("正常系: 200 OK で PAID レスポンスを返す", func(t *testing.T) {
		t.Parallel()

		r := gin.New()
		h := handler.NewPaymentHandler(stubPaymentMutator{
			approveResp: service.ApprovePaymentResponse{
				ID:                     validID,
				Status:                 domain.PaymentStatusPaid,
				PaidAmount:             100000,
				RemainingBillingAmount: 0,
				ApprovedAt:             &now,
			},
		})
		r.PATCH("/api/v1/payments/:id/approve", h.Approve)

		req := httptest.NewRequest(http.MethodPatch, "/api/v1/payments/"+validID+"/approve", bytes.NewBufferString(`{"action":"APPROVE","paid_amount":100000}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		var got service.ApprovePaymentResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		if got.Status != domain.PaymentStatusPaid || got.PaidAmount != 100000 || got.RemainingBillingAmount != 0 {
			t.Errorf("unexpected response: %+v", got)
		}
	})

	t.Run("異常系: 不正UUID400・不正遷移409・未存在404・DBエラー非露出500", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name       string
			pathID     string
			body       string
			svcErr     error
			wantStatus int
		}{
			{name: "不正UUID", pathID: "bad-uuid", body: `{"action":"APPROVE","paid_amount":100000}`, wantStatus: http.StatusBadRequest},
			{name: "空ボディ", pathID: validID, body: ``, wantStatus: http.StatusBadRequest},
			{name: "入力不正", pathID: validID, body: `{"action":"APPROVE","paid_amount":0}`, svcErr: service.ErrInvalidInput, wantStatus: http.StatusBadRequest},
			{name: "未存在", pathID: validID, body: `{"action":"REJECT"}`, svcErr: repository.ErrPaymentNotFound, wantStatus: http.StatusNotFound},
			{name: "不正遷移", pathID: validID, body: `{"action":"APPROVE","paid_amount":100000}`, svcErr: repository.ErrInvalidStatusTransition, wantStatus: http.StatusConflict},
			{name: "内部DBエラー", pathID: validID, body: `{"action":"APPROVE","paid_amount":100000}`, svcErr: errors.New("secret db failure"), wantStatus: http.StatusInternalServerError},
		}

		for _, tc := range cases {
			r := gin.New()
			h := handler.NewPaymentHandler(stubPaymentMutator{approveErr: tc.svcErr})
			r.PATCH("/api/v1/payments/:id/approve", h.Approve)

			req := httptest.NewRequest(http.MethodPatch, "/api/v1/payments/"+tc.pathID+"/approve", bytes.NewBufferString(tc.body))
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
	})
}
