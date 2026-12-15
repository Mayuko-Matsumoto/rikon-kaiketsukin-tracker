package line_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/line"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestHTTPClient(fn roundTripFunc) *http.Client {
	return &http.Client{Transport: fn}
}

func makeResponse(statusCode int, body string) *http.Response {
	return &http.Response{
		StatusCode: statusCode,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestHTTPClient_PushTextMessage(t *testing.T) {
	t.Parallel()

	const (
		baseURL  = "https://api.line.example"
		token    = "test-channel-access-token"
		userID   = "U0123456789abcdef"
		retryKey = "a1b2c3d4-0000-4000-8000-000000000001"
		msgBody  = "【本日が支払期限です】第9回（100,000円）の振込をお願いします。"
	)

	t.Run("200 OK は SENT を返し、Authorization・X-Line-Retry-Key・本文が正しく送信される", func(t *testing.T) {
		t.Parallel()

		var (
			gotMethod   string
			gotURL      string
			gotAuth     string
			gotRetryKey string
			gotPayload  struct {
				To       string `json:"to"`
				Messages []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"messages"`
			}
		)

		httpClient := newTestHTTPClient(func(r *http.Request) (*http.Response, error) {
			gotMethod = r.Method
			gotURL = r.URL.String()
			gotAuth = r.Header.Get("Authorization")
			gotRetryKey = r.Header.Get("X-Line-Retry-Key")
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode body: %v", err)
			}
			return makeResponse(http.StatusOK, `{}`), nil
		})

		client := line.NewHTTPClient(baseURL, token, httpClient)
		outcome, err := client.PushTextMessage(context.Background(), userID, msgBody, retryKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != line.DeliveryOutcomeSent {
			t.Fatalf("outcome = %s, want SENT", outcome)
		}
		if gotMethod != http.MethodPost {
			t.Errorf("method = %q, want POST", gotMethod)
		}
		if gotURL != baseURL+"/v2/bot/message/push" {
			t.Errorf("url = %q, want %q", gotURL, baseURL+"/v2/bot/message/push")
		}
		if gotAuth != "Bearer "+token {
			t.Errorf("Authorization = %q, want Bearer token", gotAuth)
		}
		if gotRetryKey != retryKey {
			t.Errorf("X-Line-Retry-Key = %q, want %q", gotRetryKey, retryKey)
		}
		if gotPayload.To != userID || len(gotPayload.Messages) != 1 || gotPayload.Messages[0].Type != "text" || gotPayload.Messages[0].Text != msgBody {
			t.Errorf("unexpected payload: %+v", gotPayload)
		}
	})

	t.Run("409 Conflict は同一リトライキー到達済みとして SENT を返す", func(t *testing.T) {
		t.Parallel()

		httpClient := newTestHTTPClient(func(_ *http.Request) (*http.Response, error) {
			return makeResponse(http.StatusConflict, `{"message":"The request has already been accepted"}`), nil
		})

		client := line.NewHTTPClient(baseURL, token, httpClient)
		outcome, err := client.PushTextMessage(context.Background(), userID, msgBody, retryKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != line.DeliveryOutcomeSent {
			t.Fatalf("outcome = %s, want SENT", outcome)
		}
	})

	t.Run("明示的な拒否(4xx)とリダイレクト(3xx)はFAILEDを返し、リダイレクトを追跡せずトークンも露出しない", func(t *testing.T) {
		t.Parallel()

		for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusBadRequest, http.StatusUnauthorized, http.StatusTooManyRequests} {
			statusCode := code
			callCount := 0
			httpClient := newTestHTTPClient(func(_ *http.Request) (*http.Response, error) {
				callCount++
				resp := makeResponse(statusCode, `{"message":"rejected"}`)
				if statusCode >= 300 && statusCode < 400 {
					resp.Header.Set("Location", "https://evil.example/steal")
				}
				return resp, nil
			})
			client := line.NewHTTPClient(baseURL, token, httpClient)

			outcome, err := client.PushTextMessage(context.Background(), userID, msgBody, retryKey)
			if err == nil {
				t.Fatalf("HTTP %d: expected error, got nil", statusCode)
			}
			if outcome != line.DeliveryOutcomeFailed {
				t.Errorf("HTTP %d: outcome = %s, want FAILED", statusCode, outcome)
			}
			if callCount != 1 {
				t.Errorf("HTTP %d: transport called %d times, want 1 (must not follow redirects)", statusCode, callCount)
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("HTTP %d: error leaked token: %v", statusCode, err)
			}
		}
	})

	t.Run("HTTP 5xx は受理可否不明のため UNKNOWN を返しトークンを含めない", func(t *testing.T) {
		t.Parallel()

		for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
			statusCode := code
			httpClient := newTestHTTPClient(func(_ *http.Request) (*http.Response, error) {
				return makeResponse(statusCode, `{"message":"internal error"}`), nil
			})
			client := line.NewHTTPClient(baseURL, token, httpClient)

			outcome, err := client.PushTextMessage(context.Background(), userID, msgBody, retryKey)
			if err == nil {
				t.Fatalf("HTTP %d: expected error, got nil", statusCode)
			}
			if outcome != line.DeliveryOutcomeUnknown {
				t.Errorf("HTTP %d: outcome = %s, want UNKNOWN", statusCode, outcome)
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("HTTP %d: error leaked token: %v", statusCode, err)
			}
		}
	})

	t.Run("タイムアウト等の通信エラーは UNKNOWN を返す", func(t *testing.T) {
		t.Parallel()

		httpClient := newTestHTTPClient(func(_ *http.Request) (*http.Response, error) {
			return nil, context.DeadlineExceeded
		})
		client := line.NewHTTPClient(baseURL, token, httpClient)

		outcome, err := client.PushTextMessage(context.Background(), userID, msgBody, retryKey)
		if err == nil {
			t.Fatal("expected timeout error, got nil")
		}
		if outcome != line.DeliveryOutcomeUnknown {
			t.Errorf("outcome = %s, want UNKNOWN", outcome)
		}
	})

	t.Run("必須パラメータ欠落は HTTP を叩かず ErrInvalidPushRequest (FAILED) を返す", func(t *testing.T) {
		t.Parallel()

		called := false
		httpClient := newTestHTTPClient(func(_ *http.Request) (*http.Response, error) {
			called = true
			return makeResponse(http.StatusOK, `{}`), nil
		})
		client := line.NewHTTPClient(baseURL, "", httpClient)

		outcome, err := client.PushTextMessage(context.Background(), userID, msgBody, retryKey)
		if !errors.Is(err, line.ErrInvalidPushRequest) {
			t.Fatalf("error = %v, want ErrInvalidPushRequest", err)
		}
		if outcome != line.DeliveryOutcomeFailed {
			t.Errorf("outcome = %s, want FAILED", outcome)
		}
		if called {
			t.Error("expected HTTP transport not to be called on invalid request")
		}
	})
}
