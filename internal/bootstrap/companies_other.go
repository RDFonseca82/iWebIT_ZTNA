//go:build !windows

package bootstrap

import "errors"

type CompanyRegistration struct {
    IdSync         string
    AgentKey       string
    AgentSecret    string
    CompanyName    string
    Status         string
    GatewayName    string
    Message        string
    LoginAvailable bool
    LastCheckedAt  string
}

func LoadCompanies() ([]CompanyRegistration, error) { return nil, nil }
func SaveCompanies([]CompanyRegistration) error { return nil }
func UpsertCompany(CompanyRegistration) ([]CompanyRegistration, error) { return nil, errors.New("multi-company storage is Windows-only") }
func CompanyCheckedNow() string { return "" }
