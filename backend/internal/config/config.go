package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	defaultPort           = "8080"
	defaultDBMaxConns     = 5
	minDBMaxConns         = 1
	maxDBMaxConns         = 100
	defaultLineAPIBaseURL = "https://api.line.me"
)

var (
	// ErrMissingDatabaseURL は DATABASE_URL 環境変数が未設定の場合のエラー。
	ErrMissingDatabaseURL = errors.New("DATABASE_URL is required")
	// ErrInvalidPort は PORT 環境変数が 1〜65535 の整数でない場合のエラー。
	ErrInvalidPort = errors.New("PORT must be an integer between 1 and 65535")
	// ErrInvalidDBMaxConns は DB_MAX_CONNS 環境変数が 1〜100 の整数でない場合のエラー。
	ErrInvalidDBMaxConns = errors.New("DB_MAX_CONNS must be an integer between 1 and 100")
	// ErrInvalidLineAPIBaseURL は LINE_API_BASE_URL が有効な http/https URL でない場合のエラー。
	ErrInvalidLineAPIBaseURL = errors.New("LINE_API_BASE_URL must be a valid http or https URL")
)

// Config は API サーバーおよび Lambda ハンドラ共通の実行時設定を保持する。
type Config struct {
	DatabaseURL            string
	Port                   string
	DBMaxConns             int32
	BatchSecret            string
	LineChannelAccessToken string
	LineAPIBaseURL         string
}

// Load は OS の環境変数から Config を読み込む。
func Load() (Config, error) {
	return LoadFromLookup(os.LookupEnv)
}

// LoadFromLookup は指定した環境変数参照関数から Config を読み込み、バリデーションする。
func LoadFromLookup(lookup func(string) (string, bool)) (Config, error) {
	rawDBURL, _ := lookup("DATABASE_URL")
	dbURL := strings.TrimSpace(rawDBURL)
	if dbURL == "" {
		return Config{}, ErrMissingDatabaseURL
	}

	port := defaultPort
	if rawPort, ok := lookup("PORT"); ok && strings.TrimSpace(rawPort) != "" {
		trimmed := strings.TrimSpace(rawPort)
		p, err := strconv.Atoi(trimmed)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("%w: %q", ErrInvalidPort, rawPort)
		}
		port = strconv.Itoa(p)
	}

	dbMaxConns := int32(defaultDBMaxConns)
	if rawMaxConns, ok := lookup("DB_MAX_CONNS"); ok && strings.TrimSpace(rawMaxConns) != "" {
		trimmed := strings.TrimSpace(rawMaxConns)
		n, err := strconv.Atoi(trimmed)
		if err != nil || n < minDBMaxConns || n > maxDBMaxConns {
			return Config{}, fmt.Errorf("%w: %q", ErrInvalidDBMaxConns, rawMaxConns)
		}
		dbMaxConns = int32(n)
	}

	rawBatchSecret, _ := lookup("BATCH_SECRET")
	batchSecret := strings.TrimSpace(rawBatchSecret)

	rawLineToken, _ := lookup("LINE_CHANNEL_ACCESS_TOKEN")
	lineToken := strings.TrimSpace(rawLineToken)

	lineAPIBaseURL := defaultLineAPIBaseURL
	if rawLineURL, ok := lookup("LINE_API_BASE_URL"); ok && strings.TrimSpace(rawLineURL) != "" {
		trimmed := strings.TrimRight(strings.TrimSpace(rawLineURL), "/")
		parsed, err := url.Parse(trimmed)
		if err != nil ||
			(parsed.Scheme != "http" && parsed.Scheme != "https") ||
			parsed.Hostname() == "" ||
			parsed.User != nil ||
			parsed.ForceQuery ||
			parsed.RawQuery != "" ||
			parsed.Fragment != "" ||
			strings.Contains(trimmed, "#") {
			return Config{}, ErrInvalidLineAPIBaseURL
		}
		lineAPIBaseURL = trimmed
	}

	return Config{
		DatabaseURL:            dbURL,
		Port:                   port,
		DBMaxConns:             dbMaxConns,
		BatchSecret:            batchSecret,
		LineChannelAccessToken: lineToken,
		LineAPIBaseURL:         lineAPIBaseURL,
	}, nil
}
