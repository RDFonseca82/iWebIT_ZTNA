//go:build windows

package main

import (
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

type uiField struct {
	Name  string
	Label string
	Type  string
	Value string
}

func configuredIdSync() string {
	if value := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_ID_SYNC")); value != "" {
		return value
	}
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(root, `SOFTWARE\iWebIT\ZTNA`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		value, _, valueErr := key.GetStringValue("IdSync")
		_ = key.Close()
		if valueErr == nil && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// ensureConfiguredIdSync is a safety net for software deployment tools that
// run the MSI silently without the required IDSYNC property.  Interactive MSI
// installs ask first; this fallback makes an incomplete deployment recoverable
// instead of exiting before the tray icon is created.
func ensureConfiguredIdSync() (string, error) {
	if idSync := configuredIdSync(); idSync != "" {
		return idSync, nil
	}
	values, err := browserForm(
		"Configuração inicial iWebIT ZTNA",
		"Introduza o IdSync da empresa para registar este computador no Portal. O agente ficará pendente até ser associado a uma gateway pelo administrador.",
		[]uiField{{Name: "idsync", Label: "IdSync da empresa", Type: "text"}},
	)
	if err != nil {
		return "", err
	}
	idSync := strings.TrimSpace(values["idsync"])
	if idSync == "" {
		return "", fmt.Errorf("o IdSync é obrigatório")
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `SOFTWARE\iWebIT\ZTNA`, registry.SET_VALUE)
	if err != nil {
		return "", fmt.Errorf("não foi possível guardar o IdSync para este utilizador: %w", err)
	}
	defer key.Close()
	if err := key.SetStringValue("IdSync", idSync); err != nil {
		return "", fmt.Errorf("não foi possível guardar o IdSync para este utilizador: %w", err)
	}
	_ = os.Setenv("IWEBIT_ZTNA_ID_SYNC", idSync)
	return idSync, nil
}

func collectStartupCredentials(idSync string) (string, string, error) {
	username := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_USERNAME"))
	password := os.Getenv("IWEBIT_ZTNA_PASSWORD")
	fields := make([]uiField, 0, 3)
	if idSync == "" {
		fields = append(fields, uiField{Name: "idsync", Label: "IdSync da empresa", Type: "text"})
	}
	if username == "" {
		fields = append(fields, uiField{Name: "username", Label: "Utilizador ZTNA", Type: "text"})
	}
	if password == "" {
		fields = append(fields, uiField{Name: "password", Label: "Password ZTNA", Type: "password"})
	}
	if len(fields) == 0 {
		return username, password, nil
	}
	values, err := browserForm("Configuração e ligação ZTNA", "Introduza os dados para iniciar o agente.", fields)
	if err != nil {
		return "", "", err
	}
	if idSync == "" {
		idSync = strings.TrimSpace(values["idsync"])
		if idSync == "" {
			return "", "", fmt.Errorf("o IdSync é obrigatório")
		}
		_ = os.Setenv("IWEBIT_ZTNA_ID_SYNC", idSync)
	}
	if username == "" {
		username = strings.TrimSpace(values["username"])
	}
	if password == "" {
		password = values["password"]
	}
	if username == "" || password == "" {
		return "", "", fmt.Errorf("utilizador e password são obrigatórios")
	}
	return username, password, nil
}

func collectMFACode(method string) (string, error) {
	message := "Introduza o código do Google Authenticator."
	if method == "sms" {
		message = "Introduza o código recebido por SMS."
	}
	values, err := browserForm("Autenticação multifator ZTNA", message, []uiField{
		{Name: "code", Label: "Código MFA", Type: "text"},
	})
	if err != nil {
		return "", err
	}
	code := strings.TrimSpace(values["code"])
	if code == "" {
		return "", fmt.Errorf("o código MFA é obrigatório")
	}
	return code, nil
}

func collectPasswordChange() (string, string, string, error) {
	values, err := browserForm("Alterar password ZTNA", "A sessão já está autenticada. Defina a nova password.", []uiField{
		{Name: "current", Label: "Password atual", Type: "password"},
		{Name: "next", Label: "Nova password", Type: "password"},
		{Name: "confirmation", Label: "Confirmar nova password", Type: "password"},
	})
	if err != nil {
		return "", "", "", err
	}
	return values["current"], values["next"], values["confirmation"], nil
}

func browserForm(title, description string, fields []uiField) (map[string]string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()

	result := make(chan map[string]string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				http.Error(w, "Não foi possível ler o formulário.", http.StatusBadRequest)
				return
			}
			values := make(map[string]string, len(fields))
			for _, field := range fields {
				values[field.Name] = r.FormValue(field.Name)
			}
			fmt.Fprint(w, "<html><body style='font-family:Segoe UI;background:#101827;color:#fff;padding:40px'><h2>Dados recebidos</h2><p>Pode fechar esta janela.</p></body></html>")
			result <- values
			return
		}
		fmt.Fprintf(w, "<!doctype html><html><head><meta charset='utf-8'><title>%s</title></head><body style='font-family:Segoe UI;background:#101827;color:#fff;padding:40px'><div style='max-width:520px;margin:auto;background:#182338;padding:28px;border-radius:12px'><h2>%s</h2><p>%s</p><form method='post'>", html.EscapeString(title), html.EscapeString(title), html.EscapeString(description))
		for _, field := range fields {
			fmt.Fprintf(w, "<label style='display:block;margin-top:16px'>%s</label><input name='%s' type='%s' autocomplete='off' required style='box-sizing:border-box;width:100%%;padding:10px;margin-top:6px;border-radius:6px;border:1px solid #53627a;background:#0f1726;color:white'>", html.EscapeString(field.Label), html.EscapeString(field.Name), html.EscapeString(field.Type))
		}
		fmt.Fprint(w, "<button type='submit' style='margin-top:24px;padding:10px 18px;border:0;border-radius:6px;background:#3b82f6;color:white;cursor:pointer'>Continuar</button></form></div></body></html>")
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	url := "http://" + listener.Addr().String()
	if err := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start(); err != nil {
		_ = server.Close()
		return nil, err
	}
	select {
	case values := <-result:
		_ = server.Close()
		return values, nil
	case <-time.After(10 * time.Minute):
		_ = server.Close()
		return nil, fmt.Errorf("a interface ZTNA expirou após 10 minutos")
	}
}
