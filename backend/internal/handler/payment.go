package handler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/domain"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

const (
	paymentMutationTimeout = 5 * time.Second
	maxPaymentBodyBytes    = 1 << 20 // 1 MiB
)

// PaymentMutator は支払報告および着金承認・差し戻しユースケースのインターフェース。
type PaymentMutator interface {
	ReportPayment(ctx context.Context, paymentID string, input service.ReportPaymentInput) (service.ReportPaymentResponse, error)
	ApproveOrRejectPayment(ctx context.Context, paymentID string, input service.ApprovePaymentInput) (service.ApprovePaymentResponse, error)
}

// PaymentHandler は POST /api/v1/payments/:id/report と PATCH /api/v1/payments/:id/approve の HTTP ハンドラ。
type PaymentHandler struct {
	service PaymentMutator
}

// NewPaymentHandler は PaymentHandler を生成する。
func NewPaymentHandler(svc PaymentMutator) *PaymentHandler {
	return &PaymentHandler{service: svc}
}

type reportPaymentRequest struct {
	Note *string `json:"note"`
}

type approvePaymentRequest struct {
	Action     string `json:"action"`
	PaidAmount int64  `json:"paid_amount"`
}

// Report は支払者による振込完了報告を受け付ける（POST /api/v1/payments/:id/report）。
func (h *PaymentHandler) Report(c *gin.Context) {
	if h.service == nil {
		c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "payment service unavailable"})
		return
	}

	parsedID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid payment id"})
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxPaymentBodyBytes)

	var req reportPaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, ErrorResponse{Error: "request body too large"})
			return
		}
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), paymentMutationTimeout)
	defer cancel()

	resp, err := h.service.ReportPayment(ctx, parsedID.String(), service.ReportPaymentInput{
		Note: req.Note,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid report input"})
		case errors.Is(err, repository.ErrPaymentNotFound):
			c.JSON(http.StatusNotFound, ErrorResponse{Error: "payment not found"})
		case errors.Is(err, repository.ErrInvalidStatusTransition):
			c.JSON(http.StatusConflict, ErrorResponse{Error: "payment status does not allow reporting"})
		default:
			slog.ErrorContext(
				c.Request.Context(),
				"failed to report payment",
				"payment_id", parsedID.String(),
				"error", err,
			)
			c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "failed to report payment"})
		}
		return
	}

	c.JSON(http.StatusOK, resp)
}

// Approve は債権者による着金承認または差し戻しを受け付ける（PATCH /api/v1/payments/:id/approve）。
func (h *PaymentHandler) Approve(c *gin.Context) {
	if h.service == nil {
		c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "payment service unavailable"})
		return
	}

	parsedID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid payment id"})
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxPaymentBodyBytes)

	var req approvePaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, ErrorResponse{Error: "request body too large"})
			return
		}
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), paymentMutationTimeout)
	defer cancel()

	resp, err := h.service.ApproveOrRejectPayment(ctx, parsedID.String(), service.ApprovePaymentInput{
		Action:     service.ApprovalAction(req.Action),
		PaidAmount: req.PaidAmount,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput), errors.Is(err, domain.ErrBillingAmountOverflow):
			c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid approval input"})
		case errors.Is(err, repository.ErrPaymentNotFound):
			c.JSON(http.StatusNotFound, ErrorResponse{Error: "payment not found"})
		case errors.Is(err, repository.ErrInvalidStatusTransition):
			c.JSON(http.StatusConflict, ErrorResponse{Error: "payment status does not allow approval or rejection"})
		default:
			slog.ErrorContext(
				c.Request.Context(),
				"failed to process payment approval",
				"payment_id", parsedID.String(),
				"action", req.Action,
				"error", err,
			)
			c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "failed to process payment approval"})
		}
		return
	}

	c.JSON(http.StatusOK, resp)
}
