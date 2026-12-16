//go:build windows

package main

import (
    "context"
    "os"
    "strings"

    "github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
    "github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
)

func loadRegisteredCompanies() ([]bootstrap.CompanyRegistration, error) {
    companies, err := bootstrap.LoadCompanies()
    if err != nil {
        return nil, err
    }
    if len(companies) > 0 {
        return companies, nil
    }
    // Migrate the former single-company registry values without forcing the
    // user to enrol again after upgrading from an older agent.
    idSync := strings.TrimSpace(configuredIdSync())
    agentKey, agentSecret := bootstrap.AgentIdentity()
    if idSync == "" || agentKey == "" || agentSecret == "" {
        return companies, nil
    }
    company := bootstrap.CompanyRegistration{
        IdSync: idSync, AgentKey: agentKey, AgentSecret: agentSecret,
        CompanyName: "Empresa registada",
    }
    companies = []bootstrap.CompanyRegistration{company}
    if err := bootstrap.SaveCompanies(companies); err != nil {
        return nil, err
    }
    return companies, nil
}

func refreshRegisteredCompanies(ctx context.Context, baseURL string, companies []bootstrap.CompanyRegistration, agentVersion string) ([]bootstrap.CompanyRegistration, bool) {
    anyActive := false
    for i := range companies {
        if strings.TrimSpace(companies[i].AgentKey) == "" || strings.TrimSpace(companies[i].AgentSecret) == "" {
            companies[i].Status = "not_enrolled"
            companies[i].LoginAvailable = false
            companies[i].Message = "Registo incompleto; volte a registar o IdSync."
            continue
        }
        client, err := controlplane.NewUserClient(baseURL, companies[i].AgentKey, companies[i].AgentSecret)
        if err != nil {
            companies[i].Status = "error"
            companies[i].LoginAvailable = false
            companies[i].Message = err.Error()
            continue
        }
        status, heartbeatErr := client.Heartbeat(ctx, agentVersion)
        companies[i].LastCheckedAt = bootstrap.CompanyCheckedNow()
        if heartbeatErr != nil {
            companies[i].Status = "offline"
            companies[i].LoginAvailable = false
            companies[i].Message = "Não foi possível confirmar o estado desta empresa."
            continue
        }
        companies[i].Status = status.Status
        companies[i].GatewayName = strings.TrimSpace(status.GatewayName)
        if strings.TrimSpace(status.CompanyName) != "" {
            companies[i].CompanyName = strings.TrimSpace(status.CompanyName)
        }
        legacyName := "Empresa " + strings.TrimSpace(companies[i].IdSync)
        if strings.EqualFold(strings.TrimSpace(companies[i].CompanyName), legacyName) {
            companies[i].CompanyName = ""
        }
        companies[i].LoginAvailable = status.LoginAvailable && status.Status == "active" && companies[i].GatewayName != ""
        companies[i].Message = status.Message
        if companies[i].CompanyName == "" {
            companies[i].CompanyName = "Empresa registada"
        }
        if companies[i].LoginAvailable {
            anyActive = true
        }
    }
    _ = bootstrap.SaveCompanies(companies)
    return companies, anyActive
}

func registerCompanyEnrollment(ctx context.Context, baseURL, idSync, version string) (bootstrap.CompanyRegistration, error) {
    hostname, _ := os.Hostname()
    identity, err := controlplane.EnrollWindowsAgent(ctx, baseURL, idSync, hostname, os.Getenv("USERNAME"), version)
    if err != nil {
        return bootstrap.CompanyRegistration{}, err
    }
    company := bootstrap.CompanyRegistration{
        IdSync: idSync, AgentKey: identity.AgentKey, AgentSecret: identity.AgentSecret,
        CompanyName: strings.TrimSpace(identity.CompanyName),
        Status: identity.Status,
        Message: "Agente registado. Aguarda associação a uma gateway.",
        LoginAvailable: false,
    }
    if company.CompanyName == "" {
        company.CompanyName = "Empresa registada"
    }
    return company, nil
}
