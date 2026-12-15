package router

import (
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/handler"
)

// Dependencies はルーターが各ハンドラへ注入する依存オブジェクト群。
type Dependencies struct {
	Pinger         handler.Pinger
	SummaryService handler.SummaryGetter
	PaymentService handler.PaymentMutator
	NotifyService  handler.BatchNotifier
	BatchSecret    string
}

// New はアプリケーションの全ルーティングと共通ミドルウェアを組み込んだ Gin エンジンを返す。
// ローカル HTTP サーバー（cmd/api）と AWS Lambda アダプタ（cmd/lambda）の双方から再利用できるよう独立させている。
func New(deps Dependencies) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	if err := r.SetTrustedProxies(nil); err != nil {
		return nil, fmt.Errorf("set trusted proxies: %w", err)
	}

	healthHandler := handler.NewHealthHandler(deps.Pinger)
	r.GET("/health", healthHandler.Health)

	summaryHandler := handler.NewSummaryHandler(deps.SummaryService)
	paymentHandler := handler.NewPaymentHandler(deps.PaymentService)
	notifyHandler := handler.NewNotifyHandler(deps.NotifyService)

	v1 := r.Group("/api/v1")
	{
		v1.GET("/contracts/:id/summary", summaryHandler.GetSummary)
		v1.POST("/payments/:id/report", paymentHandler.Report)
		v1.PATCH("/payments/:id/approve", paymentHandler.Approve)
		v1.POST("/batch/notify", handler.BatchAuthMiddleware(deps.BatchSecret), notifyHandler.Execute)
	}

	return r, nil
}
