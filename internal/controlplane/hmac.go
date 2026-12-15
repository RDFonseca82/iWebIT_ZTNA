package controlplane

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
)

type HMACClient struct {
	baseURL      string
	connectorKey string
	idSync       string
	secret       string
	http         *http.Client
}

type EnrollmentResponse struct {
	Connector struct {
		ConnectorKey string `json:"connector_key"`
		APIKey       string `json:"api_key"`
		IDSync       string `json:"id_sync"`
		CompanyID    int    `json:"company_id"`
	} `json:"connector"`
	ControlPlaneURL string `json:"control_plane_url"`
}

type PortalConfig struct {
	Revision          int64            `json:"revision"`
	RelayURL          string           `json:"relay_url"`
	DirectEnabled     bool             `json:"direct_enabled"`
	HeartbeatSeconds  int              `json:"heartbeat_seconds"`
	AutoUpdateEnabled bool             `json:"auto_update_enabled"`
	UpdateChannel     string           `json:"update_channel"`
	Applications      []map[string]any `json:"applications"`
	Policies          []map[string]any `json:"policies"`
}
type RelayTicket struct { RelayURL string `json:"relay_url"`; Ticket string `json:"ticket"` }

type GatewayTelemetry struct {
	CPUPercent       *float64 `json:"cpu_percent,omitempty"`
	MemoryUsedBytes  *int64   `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes *int64   `json:"memory_total_bytes,omitempty"`
	DiskUsedBytes    *int64   `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes   *int64   `json:"disk_total_bytes,omitempty"`
	Load1            *float64 `json:"load_1,omitempty"`
	Load5            *float64 `json:"load_5,omitempty"`
	Load15           *float64 `json:"load_15,omitempty"`
	UptimeSeconds    *int64   `json:"uptime_seconds,omitempty"`
	ActiveTunnels    int      `json:"active_tunnels,omitempty"`
	ActiveSessions   int      `json:"active_sessions,omitempty"`
	BytesReceived    int64    `json:"bytes_received,omitempty"`
	BytesSent        int64    `json:"bytes_sent,omitempty"`
}

type heartbeatRequest struct {
	PublicPort     int    `json:"public_port,omitempty"`
	AgentVersion   string `json:"agent_version"`
	Transport      string `json:"transport"`
	ConfigRevision int64  `json:"config_revision,omitempty"`
	Error          string `json:"error,omitempty"`
	GatewayTelemetry
}

type heartbeatResponse struct {
	ConfigRevision int64 `json:"config_revision"`
}

type auditRequest struct {
	EventType     string `json:"event_type"`
	Decision      string `json:"decision,omitempty"`
	ApplicationID int    `json:"application_id,omitempty"`
	UserSubject   string `json:"user_subject,omitempty"`
	Details       string `json:"details,omitempty"`
}

func NewHMACClient(baseURL, connectorKey, idSync, apiKey string) (*HMACClient, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	connectorKey = strings.TrimSpace(connectorKey)
	idSync = strings.TrimSpace(idSync)
	parts := strings.SplitN(strings.TrimSpace(apiKey), ".", 2)
	if baseURL == "" || connectorKey == "" || idSync == "" || len(parts) != 2 || parts[0] != connectorKey || parts[1] == "" {
		return nil, errors.New("invalid ZTNA HMAC credentials")
	}
	return &HMACClient{
		baseURL: baseURL, connectorKey: connectorKey, idSync: idSync, secret: parts[1],
		http: &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func (c *HMACClient) Config(ctx context.Context) (PortalConfig, error) {
	var response struct {
		Success bool         `json:"success"`
		Config  PortalConfig `json:"config"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/ztna/connectors/"+c.connectorKey+"/config", nil, &response); err != nil {
		return response.Config, err
	}
	return response.Config, nil
}

func (c *HMACClient) Heartbeat(ctx context.Context, version, transport string, port int, revision int64, errorText string, telemetry GatewayTelemetry) (int64, error) {
	var response heartbeatResponse
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/ztna/connectors/"+c.connectorKey+"/heartbeat", heartbeatRequest{
		PublicPort: port, AgentVersion: version, Transport: transport, ConfigRevision: revision, Error: errorText, GatewayTelemetry: telemetry,
	}, &response); err != nil {
		return 0, err
	}
	return response.ConfigRevision, nil
}

func (c *HMACClient) Audit(ctx context.Context, eventType, decision string, applicationID int, subject, details string) error {
	var response map[string]any
	return c.doJSON(ctx, http.MethodPost, "/api/v1/ztna/connectors/"+c.connectorKey+"/audit", auditRequest{
		EventType: eventType, Decision: decision, ApplicationID: applicationID, UserSubject: subject, Details: details,
	}, &response)
}

func (c *HMACClient) Logs(ctx context.Context, events []logbuffer.Event) error {
	var response struct {
		Stored int `json:"stored"`
	}
	return c.doJSON(ctx, http.MethodPost, "/api/v1/ztna/connectors/"+c.connectorKey+"/logs", map[string]any{
		"events": events,
	}, &response)
}
func (c *HMACClient) RelayTicket(ctx context.Context) (RelayTicket,error) { var response RelayTicket;err:=c.doJSON(ctx,http.MethodPost,"/api/v1/ztna/connectors/"+c.connectorKey+"/relay-ticket",map[string]string{},&response);return response,err }

func (c *HMACClient) doJSON(ctx context.Context, method, path string, body any, output any) error {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonceBytes := make([]byte, 18)
	if _, err := io.ReadFull(rand.Reader, nonceBytes); err != nil {
		return err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes)
	mac := hmac.New(sha256.New, []byte(c.secret))
	_, _ = io.WriteString(mac, c.idSync+"."+timestamp+"."+nonce+"."+string(payload))
	signature := hex.EncodeToString(mac.Sum(nil))

	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-IWebIT-Connector", c.connectorKey)
	request.Header.Set("X-IWebIT-Sync-ID", c.idSync)
	request.Header.Set("X-IWebIT-Timestamp", timestamp)
	request.Header.Set("X-IWebIT-Nonce", nonce)
	request.Header.Set("X-IWebIT-Signature", signature)

	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("control plane returned %s: %s", response.Status, strings.TrimSpace(string(raw)))
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(output)
}

func EnrollWithToken(ctx context.Context, baseURL, token, name, idSync, version, publicKey string) (EnrollmentResponse, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return EnrollmentResponse{}, errors.New("control plane URL is required")
	}
	payload, err := json.Marshal(map[string]string{
		"token": token, "name": name, "id_sync": idSync, "public_key": publicKey, "agent_version": version,
	})
	if err != nil {
		return EnrollmentResponse{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/ztna/enroll", bytes.NewReader(payload))
	if err != nil {
		return EnrollmentResponse{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		return EnrollmentResponse{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return EnrollmentResponse{}, fmt.Errorf("enrollment returned %s: %s", response.Status, strings.TrimSpace(string(raw)))
	}
	var result EnrollmentResponse
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return result, err
	}
	if result.Connector.ConnectorKey == "" || result.Connector.APIKey == "" || result.Connector.IDSync == "" {
		return result, errors.New("enrollment response is incomplete")
	}
	return result, nil
}
