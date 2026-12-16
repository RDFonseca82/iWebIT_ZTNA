//go:build windows

package bootstrap

import (
    "encoding/json"
    "errors"
    "strings"
    "time"

    "golang.org/x/sys/windows/registry"
)

// CompanyRegistration stores one Portal enrollment for the current Windows
// user. Secrets remain in HKCU and are never written to the UI or logs.
type CompanyRegistration struct {
    IdSync         string `json:"id_sync"`
    AgentKey       string `json:"agent_key"`
    AgentSecret    string `json:"agent_secret"`
    CompanyName    string `json:"company_name,omitempty"`
    Status         string `json:"status,omitempty"`
    GatewayName    string `json:"gateway_name,omitempty"`
    Message        string `json:"message,omitempty"`
    LoginAvailable bool   `json:"login_available"`
    LastCheckedAt  string `json:"last_checked_at,omitempty"`
}

const companiesValueName = "Companies"

func LoadCompanies() ([]CompanyRegistration, error) {
    key, err := registry.OpenKey(registry.CURRENT_USER, `Software\iWebIT\ZTNA`, registry.QUERY_VALUE)
    if err != nil {
        if errors.Is(err, registry.ErrNotExist) {
            return nil, nil
        }
        return nil, err
    }
    defer key.Close()
    raw, _, err := key.GetStringValue(companiesValueName)
    if err != nil {
        if errors.Is(err, registry.ErrNotExist) {
            return nil, nil
        }
        return nil, err
    }
    var companies []CompanyRegistration
    if err := json.Unmarshal([]byte(raw), &companies); err != nil {
        return nil, err
    }
    return normalizeCompanies(companies), nil
}

func SaveCompanies(companies []CompanyRegistration) error {
    companies = normalizeCompanies(companies)
    encoded, err := json.Marshal(companies)
    if err != nil {
        return err
    }
    key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\iWebIT\ZTNA`, registry.SET_VALUE)
    if err != nil {
        return err
    }
    defer key.Close()
    return key.SetStringValue(companiesValueName, string(encoded))
}

func UpsertCompany(company CompanyRegistration) ([]CompanyRegistration, error) {
    company.IdSync = strings.TrimSpace(company.IdSync)
    if company.IdSync == "" {
        return nil, errors.New("IdSync is required")
    }
    companies, err := LoadCompanies()
    if err != nil {
        return nil, err
    }
    found := false
    for i := range companies {
        if strings.EqualFold(companies[i].IdSync, company.IdSync) {
            if company.CompanyName == "" {
                company.CompanyName = companies[i].CompanyName
            }
            companies[i] = company
            found = true
            break
        }
    }
    if !found {
        companies = append(companies, company)
    }
    if err := SaveCompanies(companies); err != nil {
        return nil, err
    }
    return companies, nil
}

func CompanyCheckedNow() string {
    return time.Now().UTC().Format(time.RFC3339)
}

func normalizeCompanies(companies []CompanyRegistration) []CompanyRegistration {
    result := make([]CompanyRegistration, 0, len(companies))
    seen := map[string]bool{}
    for _, company := range companies {
        company.IdSync = strings.TrimSpace(company.IdSync)
        company.AgentKey = strings.TrimSpace(company.AgentKey)
        company.AgentSecret = strings.TrimSpace(company.AgentSecret)
        if company.IdSync == "" || seen[strings.ToLower(company.IdSync)] {
            continue
        }
        seen[strings.ToLower(company.IdSync)] = true
        result = append(result, company)
    }
    return result
}
