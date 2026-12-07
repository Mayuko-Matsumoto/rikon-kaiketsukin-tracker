package router

import (
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
)

// New はアプリケーションの全ルーティングと共通ミドルウェアを組み込んだ Gin エンジンを返す。
// ローカル HTTP サーバー（cmd/api）と AWS Lambda アダプタ（cmd/lambda）の双方から再利用できるよう独立させている。
func New(healthPinger handler.Pinger) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	if err := r.SetTrustedProxies(nil); err != nil {
		return nil, fmt.Errorf("set trusted proxies: %w", err)
	}

	healthHandler := handler.NewHealthHandler(healthPinger)
	r.GET("/health", healthHandler.Health)

	return r, nil
}
