package controlplane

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

type UserClient struct {
	baseURL      string
	connectorKey string
	http         *http.Client
	token        string
}

type UserLoginResponse struct {
	Success       bool   `json:"success"`
	MFARequired   bool   `json:"mfa_required"`
	ChallengeToken string `json:"challenge_token"`
	Method        string `json:"method"`
	MaskedMobile  string `json:"masked_mobile"`
}

type UserSession struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

type UserConfig struct {
	Revision          int64            `json:"revision"`
	RelayURL          string           `json:"relay_url"`
	DirectEnabled     bool             `json:"direct_enabled"`
	HeartbeatSeconds  int              `json:"heartbeat_seconds"`
	AutoUpdateEnabled bool             `json:"auto_update_enabled"`
	InactivityTimeoutMinutes int        `json:"inactivity_timeout_minutes"`
	UpdateChannel     string           `json:"update_channel"`
	Applications      []map[string]any `json:"applications"`
	Policies          []map[string]any `json:"policies"`
}

func NewUserClient(baseURL, connectorKey string) (*UserClient, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	connectorKey = strings.TrimSpace(connectorKey)
	if baseURL == "" || connectorKey == "" {
		return nil, errors.New("control plane URL and connector key are required")
	}
	return &UserClient{baseURL: baseURL, connectorKey: connectorKey, http: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *UserClient) Login(ctx context.Context, username, password string) (UserLoginResponse, error) {
	var response UserLoginResponse
	err := c.request(ctx, http.MethodPost, "/api/v1/ztna/client/login", map[string]string{
		"connector_key": c.connectorKey, "username": username, "password": password,
	}, &response, false)
	return response, err
}

func (c *UserClient) RequestSMS(ctx context.Context, challengeToken string) error {
	return c.request(ctx, http.MethodPost, "/api/v1/ztna/client/mfa/request-sms", map[string]string{
		"challenge_token": challengeToken,
	}, nil, false)
}

func (c *UserClient) VerifyMFA(ctx context.Context, challengeToken, code string) (UserSession, error) {
	var response struct {
		Session UserSession `json:"session"`
	}
	if err := c.request(ctx, http.MethodPost, "/api/v1/ztna/client/mfa/verify", map[string]string{
		"challenge_token": challengeToken, "code": code,
	}, &response, false); err != nil {
		return response.Session, err
	}
	if response.Session.Token == "" {
		return response.Session, errors.New("Portal did not return a user session")
	}
	c.token = response.Session.Token
	return response.Session, nil
}

func (c *UserClient) Config(ctx context.Context) (UserConfig, error) {
	var response struct {
		Config UserConfig `json:"config"`
	}
	if err := c.request(ctx, http.MethodGet, "/api/v1/ztna/client/config", nil, &response, true); err != nil {
		return response.Config, err
	}
	return response.Config, nil
}

func (c *UserClient) Logout(ctx context.Context) error {
	return c.request(ctx, http.MethodPost, "/api/v1/ztna/client/logout", nil, nil, true)
}

func (c *UserClient) ChangePassword(ctx context.Context, currentPassword, newPassword string) error {
	return c.request(ctx, http.MethodPost, "/api/v1/ztna/client/password", map[string]string{
		"current_password": currentPassword,
		"new_password": newPassword,
		"new_password_confirmation": newPassword,
	}, nil, true)
}

func (c *UserClient) request(ctx context.Context, method, path string, body any, output any, authenticated bool) error {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	if authenticated {
		if c.token == "" {
			return errors.New("ZTNA user session is empty")
		}
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("Portal returned %s: %s", response.Status, strings.TrimSpace(string(raw)))
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(output)
}
