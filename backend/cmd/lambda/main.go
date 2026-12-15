package main

import (
	"context"
	"log"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	ginadapter "github.com/awslabs/aws-lambda-go-api-proxy/gin"
	"github.com/gin-gonic/gin"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/config"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/db"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/line"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/router"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

const coldStartTimeout = 10 * time.Second

// LambdaHandler は API Gateway HTTP API (v2) リクエストを処理する関数型。
type LambdaHandler func(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error)

// newLambdaHandler は既存の internal/router（Gin エンジン）を API Gateway v2 向け Lambda ハンドラへ変換する。
func newLambdaHandler(deps router.Dependencies) (LambdaHandler, error) {
	engine, err := router.New(deps)
	if err != nil {
		return nil, err
	}
	adapter := ginadapter.NewV2(engine)
	return func(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
		return adapter.ProxyWithContext(ctx, req)
	}, nil
}

func main() {
	gin.SetMode(gin.ReleaseMode)

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	// コールドスタート時に1度だけ DB プールと Gin ルーターを初期化し、
	// ウォームスタート（2回目以降のリクエスト）ではそのまま再利用する。
	initCtx, cancel := context.WithTimeout(context.Background(), coldStartTimeout)
	pool, err := db.NewPool(initCtx, cfg.DatabaseURL, cfg.DBMaxConns)
	cancel()
	if err != nil {
		log.Fatalf("failed to initialize database pool: %v", err)
	}
	defer pool.Close()

	contractRepo := repository.NewPostgresContractRepository(pool)
	paymentRepo := repository.NewPostgresPaymentRepository(pool)
	notifyRepo := repository.NewPostgresNotificationRepository(pool)
	summarySvc := service.NewSummaryService(contractRepo, nil)
	paymentSvc := service.NewPaymentService(paymentRepo, nil)

	var lineClient line.Client
	if cfg.LineChannelAccessToken != "" {
		lineClient = line.NewHTTPClient(cfg.LineAPIBaseURL, cfg.LineChannelAccessToken, nil)
	}
	notifySvc := service.NewNotifyService(notifyRepo, lineClient, nil)

	h, err := newLambdaHandler(router.Dependencies{
		Pinger:         pool,
		SummaryService: summarySvc,
		PaymentService: paymentSvc,
		NotifyService:  notifySvc,
		BatchSecret:    cfg.BatchSecret,
	})
	if err != nil {
		log.Fatalf("failed to initialize lambda handler: %v", err)
	}

	lambda.Start(h)
}
