package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultMaxConnIdleTime   = 5 * time.Minute
	defaultHealthCheckPeriod = 1 * time.Minute
	initialPingTimeout       = 5 * time.Second
)

// ErrInvalidDatabaseURL は DATABASE_URL の解析に失敗した場合のエラー。
// パスワード等の機密情報がログへ漏洩するのを防ぐため、元の URL や解析エラー詳細は含めない。
var ErrInvalidDatabaseURL = errors.New("invalid DATABASE_URL: failed to parse connection string")

// NewPool は PostgreSQL へのコネクションプールを初期化し、初期疎通（Ping）を確認して返す。
// サーバーレス（AWS Lambda）でのコネクション枯渇を防ぐため、MinConns=0 とし MaxConns を外部から制御可能にしている。
func NewPool(ctx context.Context, databaseURL string, maxConns int32) (*pgxpool.Pool, error) {
	if maxConns < 1 {
		return nil, fmt.Errorf("invalid maxConns: %d (must be >= 1)", maxConns)
	}

	poolCfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, ErrInvalidDatabaseURL
	}

	poolCfg.MaxConns = maxConns
	poolCfg.MinConns = 0
	poolCfg.MaxConnIdleTime = defaultMaxConnIdleTime
	poolCfg.HealthCheckPeriod = defaultHealthCheckPeriod

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, initialPingTimeout)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return pool, nil
}
