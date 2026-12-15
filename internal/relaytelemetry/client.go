package relaytelemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
)

type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

type Status struct {
	Name           string    `json:"name"`
	Version        string    `json:"version"`
	StartedAt      time.Time `json:"started_at"`
	ActiveGateways int       `json:"active_gateways"`
	ActiveClients  int       `json:"active_clients"`
	QueuedEvents   int       `json:"queued_events"`

	// Capacity fields are optional so an older Portal can continue accepting
	// the existing status contract unchanged.
	ActiveTunnels    int      `json:"active_tunnels,omitempty"`
	CPUPercent       *float64 `json:"cpu_percent,omitempty"`
	MemoryUsedBytes  *int64   `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes *int64   `json:"memory_total_bytes,omitempty"`
	DiskUsedBytes    *int64   `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes   *int64   `json:"disk_total_bytes,omitempty"`
	Load1            *float64 `json:"load_1,omitempty"`
	Load5            *float64 `json:"load_5,omitempty"`
	Load15           *float64 `json:"load_15,omitempty"`
	UptimeSeconds    *int64   `json:"uptime_seconds,omitempty"`
	BytesReceived    int64    `json:"bytes_received,omitempty"`
	BytesSent        int64    `json:"bytes_sent,omitempty"`
}

func New(baseURL, apiKey string) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" || len(strings.TrimSpace(apiKey)) < 32 {
		return nil, errors.New("relay telemetry URL and API key are required")
	}
	return &Client{baseURL: baseURL, apiKey: strings.TrimSpace(apiKey), http: &http.Client{Timeout: 20 * time.Second}}, nil
}

func (c *Client) Status(ctx context.Context, status Status) error {
	return c.post(ctx, "/api/v1/ztna/relay/status", status)
}

func (c *Client) Logs(ctx context.Context, events []logbuffer.Event) error {
	if len(events) == 0 || len(events) > 50 {
		return errors.New("relay log batch must contain 1 to 50 events")
	}
	return c.post(ctx, "/api/v1/ztna/relay/logs", map[string]any{"events": events})
}

func (c *Client) post(ctx context.Context, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-IWebIT-Relay-Key", c.apiKey)
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("relay telemetry returned %s", response.Status)
	}
	return nil
}
