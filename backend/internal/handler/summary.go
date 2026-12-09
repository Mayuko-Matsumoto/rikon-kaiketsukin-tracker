package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

const summaryQueryTimeout = 5 * time.Second

// SummaryGetter は契約サマリー取得ユースケースのインターフェース。
type SummaryGetter interface {
	GetContractSummary(ctx context.Context, contractID string) (service.ContractSummaryResponse, error)
}

// SummaryHandler は GET /api/v1/contracts/:id/summary の HTTP ハンドラ。
type SummaryHandler struct {
	service SummaryGetter
}

// NewSummaryHandler は SummaryHandler を生成する。
func NewSummaryHandler(svc SummaryGetter) *SummaryHandler {
	return &SummaryHandler{service: svc}
}

// ErrorResponse は共通の API エラーレスポンス形式。
type ErrorResponse struct {
	Error string `json:"error"`
}

// GetSummary は契約IDを検証し、サマリーJSON（200 OK）または適切なエラー応答（400 / 404 / 500 / 503）を返す。
func (h *SummaryHandler) GetSummary(c *gin.Context) {
	if h.service == nil {
		c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "summary service unavailable"})
		return
	}

	rawID := c.Param("id")
	parsedID, err := uuid.Parse(rawID)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid contract id"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), summaryQueryTimeout)
	defer cancel()

	summary, err := h.service.GetContractSummary(ctx, parsedID.String())
	if err != nil {
		if errors.Is(err, repository.ErrContractNotFound) {
			c.JSON(http.StatusNotFound, ErrorResponse{Error: "contract not found"})
			return
		}
		slog.ErrorContext(
			c.Request.Context(),
			"failed to load contract summary",
			"contract_id", parsedID.String(),
			"error", err,
		)
		c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "failed to load contract summary"})
		return
	}

	c.JSON(http.StatusOK, summary)
}
