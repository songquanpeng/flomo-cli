package flomo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestWeChatLoginWebAPIContract(t *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" || r.Header.Get("device-id") != "test-device" {
			t.Errorf("unexpected auth request: %s %s", r.Method, r.URL.Path)
		}
		body := map[string]any{}
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		signature := body["sign"]
		delete(body, "sign")
		if signature != sign(body) || body["webp"] != "1" || body["supports_video"] != json.Number("1") {
			t.Error("missing or invalid signed web metadata")
		}
		switch r.URL.Path {
		case "/api/v2/wechat_account/generate_oa_login_qrcode":
			fmt.Fprint(w, `{"code":0,"data":{"url":"https://example.com/qr","uniqueKey":"test-key","expire_seconds":60}}`)
		case "/api/v2/wechat_account/login_by_oa_qrcode":
			if body["uniqueKey"] != "test-key" {
				t.Error("poll did not use the server's challenge key")
			}
			if polls.Add(1) == 1 {
				fmt.Fprint(w, `{"code":-1,"message":"二维码尚未扫码","data":null}`)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"auth":{"access_token":"access","refresh_token":"refresh","access_expires_at":"1893456000000"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "", "test-device")
	client.sleep = func(ctx context.Context, duration time.Duration) error {
		if duration != 3*time.Second {
			t.Errorf("poll interval = %s", duration)
		}
		return ctx.Err()
	}
	ctx := context.Background()
	challenge, err := client.StartWeChatLogin(ctx)
	if err != nil || challenge.URL != "https://example.com/qr" {
		t.Fatalf("invalid challenge: %v", err)
	}
	got, err := client.WaitWeChatLogin(ctx, challenge)
	want := Session{AccessToken: "access", RefreshToken: "refresh", AccessExpiresAt: 1893456000}
	if err != nil || got != want || polls.Load() != 2 {
		t.Fatalf("unexpected login result or poll count %d: %v", polls.Load(), err)
	}
}
