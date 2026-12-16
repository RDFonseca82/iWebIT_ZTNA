//go:build !windows

package main

import (
    "context"
    "fmt"

    "github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
)

func loadRegisteredCompanies() ([]bootstrap.CompanyRegistration, error) { return nil, nil }
func refreshRegisteredCompanies(context.Context, string, []bootstrap.CompanyRegistration, string) ([]bootstrap.CompanyRegistration, bool) { return nil, false }
func registerCompanyEnrollment(context.Context, string, string, string) (bootstrap.CompanyRegistration, error) {
    return bootstrap.CompanyRegistration{}, fmt.Errorf("multi-company enrollment is Windows-only")
}
