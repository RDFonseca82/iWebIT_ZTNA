//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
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

func configuredUsername() string {
	if value := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_USERNAME")); value != "" {
		return value
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `SOFTWARE\iWebIT\ZTNA`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, _, err := key.GetStringValue("Username")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func saveConfiguredUsername(username string) {
	username = strings.TrimSpace(username)
	if username == "" {
		return
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `SOFTWARE\iWebIT\ZTNA`, registry.SET_VALUE)
	if err == nil {
		_ = key.SetStringValue("Username", username)
		_ = key.Close()
	}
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
	username := configuredUsername()
	password := os.Getenv("IWEBIT_ZTNA_PASSWORD")
	fields := make([]uiField, 0, 3)
	if idSync == "" {
		fields = append(fields, uiField{Name: "idsync", Label: "IdSync da empresa", Type: "text"})
	}
	if username == "" {
		fields = append(fields, uiField{Name: "username", Label: "Utilizador ZTNA", Type: "text", Value: username})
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
	saveConfiguredUsername(username)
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

// browserForm is retained as the internal call-site name for compatibility,
// but it deliberately renders a native Windows form.  No localhost server or
// web browser is used for IdSync, password or MFA collection.
func browserForm(title, description string, fields []uiField) (map[string]string, error) {
	directory, err := os.UserCacheDir()
	if err != nil {
		directory = os.TempDir()
	}
	directory = filepath.Join(directory, "iWebIT", "ZTNA")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	script, err := os.CreateTemp(directory, "native-form-*.ps1")
	if err != nil {
		return nil, err
	}
	scriptPath := script.Name()
	defer os.Remove(scriptPath)
	// Windows PowerShell 5.1 treats a script without a BOM as ANSI.  Emit a
	// UTF-8 BOM so all Portuguese labels retain their accents.
	if _, err := script.Write([]byte{0xef, 0xbb, 0xbf}); err != nil {
		_ = script.Close()
		return nil, err
	}
	if _, err := script.WriteString(nativeWindowsFormScript(title, description, fields)); err != nil {
		_ = script.Close()
		return nil, err
	}
	if err := script.Close(); err != nil {
		return nil, err
	}
	_ = os.Chmod(scriptPath, 0600)

	output, err := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-STA", "-WindowStyle", "Hidden", "-File", scriptPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("a janela ZTNA foi fechada ou não pôde ser aberta: %s", strings.TrimSpace(string(output)))
	}
	values := make(map[string]string, len(fields))
	if err := json.Unmarshal(output, &values); err != nil {
		return nil, fmt.Errorf("a janela ZTNA devolveu uma resposta inválida: %w", err)
	}
	return values, nil
}

func showNativeNotice(title, message string) {
	showNativeMessage(title, message, "Information")
}

func showNativeError(title, message string) {
	showNativeMessage(title, message, "Error")
}

func showNativeMessage(title, message, icon string) {
	quote := func(value string) string { return strings.ReplaceAll(value, "'", "''") }
	script := fmt.Sprintf("Add-Type -AssemblyName System.Windows.Forms\n[System.Windows.Forms.MessageBox]::Show('%s', '%s', [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::%s) | Out-Null\n", quote(message), quote(title), icon)
	_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-STA", "-WindowStyle", "Hidden", "-Command", script).Run()
}

func nativeWindowsFormScript(title, description string, fields []uiField) string {
	quote := func(value string) string { return strings.ReplaceAll(value, "'", "''") }
	var script strings.Builder
	script.WriteString("Add-Type -AssemblyName System.Windows.Forms\nAdd-Type -AssemblyName System.Drawing\n$ErrorActionPreference = 'Stop'\n")
	fmt.Fprintf(&script, "$form = New-Object System.Windows.Forms.Form\n$form.Text = '%s'\n$form.StartPosition = 'CenterScreen'\n$form.FormBorderStyle = 'FixedDialog'\n$form.MaximizeBox = $false\n$form.MinimizeBox = $false\n$form.BackColor = [System.Drawing.Color]::FromArgb(23, 35, 57)\n$form.ForeColor = [System.Drawing.Color]::White\n$form.ClientSize = New-Object System.Drawing.Size(500, %d)\n", quote(title), 175+len(fields)*58)
	fmt.Fprintf(&script, "$heading = New-Object System.Windows.Forms.Label\n$heading.Text = '%s'\n$heading.ForeColor = [System.Drawing.Color]::FromArgb(96, 165, 250)\n$heading.Font = New-Object System.Drawing.Font('Segoe UI', 14, [System.Drawing.FontStyle]::Bold)\n$heading.AutoSize = $true\n$heading.Location = New-Object System.Drawing.Point(22, 18)\n$form.Controls.Add($heading)\n", quote(title))
	fmt.Fprintf(&script, "$description = New-Object System.Windows.Forms.Label\n$description.Text = '%s'\n$description.ForeColor = [System.Drawing.Color]::FromArgb(218, 228, 242)\n$description.Font = New-Object System.Drawing.Font('Segoe UI', 9)\n$description.Location = New-Object System.Drawing.Point(24, 55)\n$description.Size = New-Object System.Drawing.Size(452, 42)\n$form.Controls.Add($description)\n$inputs = @{}\n", quote(description))
	for index, field := range fields {
		y := 108 + index*58
		fmt.Fprintf(&script, "$label%d = New-Object System.Windows.Forms.Label\n$label%d.Text = '%s'\n$label%d.ForeColor = [System.Drawing.Color]::FromArgb(218, 228, 242)\n$label%d.Location = New-Object System.Drawing.Point(24, %d)\n$label%d.AutoSize = $true\n$form.Controls.Add($label%d)\n", index, index, quote(field.Label), index, index, y, index, index)
		fmt.Fprintf(&script, "$input%d = New-Object System.Windows.Forms.TextBox\n$input%d.Location = New-Object System.Drawing.Point(24, %d)\n$input%d.Size = New-Object System.Drawing.Size(452, 26)\n$input%d.BackColor = [System.Drawing.Color]::FromArgb(15, 23, 42)\n$input%d.ForeColor = [System.Drawing.Color]::White\n$input%d.BorderStyle = 'FixedSingle'\n$input%d.Font = New-Object System.Drawing.Font('Segoe UI', 10)\n", index, index, y+20, index, index, index, index, index)
		if field.Value != "" {
			fmt.Fprintf(&script, "$input%d.Text = '%s'\n", index, quote(field.Value))
		}
		if field.Type == "password" {
			fmt.Fprintf(&script, "$input%d.UseSystemPasswordChar = $true\n", index)
		}
		fmt.Fprintf(&script, "$form.Controls.Add($input%d)\n$inputs['%s'] = $input%d\n", index, quote(field.Name), index)
	}
	buttonY := 120 + len(fields)*58
	fmt.Fprintf(&script, "$continue = New-Object System.Windows.Forms.Button\n$continue.Text = 'Continuar'\n$continue.Location = New-Object System.Drawing.Point(280, %d)\n$continue.Size = New-Object System.Drawing.Size(94, 30)\n$continue.FlatStyle = 'Flat'\n$continue.FlatAppearance.BorderSize = 0\n$continue.BackColor = [System.Drawing.Color]::FromArgb(37, 99, 235)\n$continue.ForeColor = [System.Drawing.Color]::White\n$continue.Add_Click({\n", buttonY)
	for _, field := range fields {
		fmt.Fprintf(&script, "  if ([string]::IsNullOrWhiteSpace($inputs['%s'].Text)) { [System.Windows.Forms.MessageBox]::Show('Preencha todos os campos obrigatórios.', 'iWebIT ZTNA'); return }\n", quote(field.Name))
	}
	script.WriteString("  $result = [ordered]@{}\n")
	for _, field := range fields {
		fmt.Fprintf(&script, "  $result['%s'] = [string]$inputs['%s'].Text\n", quote(field.Name), quote(field.Name))
	}
	script.WriteString("  [Console]::Out.WriteLine(($result | ConvertTo-Json -Compress))\n  $form.Tag = 'submitted'\n  $form.Close()\n})\n$form.AcceptButton = $continue\n$form.Controls.Add($continue)\n")
	fmt.Fprintf(&script, "$cancel = New-Object System.Windows.Forms.Button\n$cancel.Text = 'Cancelar'\n$cancel.Location = New-Object System.Drawing.Point(382, %d)\n$cancel.Size = New-Object System.Drawing.Size(94, 30)\n$cancel.FlatStyle = 'Flat'\n$cancel.FlatAppearance.BorderColor = [System.Drawing.Color]::FromArgb(100, 116, 139)\n$cancel.BackColor = [System.Drawing.Color]::FromArgb(51, 65, 85)\n$cancel.ForeColor = [System.Drawing.Color]::White\n$cancel.Add_Click({ $form.Close() })\n$form.CancelButton = $cancel\n$form.Controls.Add($cancel)\n$null = $form.ShowDialog()\nif ($form.Tag -ne 'submitted') { exit 2 }\n", buttonY)
	return script.String()
}

// showConnectionDashboard makes a successful MFA session understandable to
// the user: every permitted application has its local loopback endpoint and a
// clear action. Closing this window never closes the authenticated tunnels.
func showConnectionDashboard(gatewayName string, endpoints []tunnel.Endpoint) {
	data, err := json.Marshal(endpoints)
	if err != nil {
		return
	}
	quote := func(value string) string { return strings.ReplaceAll(value, "'", "''") }
	directory, err := os.UserCacheDir()
	if err != nil {
		directory = os.TempDir()
	}
	directory = filepath.Join(directory, "iWebIT", "ZTNA")
	if os.MkdirAll(directory, 0700) != nil {
		return
	}
	script, err := os.CreateTemp(directory, "connection-dashboard-*.ps1")
	if err != nil {
		return
	}
	scriptPath := script.Name()
	defer os.Remove(scriptPath)
	if _, err := script.Write([]byte{0xef, 0xbb, 0xbf}); err != nil {
		_ = script.Close()
		return
	}
	if _, err := script.WriteString(nativeDashboardScript(gatewayName, quote(string(data)))); err != nil {
		_ = script.Close()
		return
	}
	if script.Close() != nil {
		return
	}
	_ = os.Chmod(scriptPath, 0600)
	_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-STA", "-WindowStyle", "Hidden", "-File", scriptPath).Run()
}

func nativeDashboardScript(gatewayName, endpointsJSON string) string {
	gatewayName = strings.ReplaceAll(gatewayName, "'", "''")
	return fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$form = New-Object System.Windows.Forms.Form
$form.Text = 'iWebIT ZTNA — sessão segura'
$form.StartPosition = 'CenterScreen'
$form.ClientSize = New-Object System.Drawing.Size(720, 390)
$form.FormBorderStyle = 'FixedDialog'
$form.MaximizeBox = $false
$form.BackColor = [System.Drawing.Color]::FromArgb(23, 35, 57)
$form.ForeColor = [System.Drawing.Color]::White
$heading = New-Object System.Windows.Forms.Label
$heading.Text = 'Túnel ZTNA estabelecido'
$heading.ForeColor = [System.Drawing.Color]::FromArgb(96, 165, 250)
$heading.Font = New-Object System.Drawing.Font('Segoe UI', 15, [System.Drawing.FontStyle]::Bold)
$heading.AutoSize = $true
$heading.Location = New-Object System.Drawing.Point(22, 18)
$form.Controls.Add($heading)
$status = New-Object System.Windows.Forms.Label
$status.Text = 'Gateway: %s  |  MFA validado  |  Todas as ligações ficam apenas neste computador.'
$status.ForeColor = [System.Drawing.Color]::FromArgb(218, 228, 242)
$status.Location = New-Object System.Drawing.Point(24, 55)
$status.Size = New-Object System.Drawing.Size(670, 34)
$form.Controls.Add($status)
$list = New-Object System.Windows.Forms.ListView
$list.Location = New-Object System.Drawing.Point(24, 100)
$list.Size = New-Object System.Drawing.Size(670, 205)
$list.View = [System.Windows.Forms.View]::Details
$list.FullRowSelect = $true
$list.GridLines = $true
$list.BackColor = [System.Drawing.Color]::FromArgb(15, 23, 42)
$list.ForeColor = [System.Drawing.Color]::White
[void]$list.Columns.Add('Aplicação', 250)
[void]$list.Columns.Add('Protocolo', 100)
[void]$list.Columns.Add('Endereço local', 300)
$apps = ConvertFrom-Json -InputObject '%s'
foreach ($app in $apps) {
  $item = New-Object System.Windows.Forms.ListViewItem([string]$app.Name)
  [void]$item.SubItems.Add([string]$app.Protocol)
  [void]$item.SubItems.Add([string]$app.Address)
  $item.Tag = $app
  [void]$list.Items.Add($item)
}
$form.Controls.Add($list)
$help = New-Object System.Windows.Forms.Label
$help.Text = 'HTTP/HTTPS: selecione e clique Abrir aplicação. TCP/RDP: o endereço é copiado; use-o no respetivo cliente (por exemplo: mstsc /v:127.0.0.1:porta).'
$help.ForeColor = [System.Drawing.Color]::FromArgb(218, 228, 242)
$help.Location = New-Object System.Drawing.Point(24, 314)
$help.Size = New-Object System.Drawing.Size(670, 36)
$form.Controls.Add($help)
$open = New-Object System.Windows.Forms.Button
$open.Text = 'Abrir aplicação'
$open.Location = New-Object System.Drawing.Point(420, 352)
$open.Size = New-Object System.Drawing.Size(130, 28)
$open.FlatStyle = 'Flat'
$open.FlatAppearance.BorderSize = 0
$open.BackColor = [System.Drawing.Color]::FromArgb(37, 99, 235)
$open.ForeColor = [System.Drawing.Color]::White
$open.Add_Click({
  if ($list.SelectedItems.Count -ne 1) { [System.Windows.Forms.MessageBox]::Show('Selecione uma aplicação.', 'iWebIT ZTNA'); return }
  $app = $list.SelectedItems[0].Tag
  if ($app.Protocol -eq 'http' -or $app.Protocol -eq 'https') { Start-Process ($app.Protocol + '://' + $app.Address); return }
  if ([int]$app.TargetPort -eq 3389) { Start-Process 'mstsc.exe' -ArgumentList ('/v:' + $app.Address); return }
  [System.Windows.Forms.Clipboard]::SetText([string]$app.Address)
  [System.Windows.Forms.MessageBox]::Show('Endereço copiado: ' + $app.Address + [Environment]::NewLine + 'Abra o cliente adequado. Para RDP execute: mstsc /v:' + $app.Address, 'iWebIT ZTNA')
})
$form.Controls.Add($open)
$close = New-Object System.Windows.Forms.Button
$close.Text = 'Fechar janela'
$close.Location = New-Object System.Drawing.Point(560, 352)
$close.Size = New-Object System.Drawing.Size(134, 28)
$close.FlatStyle = 'Flat'
$close.FlatAppearance.BorderColor = [System.Drawing.Color]::FromArgb(100, 116, 139)
$close.BackColor = [System.Drawing.Color]::FromArgb(51, 65, 85)
$close.ForeColor = [System.Drawing.Color]::White
$close.Add_Click({ $form.Close() })
$form.Controls.Add($close)
$null = $form.ShowDialog()
`, gatewayName, endpointsJSON)
}
