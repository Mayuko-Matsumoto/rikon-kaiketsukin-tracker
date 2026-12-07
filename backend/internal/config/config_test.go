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
				DatabaseURL: "postgres://postgres:secret@127.0.0.1:5439/rikon_tracker?sslmode=disable",
				Port:        "8080",
				DBMaxConns:  5,
			},
		},
		{
			name: "Lambda向けにDB_MAX_CONNS=2とカスタムPORTを指定",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@127.0.0.1:5432/db",
				"PORT":         "9090",
				"DB_MAX_CONNS": "2",
			},
			want: config.Config{
				DatabaseURL: "postgres://user:pass@127.0.0.1:5432/db",
				Port:        "9090",
				DBMaxConns:  2,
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
