package main

import (
	"context"
	"log"
	"strings"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
)

// recoverDeletedEnrollment makes a Portal-side permanent deletion safe for a
// later installation. A deleted identity receives 401/404 from heartbeat; the
// client clears only those stale local credentials and continues through the
// normal IdSync enrollment path. Network and server errors deliberately keep
// the identity unchanged.
func recoverDeletedEnrollment(ctx context.Context, baseURL, agentKey, agentSecret string) (string, string) {
	if strings.TrimSpace(agentKey) == "" || strings.TrimSpace(agentSecret) == "" {
		return agentKey, agentSecret
	}

	client, err := controlplane.NewUserClient(baseURL, agentKey, agentSecret)
	if err != nil {
		return agentKey, agentSecret
	}
	if _, err = client.Heartbeat(ctx, version); err == nil {
		return agentKey, agentSecret
	}

	message := strings.ToLower(err.Error())
	// The Portal deliberately replies 403 agent_identity_invalid after an
	// administrator permanently deletes the computer. Treat that response like
	// 401/404, but never reset enrollment for unrelated authorization errors.
	identityWasDeleted := strings.Contains(message, "portal returned 401") ||
		strings.Contains(message, "portal returned 404") ||
		(strings.Contains(message, "portal returned 403") && strings.Contains(message, "agent_identity_invalid"))
	if !identityWasDeleted {
		return agentKey, agentSecret
	}

	if clearErr := bootstrap.ClearAgentIdentity(); clearErr != nil {
		log.Printf("warning: stale Portal enrollment was rejected but local identity could not be cleared: %v", clearErr)
		return agentKey, agentSecret
	}
	log.Printf("Portal enrollment no longer exists; local identity cleared and the agent will enroll again using IdSync")
	return "", ""
}
