package handler

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

const (
	batchSecretHeader     = "X-Batch-Secret"
	batchExecutionTimeout = 25 * time.Second
	maxBatchBodyBytes     = 64 << 10 // 64 KiB
)

// BatchNotifier は日次リマインド通知バッチを実行するユースケースインターフェース。
type BatchNotifier interface {
	ExecuteDailyNotificationBatch(ctx context.Context, input service.NotifyBatchInput) (service.NotifyBatchResponse, error)
}

// BatchAuthMiddleware は X-Batch-Secret ヘッダーを定数時間比較で検証するミドルウェア。
// expectedSecret が未設定（空文字）の場合は安全側（fail-closed）として 503 を返す。
func BatchAuthMiddleware(expectedSecret string) gin.HandlerFunc {
	trimmedSecret := strings.TrimSpace(expectedSecret)
	expectedBytes := []byte(trimmedSecret)

	return func(c *gin.Context) {
		if len(expectedBytes) == 0 {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, ErrorResponse{Error: "batch authentication is not configured"})
			return
		}

		provided := c.GetHeader(batchSecretHeader)
		if subtle.ConstantTimeCompare([]byte(provided), expectedBytes) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, ErrorResponse{Error: "unauthorized"})
			return
		}

		c.Next()
	}
}

// NotifyHandler は POST /api/v1/batch/notify の HTTP ハンドラ。
type NotifyHandler struct {
	service BatchNotifier
}

// NewNotifyHandler は NotifyHandler を生成する。
func NewNotifyHandler(svc BatchNotifier) *NotifyHandler {
	return &NotifyHandler{service: svc}
}

type notifyBatchRequest struct {
	TargetDate *string `json:"target_date"`
}

// Execute は日次リマインド・延滞督促バッチを実行する（POST /api/v1/batch/notify）。
func (h *NotifyHandler) Execute(c *gin.Context) {
	if h.service == nil {
		c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "notification batch service unavailable"})
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBatchBodyBytes)

	var req notifyBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, ErrorResponse{Error: "request body too large"})
			return
		}
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), batchExecutionTimeout)
	defer cancel()

	resp, err := h.service.ExecuteDailyNotificationBatch(ctx, service.NotifyBatchInput{
		TargetDate: req.TargetDate,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid batch input"})
		case errors.Is(err, service.ErrNotifyServiceNotConfigured):
			c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "notification batch service unavailable"})
		default:
			targetDateLog := ""
			if req.TargetDate != nil {
				targetDateLog = *req.TargetDate
			}
			slog.ErrorContext(
				c.Request.Context(),
				"failed to execute daily notification batch",
				"target_date", targetDateLog,
				"error", err,
			)
			c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "failed to execute notification batch"})
		}
		return
	}

	c.JSON(http.StatusOK, resp)
}
