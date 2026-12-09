package controlplane

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/config"
)

type Client struct {
	baseURL string
	http    *http.Client
}

type EnrollmentRequest struct {
	Token       string `json:"token"`
	CSRPEM      string `json:"csr_pem"`
	PublicKey   string `json:"public_key"`
	AgentVersion string `json:"agent_version"`
}

type EnrollmentResponse struct {
	ConnectorID      string `json:"connector_id"`
	TenantID         string `json:"tenant_id"`
	CertificatePEM   string `json:"certificate_pem"`
	CACertificatePEM string `json:"ca_certificate_pem"`
}

type HeartbeatRequest struct {
	ConnectorID string `json:"connector_id"`
	TenantID    string `json:"tenant_id"`
	AgentVersion string `json:"agent_version"`
	Platform    string `json:"platform"`
}

type HeartbeatResponse struct {
	Status            string `json:"status"`
	ObservedPublicIP  string `json:"observed_public_ip"`
	ObservedPort      int    `json:"observed_port"`
	EndpointRevision  int64  `json:"endpoint_revision"`
	EndpointExpiresAt string `json:"endpoint_expires_at"`
	Transport         string `json:"transport"`
	NextHeartbeatSec  int    `json:"next_heartbeat_seconds"`
}

func New(baseURL string, credentials *config.Credentials) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("control plane URL is required")
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS13}
	if credentials != nil && credentials.CACertificatePEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(credentials.CACertificatePEM)) {
			return nil, errors.New("invalid CA certificate")
		}
		tlsConfig.RootCAs = pool
	}
	if credentials != nil && credentials.CertificatePEM != "" {
		certificate, err := tls.X509KeyPair([]byte(credentials.CertificatePEM), []byte(credentials.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("load client certificate: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{certificate}
	}

	return &Client{
		baseURL: baseURL,
		http: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsConfig},
		},
	}, nil
}

func GenerateEnrollmentKeypair(commonName string) (privateKeyPEM, csrPEM, publicKey string, err error) {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: x509pkixName(commonName),
	}, privateKey)
	if err != nil {
		return "", "", "", err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return "", "", "", err
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		return "", "", "", err
	}
	return pemEncode("PRIVATE KEY", privateDER), pemEncode("CERTIFICATE REQUEST", csrDER),
		base64.StdEncoding.EncodeToString(publicDER), nil
}

func (c *Client) Enroll(ctx context.Context, request EnrollmentRequest) (EnrollmentResponse, error) {
	var response EnrollmentResponse
	if err := c.postJSON(ctx, "/api/v1/ztna/connectors/enroll", request, &response); err != nil {
		return response, err
	}
	if response.ConnectorID == "" || response.CertificatePEM == "" {
		return response, errors.New("enrollment response is incomplete")
	}
	return response, nil
}

func (c *Client) Heartbeat(ctx context.Context, request HeartbeatRequest) (HeartbeatResponse, error) {
	var response HeartbeatResponse
	path := "/api/v1/ztna/connectors/" + request.ConnectorID + "/heartbeat"
	if err := c.postJSON(ctx, path, request, &response); err != nil {
		return response, err
	}
	return response, nil
}

func (c *Client) postJSON(ctx context.Context, path string, requestBody any, responseBody any) error {
	payload, err := json.Marshal(requestBody)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("control plane returned %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(response.Body).Decode(responseBody)
}

func pemEncode(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

func x509pkixName(commonName string) pkix.Name {
	return pkix.Name{CommonName: commonName}
}
