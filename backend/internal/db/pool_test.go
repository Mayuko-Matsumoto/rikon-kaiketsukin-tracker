package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/db"
)

func TestNewPool_Validation(t *testing.T) {
	t.Parallel()

	t.Run("DATABASE_URL解析失敗時はパスワード等の機密情報をエラー文字列に含めない", func(t *testing.T) {
		t.Parallel()

		const secret = "super_secret_password_123"
		badURL := "postgres://user:" + secret + "@[::1/invalid"

		pool, err := db.NewPool(context.Background(), badURL, 5)
		if pool != nil {
			pool.Close()
			t.Fatalf("expected nil pool on invalid DATABASE_URL")
		}
		if !errors.Is(err, db.ErrInvalidDatabaseURL) {
			t.Fatalf("error = %v, want %v", err, db.ErrInvalidDatabaseURL)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error message must not leak secret: %q", err.Error())
		}
		if !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Errorf("error message should mention DATABASE_URL: %q", err.Error())
		}
	})

	t.Run("maxConnsが1未満の場合はエラーを返す", func(t *testing.T) {
		t.Parallel()

		pool, err := db.NewPool(context.Background(), "postgres://user:pass@127.0.0.1:5432/db", 0)
		if pool != nil {
			pool.Close()
			t.Fatalf("expected nil pool when maxConns < 1")
		}
		if err == nil {
			t.Fatalf("expected error when maxConns < 1, got nil")
		}
	})
}
