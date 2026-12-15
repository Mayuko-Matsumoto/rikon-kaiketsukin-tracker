package line

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultBaseURL     = "https://api.line.me"
	pushMessagePath    = "/v2/bot/message/push"
	defaultHTTPTimeout = 10 * time.Second
	maxDrainBodyBytes  = 4096
)

// DeliveryOutcome は LINE Messaging API 呼び出しの結果分類を表す。
type DeliveryOutcome string

const (
	// DeliveryOutcomeSent は 2xx または 409 Conflict（同一 X-Line-Retry-Key で到達済）を示す。
	DeliveryOutcomeSent DeliveryOutcome = "SENT"
	// DeliveryOutcomeFailed は 4xx/5xx 等の明示的な送信失敗を示す。
	DeliveryOutcomeFailed DeliveryOutcome = "FAILED"
	// DeliveryOutcomeUnknown はネットワーク断・タイムアウト等により到達成否が不明な状態を示す。
	DeliveryOutcomeUnknown DeliveryOutcome = "UNKNOWN"
)

var (
	// ErrInvalidPushRequest は送信先・本文・リトライキー・アクセストークンが欠落している場合のエラー。
	ErrInvalidPushRequest = errors.New("invalid line push request")
)

// Client は LINE Messaging API へのプッシュ送信インターフェース（テストでモック差し替え可能）。
type Client interface {
	PushTextMessage(ctx context.Context, lineUserID, message, retryKey string) (DeliveryOutcome, error)
}

// HTTPClient は LINE Messaging API の /v2/bot/message/push を呼び出す本番用クライアント。
type HTTPClient struct {
	baseURL            string
	channelAccessToken string
	httpClient         *http.Client
}

// NewHTTPClient は HTTPClient を生成する。baseURL が空なら https://api.line.me、httpClient が nil なら 10 秒タイムアウトのクライアントを使う。
func NewHTTPClient(baseURL, channelAccessToken string, httpClient *http.Client) *HTTPClient {
	trimmedURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedURL == "" {
		trimmedURL = defaultBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &HTTPClient{
		baseURL:            trimmedURL,
		channelAccessToken: strings.TrimSpace(channelAccessToken),
		httpClient:         httpClient,
	}
}

type pushMessageRequest struct {
	To       string        `json:"to"`
	Messages []textMessage `json:"messages"`
}

type textMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// PushTextMessage は X-Line-Retry-Key を付与して LINE Messaging API へテキストメッセージを送信する。
//   - 2xx または 409 Conflict -> DeliveryOutcomeSent, nil
//   - その他 HTTP 4xx / 5xx  -> DeliveryOutcomeFailed, error（HTTP ステータスのみを含み機密情報は含めない）
//   - 通信失敗 / タイムアウト -> DeliveryOutcomeUnknown, error
func (c *HTTPClient) PushTextMessage(
	ctx context.Context,
	lineUserID, message, retryKey string,
) (DeliveryOutcome, error) {
	trimmedUserID := strings.TrimSpace(lineUserID)
	trimmedRetryKey := strings.TrimSpace(retryKey)
	if c == nil || c.channelAccessToken == "" ||
		trimmedUserID == "" ||
		strings.TrimSpace(message) == "" ||
		trimmedRetryKey == "" {
		return DeliveryOutcomeFailed, ErrInvalidPushRequest
	}

	payload := pushMessageRequest{
		To: trimmedUserID,
		Messages: []textMessage{
			{
				Type: "text",
				Text: message,
			},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return DeliveryOutcomeFailed, fmt.Errorf("marshal line push payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+pushMessagePath, bytes.NewReader(bodyBytes))
	if err != nil {
		return DeliveryOutcomeFailed, fmt.Errorf("create line push request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.channelAccessToken)
	req.Header.Set("X-Line-Retry-Key", trimmedRetryKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// ネットワーク断・タイムアウト等により LINE 側へ到達したか判定不能のため UNKNOWN を返す
		return DeliveryOutcomeUnknown, fmt.Errorf("send line push request: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBodyBytes))
		_ = resp.Body.Close()
	}()

	// 2xx は通常配信成功、409 Conflict は同一 X-Line-Retry-Key により前回到達済として安全に SENT 回復
	if (resp.StatusCode >= 200 && resp.StatusCode < 300) || resp.StatusCode == http.StatusConflict {
		return DeliveryOutcomeSent, nil
	}

	return DeliveryOutcomeFailed, fmt.Errorf("line push API returned HTTP %d", resp.StatusCode)
}
