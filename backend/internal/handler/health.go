package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

const healthPingTimeout = 2 * time.Second

// Pinger は DB 疎通確認（Ping）の最小インターフェース。
// *pgxpool.Pool が暗黙的にこのインターフェースを満たすため、テスト時はモックを注入できる。
type Pinger interface {
	Ping(ctx context.Context) error
}

// HealthHandler はアプリケーションおよび DB のヘルスチェック応答を担う。
type HealthHandler struct {
	pinger Pinger
}

// NewHealthHandler は HealthHandler を生成する。
func NewHealthHandler(pinger Pinger) *HealthHandler {
	return &HealthHandler{pinger: pinger}
}

// HealthResponse は GET /health のレスポンス形式。
type HealthResponse struct {
	Status string `json:"status"`
	DB     string `json:"db"`
}

// Health は DB への疎通を確認し、正常時は 200 OK、異常時は 503 Service Unavailable を返す。
func (h *HealthHandler) Health(c *gin.Context) {
	if h.pinger == nil {
		c.JSON(http.StatusServiceUnavailable, HealthResponse{
			Status: "unhealthy",
			DB:     "not_configured",
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), healthPingTimeout)
	defer cancel()

	if err := h.pinger.Ping(ctx); err != nil {
		c.JSON(http.StatusServiceUnavailable, HealthResponse{
			Status: "unhealthy",
			DB:     "unreachable",
		})
		return
	}

	c.JSON(http.StatusOK, HealthResponse{
		Status: "ok",
		DB:     "ok",
	})
}
