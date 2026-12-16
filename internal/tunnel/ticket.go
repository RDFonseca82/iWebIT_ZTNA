package tunnel

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Ticket is signed by the Portal and verified only by ztna.iwebit.app.  A
// gateway and client may read their claims but cannot mint or extend them.
type Ticket struct {
	Version       int    `json:"v"`
	Role          string `json:"role"`
	ConnectorKey  string `json:"connector_key"`
	ApplicationID int    `json:"application_id,omitempty"`
	Hostname      string `json:"hostname,omitempty"`
	Port          int    `json:"port,omitempty"`
	Protocol      string `json:"protocol,omitempty"`
	SessionID     int    `json:"session_id,omitempty"`
	Subject       string `json:"subject,omitempty"`
	IssuedAt      int64  `json:"iat"`
	ExpiresAt     int64  `json:"exp"`
	ID            string `json:"jti"`
}

func VerifyTicket(encoded, signingKey string, now time.Time) (Ticket, error) {
	var ticket Ticket
	parts := strings.Split(encoded, ".")
	if len(parts) != 2 || len(signingKey) < 32 {
		return ticket, errors.New("invalid relay ticket")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ticket, errors.New("invalid relay ticket payload")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(signature) != sha256.Size {
		return ticket, errors.New("invalid relay ticket signature")
	}
	mac := hmac.New(sha256.New, []byte(signingKey))
	_, _ = mac.Write([]byte(parts[0]))
	if !hmac.Equal(signature, mac.Sum(nil)) || json.Unmarshal(payload, &ticket) != nil {
		return Ticket{}, errors.New("relay ticket verification failed")
	}
	const maxTicketLifetime = 15 * time.Minute
	if ticket.Version != 1 || ticket.Role == "" || ticket.ConnectorKey == "" || ticket.ID == "" ||
		ticket.ExpiresAt < now.Unix() ||
		ticket.IssuedAt > now.Add(time.Minute).Unix() ||
		ticket.IssuedAt < now.Add(-maxTicketLifetime).Unix() ||
		ticket.ExpiresAt-ticket.IssuedAt > int64(maxTicketLifetime/time.Second) {
		return Ticket{}, errors.New("relay ticket is expired or incomplete")
	}
	if ticket.Role == "client" && (ticket.ApplicationID < 1 || ticket.Hostname == "" || ticket.Port < 1 || ticket.Port > 65535) {
		return Ticket{}, errors.New("client relay ticket is incomplete")
	}
	return ticket, nil
}
