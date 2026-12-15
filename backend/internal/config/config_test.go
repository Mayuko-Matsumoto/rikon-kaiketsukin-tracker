package config_test

import (
	"errors"
	"testing"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/config"
)

func makeLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadFromLookup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		env     map[string]string
		want    config.Config
		wantErr error
	}{
		{
			name: "必須項目のみ指定時はデフォルト値が適用される",
			env: map[string]string{
				"DATABASE_URL": "postgres://postgres:secret@127.0.0.1:5439/rikon_tracker?sslmode=disable",
			},
			want: config.Config{
				DatabaseURL:    "postgres://postgres:secret@127.0.0.1:5439/rikon_tracker?sslmode=disable",
				Port:           "8080",
				DBMaxConns:     5,
				LineAPIBaseURL: "https://api.line.me",
			},
		},
		{
			name: "Lambda向けにDB_MAX_CONNS=2とカスタムPORT・バッチ/LINE設定を指定",
			env: map[string]string{
				"DATABASE_URL":              "postgres://user:pass@127.0.0.1:5432/db",
				"PORT":                      "9090",
				"DB_MAX_CONNS":              "2",
				"BATCH_SECRET":              "super-secret",
				"LINE_CHANNEL_ACCESS_TOKEN": "line-token-123",
				"LINE_API_BASE_URL":         "https://line-mock.example.com/",
			},
			want: config.Config{
				DatabaseURL:            "postgres://user:pass@127.0.0.1:5432/db",
				Port:                   "9090",
				DBMaxConns:             2,
				BatchSecret:            "super-secret",
				LineChannelAccessToken: "line-token-123",
				LineAPIBaseURL:         "https://line-mock.example.com",
			},
		},
		{
			name:    "異常系: DATABASE_URL未設定",
			env:     map[string]string{},
			wantErr: config.ErrMissingDatabaseURL,
		},
		{
			name: "異常系: PORTが数値でない",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@127.0.0.1:5432/db",
				"PORT":         "abc",
			},
			wantErr: config.ErrInvalidPort,
		},
		{
			name: "異常系: PORTが65535超過",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@127.0.0.1:5432/db",
				"PORT":         "70000",
			},
			wantErr: config.ErrInvalidPort,
		},
		{
			name: "異常系: DB_MAX_CONNSが0以下",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@127.0.0.1:5432/db",
				"DB_MAX_CONNS": "0",
			},
			wantErr: config.ErrInvalidDBMaxConns,
		},
		{
			name: "異常系: DB_MAX_CONNSが100超過",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@127.0.0.1:5432/db",
				"DB_MAX_CONNS": "101",
			},
			wantErr: config.ErrInvalidDBMaxConns,
		},
		{
			name: "異常系: LINE_API_BASE_URLが不正なスキーム",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@127.0.0.1:5432/db",
				"LINE_API_BASE_URL": "ftp://invalid.example.com",
			},
			wantErr: config.ErrInvalidLineAPIBaseURL,
		},
		{
			name: "異常系: LINE_API_BASE_URLに資格情報やクエリを含む",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@127.0.0.1:5432/db",
				"LINE_API_BASE_URL": "https://user:secret@api.line.me?foo=bar",
			},
			wantErr: config.ErrInvalidLineAPIBaseURL,
		},
		{
			name: "異常系: LINE_API_BASE_URLに空のクエリ(?)",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@127.0.0.1:5432/db",
				"LINE_API_BASE_URL": "https://api.line.me?",
			},
			wantErr: config.ErrInvalidLineAPIBaseURL,
		},
		{
			name: "異常系: LINE_API_BASE_URLに空のフラグメント(#)",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@127.0.0.1:5432/db",
				"LINE_API_BASE_URL": "https://api.line.me#",
			},
			wantErr: config.ErrInvalidLineAPIBaseURL,
		},
		{
			name: "異常系: LINE_API_BASE_URLのホスト名が空(ポートのみ)",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@127.0.0.1:5432/db",
				"LINE_API_BASE_URL": "https://:8443",
			},
			wantErr: config.ErrInvalidLineAPIBaseURL,
		},
		{
			name: "正常系: パス付きLINE_API_BASE_URLは許可される",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@127.0.0.1:5432/db",
				"LINE_API_BASE_URL": "https://proxy.example.com/line/",
			},
			want: config.Config{
				DatabaseURL:    "postgres://user:pass@127.0.0.1:5432/db",
				Port:           "8080",
				DBMaxConns:     5,
				LineAPIBaseURL: "https://proxy.example.com/line",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := config.LoadFromLookup(makeLookup(tt.env))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if got != tt.want {
				t.Errorf("got = %+v, want = %+v", got, tt.want)
			}
		})
	}
}
