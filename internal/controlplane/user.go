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

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
)

type UserClient struct {
	baseURL      string
	agentKey     string
	agentSecret  string
	http         *http.Client
	token        string
}

func companyNameValue(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case map[string]any:
		for _, key := range []string{"company_name", "companyName", "name", "display_name", "displayName"} {
			if name, ok := typed[key].(string); ok && strings.TrimSpace(name) != "" {
				return strings.TrimSpace(name)
			}
		}
		for _, key := range []string{"company", "organization", "data", "agent", "result"} {
			if name := companyNameValue(typed[key]); name != "" { return name }
		}
	}
	return ""
}

type AgentEnrollment struct {
	AgentKey     string `json:"agent_key"`
	AgentSecret  string `json:"agent_secret"`
	CompanyName  string `json:"company_name"`
	Status       string `json:"status"`
}

func (e *AgentEnrollment) UnmarshalJSON(data []byte) error {
	type alias AgentEnrollment
	var raw struct {
		alias
		CompanyNameCamel string `json:"companyName"`
		Company         any    `json:"company"`
		Organization    string `json:"organization_name"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*e = AgentEnrollment(raw.alias)
	if strings.TrimSpace(e.CompanyName) == "" {
		e.CompanyName = strings.TrimSpace(raw.CompanyNameCamel)
	}
	if strings.TrimSpace(e.CompanyName) == "" {
		e.CompanyName = companyNameValue(raw.Company)
	}
	if strings.TrimSpace(e.CompanyName) == "" {
		e.CompanyName = strings.TrimSpace(raw.Organization)
	}
	return nil
}

// AgentStatus is deliberately limited to operational state. It contains no
// gateway address, secret or policy data and can safely be read while an agent
// is still pending administrator approval.
type AgentStatus struct {
	Status         string `json:"status"`
	CompanyName    string `json:"company_name"`
	GatewayName    string `json:"gateway_name"`
	LoginAvailable bool   `json:"login_available"`
	Message        string `json:"message"`
}

func (s *AgentStatus) UnmarshalJSON(data []byte) error {
	type alias AgentStatus
	var raw struct {
		alias
		CompanyNameCamel string            `json:"companyName"`
		Company         any               `json:"company"`
		Organization    string            `json:"organization_name"`
		CompanyObject   map[string]any     `json:"company_object"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = AgentStatus(raw.alias)
	if strings.TrimSpace(s.CompanyName) == "" {
		s.CompanyName = strings.TrimSpace(raw.CompanyNameCamel)
	}
	if strings.TrimSpace(s.CompanyName) == "" {
		s.CompanyName = companyNameValue(raw.Company)
	}
	if strings.TrimSpace(s.CompanyName) == "" {
		s.CompanyName = strings.TrimSpace(raw.Organization)
	}
	if strings.TrimSpace(s.CompanyName) == "" && raw.CompanyObject != nil {
		if value, ok := raw.CompanyObject["name"].(string); ok {
			s.CompanyName = strings.TrimSpace(value)
		}
	}
	return nil
}

type UserLoginResponse struct {
	Success       bool   `json:"success"`
	MFARequired   bool   `json:"mfa_required"`
	ChallengeToken string `json:"challenge_token"`
	Method        string `json:"method"`
	MaskedMobile  string `json:"masked_mobile"`
	MaskedEmail   string `json:"masked_email"`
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

func NewUserClient(baseURL, agentKey string, agentSecret ...string) (*UserClient, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	agentKey = strings.TrimSpace(agentKey)
	if baseURL == "" || agentKey == "" {
		return nil, errors.New("control plane URL and agent key are required")
	}
	secret := ""
	if len(agentSecret) > 0 {
		secret = strings.TrimSpace(agentSecret[0])
	}
	return &UserClient{baseURL: baseURL, agentKey: agentKey, agentSecret: secret, http: &http.Client{Timeout: 30 * time.Second}}, nil
}

func EnrollWindowsAgent(ctx context.Context, baseURL, idSync, hostname, windowsUser, version string) (AgentEnrollment, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" || strings.TrimSpace(idSync) == "" {
		return AgentEnrollment{}, errors.New("control plane URL and IdSync are required")
	}
	client := &UserClient{baseURL: baseURL, http: &http.Client{Timeout: 30 * time.Second}}
	var response struct {
		Agent       AgentEnrollment `json:"agent"`
		Company     any             `json:"company"`
		CompanyName string          `json:"company_name"`
		CompanyCamel string         `json:"companyName"`
		Data        map[string]any  `json:"data"`
	}
	if err := client.request(ctx, http.MethodPost, "/api/v1/ztna/client/enroll", map[string]string{
		"id_sync": strings.TrimSpace(idSync), "hostname": strings.TrimSpace(hostname),
		"windows_user": strings.TrimSpace(windowsUser), "agent_version": strings.TrimSpace(version),
	}, &response, false); err != nil {
		return response.Agent, err
	}
	if strings.TrimSpace(response.Agent.CompanyName) == "" {
		response.Agent.CompanyName = strings.TrimSpace(response.CompanyName)
		if response.Agent.CompanyName == "" { response.Agent.CompanyName = strings.TrimSpace(response.CompanyCamel) }
		if response.Agent.CompanyName == "" { response.Agent.CompanyName = companyNameValue(response.Company) }
		if response.Agent.CompanyName == "" { response.Agent.CompanyName = companyNameValue(response.Data) }
	}
	if response.Agent.AgentKey == "" || response.Agent.AgentSecret == "" {
		return response.Agent, errors.New("Portal did not return a Windows agent identity")
	}
	return response.Agent, nil
}

func (c *UserClient) Heartbeat(ctx context.Context, version string) (AgentStatus, error) {
	var response struct {
		Agent       AgentStatus    `json:"agent"`
		Company     any            `json:"company"`
		CompanyName string         `json:"company_name"`
		CompanyCamel string       `json:"companyName"`
		Data        map[string]any `json:"data"`
	}
	err := c.request(ctx, http.MethodPost, "/api/v1/ztna/client/heartbeat", map[string]string{
		"agent_key": c.agentKey, "agent_secret": c.agentSecret, "agent_version": version,
	}, &response, false)
	if err == nil && strings.TrimSpace(response.Agent.CompanyName) == "" {
		response.Agent.CompanyName = companyNameValue(response.Company)
		if response.Agent.CompanyName == "" { response.Agent.CompanyName = companyNameValue(response.Data) }
	}
	return response.Agent, err
}

func (c *UserClient) Logs(ctx context.Context, events []logbuffer.Event) error {
	var response struct {
		Stored int `json:"stored"`
	}
	return c.request(ctx, http.MethodPost, "/api/v1/ztna/client/logs", map[string]any{
		"agent_key": c.agentKey, "agent_secret": c.agentSecret, "events": events,
	}, &response, false)
}

func (c *UserClient) Login(ctx context.Context, username, password string) (UserLoginResponse, error) {
	var response UserLoginResponse
	body := map[string]string{
		"agent_key": c.agentKey, "username": username, "password": password,
	}
	if c.agentSecret != "" {
		body["agent_secret"] = c.agentSecret
	} else {
		body["connector_key"] = c.agentKey
	}
	err := c.request(ctx, http.MethodPost, "/api/v1/ztna/client/login", body, &response, false)
	return response, err
}

func (c *UserClient) RequestSMS(ctx context.Context, challengeToken string) error {
	return c.request(ctx, http.MethodPost, "/api/v1/ztna/client/mfa/request-sms", map[string]string{
		"challenge_token": challengeToken,
	}, nil, false)
}

func (c *UserClient) RequestEmail(ctx context.Context, challengeToken string) error {
	return c.request(ctx, http.MethodPost, "/api/v1/ztna/client/mfa/request-email", map[string]string{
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
func (c *UserClient) TunnelTicket(ctx context.Context, applicationID int) (RelayTicket, error) {
	var response struct { RelayURL string `json:"relay_url"`; Ticket string `json:"ticket"` }
	err:=c.request(ctx,http.MethodPost,"/api/v1/ztna/client/tunnel-ticket",map[string]int{"application_id":applicationID},&response,true)
	return RelayTicket{RelayURL:response.RelayURL,Ticket:response.Ticket},err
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
