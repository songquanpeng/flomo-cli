package flomo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const wechatPollInterval = 3 * time.Second

var ErrSessionExpired = errors.New("flomo session expired; run `flomo login` again")

type WeChatChallenge struct {
	URL        string
	key        string
	validUntil time.Time
}

type Session struct {
	AccessToken     string
	RefreshToken    string
	AccessExpiresAt int64
}

type sessionDTO struct {
	AccessToken          string      `json:"access_token"`
	RefreshToken         string      `json:"refresh_token"`
	AccessExpiresAt      json.Number `json:"access_expires_at"`
	AccessTokenExpiresAt json.Number `json:"access_token_expires_at"`
	ExpiresIn            json.Number `json:"expires_in"`
}

func (c *Client) StartWeChatLogin(ctx context.Context) (WeChatChallenge, error) {
	var result struct {
		URL           string `json:"url"`
		Key           string `json:"uniqueKey"`
		ExpireSeconds int    `json:"expire_seconds"`
	}
	if err := c.sessionCall(ctx, "/wechat_account/generate_oa_login_qrcode", nil, &result); err != nil {
		return WeChatChallenge{}, fmt.Errorf("request WeChat QR code: %w", sessionError(err))
	}
	if result.URL == "" || result.Key == "" {
		return WeChatChallenge{}, errors.New("flomo returned an incomplete WeChat QR challenge")
	}
	lifetime := 20 * wechatPollInterval
	if result.ExpireSeconds > 0 && result.ExpireSeconds < int(lifetime/time.Second) {
		lifetime = time.Duration(result.ExpireSeconds) * time.Second
	}
	return WeChatChallenge{URL: result.URL, key: result.Key, validUntil: c.now().Add(lifetime)}, nil
}

func (c *Client) WaitWeChatLogin(ctx context.Context, challenge WeChatChallenge) (Session, error) {
	ctx, cancel := context.WithDeadline(ctx, challenge.validUntil)
	defer cancel()
	for {
		session, err := c.pollWeChatLogin(ctx, challenge.key)
		if errors.Is(err, context.DeadlineExceeded) {
			return Session{}, errors.New("WeChat QR code expired; run `flomo login` for a new code")
		}
		if err != nil || session.AccessToken != "" {
			return session, err
		}
	}
}

func (c *Client) pollWeChatLogin(ctx context.Context, key string) (Session, error) {
	if err := c.sleep(ctx, wechatPollInterval); err != nil {
		return Session{}, err
	}
	var result struct {
		Auth sessionDTO `json:"auth"`
		User sessionDTO `json:"user"`
	}
	err := c.sessionCall(ctx, "/wechat_account/login_by_oa_qrcode", map[string]any{"uniqueKey": key}, &result)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == -1 && strings.TrimSpace(apiErr.Message) == "二维码尚未扫码" {
		return Session{}, nil
	}
	if err != nil {
		return Session{}, fmt.Errorf("check WeChat login: %w", sessionError(err))
	}
	if result.Auth.AccessToken != "" {
		return result.Auth.session(c.now()), nil
	}
	if result.User.AccessToken != "" {
		return result.User.session(c.now()), nil
	}
	return Session{}, errors.New("finish binding or registering your WeChat account at https://v.flomoapp.com/login/, then run `flomo login` again")
}

func (c *Client) RefreshSession(ctx context.Context, refreshToken string) (Session, error) {
	var result struct {
		Auth sessionDTO `json:"auth"`
	}
	err := c.sessionCall(ctx, "/auth/refresh", map[string]any{"refresh_token": refreshToken}, &result)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == -10 {
		return Session{}, ErrSessionExpired
	}
	if err != nil {
		return Session{}, fmt.Errorf("refresh flomo session: %w", sessionError(err))
	}
	if result.Auth.AccessToken == "" {
		return Session{}, errors.New("flomo session refresh returned no access token")
	}
	session := result.Auth.session(c.now())
	if session.RefreshToken == "" {
		session.RefreshToken = refreshToken
	}
	return session, nil
}

func (c *Client) sessionCall(ctx context.Context, path string, params map[string]any, output any) error {
	if params == nil {
		params = make(map[string]any)
	}
	params["webp"] = "1"
	params["supports_video"] = 1
	return c.call(ctx, http.MethodPost, 2, path, params, output)
}

func sessionError(err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return &APIError{Code: apiErr.Code}
	}
	return err
}

func (dto sessionDTO) session(now time.Time) Session {
	expiresAt, _ := dto.AccessExpiresAt.Int64()
	if expiresAt <= 0 {
		expiresAt, _ = dto.AccessTokenExpiresAt.Int64()
	}
	if expiresAt > 1e12 {
		expiresAt /= 1000
	}
	if expiresAt <= 0 {
		seconds, _ := dto.ExpiresIn.Int64()
		if seconds <= 0 {
			seconds = 1800
		}
		expiresAt = now.Unix() + seconds
	}
	return Session{AccessToken: dto.AccessToken, RefreshToken: dto.RefreshToken, AccessExpiresAt: expiresAt}
}
