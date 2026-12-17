//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tray"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const coinitApartmentThreaded = 0x2

var reusableCompanyWindow webview2.WebView
var reusableCompanyList []bootstrap.CompanyRegistration
var companySwitchHandler func(int) (string, *controlplane.UserClient, error)

func setCompanySwitchHandler(handler func(int) (string, *controlplane.UserClient, error)) {
	companySwitchHandler = handler
}

var (
	webViewOle32          = windows.NewLazySystemDLL("ole32.dll")
	webViewCoInitializeEx = webViewOle32.NewProc("CoInitializeEx")
	webViewCoUninitialize = webViewOle32.NewProc("CoUninitialize")
	webViewUser32         = windows.NewLazySystemDLL("user32.dll")
	webViewLoadImageW     = webViewUser32.NewProc("LoadImageW")
	webViewSendMessageW   = webViewUser32.NewProc("SendMessageW")
	webViewPostMessageW   = webViewUser32.NewProc("PostMessageW")
)

const wmClose = 0x0010

// closeWebWindowAsync posts WM_CLOSE to the native top-level window. It is
// deliberately independent from WebView2.Dispatch: bound JavaScript callbacks
// run on the WebView2 STA and queuing another COM callback from there can leave
// the window in a permanent “Não responde” state.
func closeWebWindowAsync(window webview2.WebView) {
	if window == nil {
		return
	}
	go func() {
		hwnd := uintptr(window.Window())
		if hwnd != 0 {
			_, _, _ = webViewPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
	}()
}

func initializeWebViewCOM() (func(), error) {
	hr, _, _ := webViewCoInitializeEx.Call(0, coinitApartmentThreaded)
	// S_OK (0) and S_FALSE (1) both mean this thread is initialized for COM.
	if hr != 0 && hr != 1 {
		return nil, fmt.Errorf("CoInitializeEx falhou (HRESULT 0x%x)", hr)
	}
	return func() { _, _, _ = webViewCoUninitialize.Call() }, nil
}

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
		if root == registry.CURRENT_USER {
			if reset, _, resetErr := key.GetIntegerValue("RequireIdSync"); resetErr == nil && reset == 1 {
				_ = key.Close()
				return ""
			}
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
	_ = key.DeleteValue("RequireIdSync")
	_ = os.Setenv("IWEBIT_ZTNA_ID_SYNC", idSync)
	return idSync, nil
}

// prepareCompanyReconfiguration deliberately removes only the current user's
// configuration. It never modifies another Windows user's ZTNA enrollment.
func prepareCompanyReconfiguration() error {
	if err := bootstrap.ClearLocalState(); err != nil {
		return err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `SOFTWARE\iWebIT\ZTNA`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("não foi possível preparar a nova empresa: %w", err)
	}
	defer key.Close()
	if err := key.SetDWordValue("RequireIdSync", 1); err != nil {
		return fmt.Errorf("não foi possível preparar a nova empresa: %w", err)
	}
	_ = os.Unsetenv("IWEBIT_ZTNA_ID_SYNC")
	return nil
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
	} else if strings.EqualFold(method, "email") || strings.EqualFold(method, "mail") {
		message = "Introduza o código enviado para o seu endereço de e-mail."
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

type companySelectionItem struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	IdSync      string `json:"id_sync"`
	GatewayName string `json:"gateway_name"`
	Status      string `json:"status"`
}

func displayCompanyName(company bootstrap.CompanyRegistration) string {
	name := strings.TrimSpace(company.CompanyName)
	legacy := "Empresa " + strings.TrimSpace(company.IdSync)
	if strings.EqualFold(name, legacy) {
		name = ""
	}
	if name == "" {
		name = strings.TrimSpace(company.GatewayName)
	}
	if name == "" {
		name = "Empresa registada"
	}
	return name
}

func companySelectionItems(companies []bootstrap.CompanyRegistration) []companySelectionItem {
	items := make([]companySelectionItem, 0, len(companies))
	for index, company := range companies {
		name := displayCompanyName(company)
		items = append(items, companySelectionItem{
			Index: index, Name: name, IdSync: company.IdSync,
			GatewayName: company.GatewayName, Status: company.Status,
		})
	}
	return items
}

func selectCompany(ctx context.Context, baseURL string, companies []bootstrap.CompanyRegistration, agentVersion string) (int, string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	comCleanup, comErr := initializeWebViewCOM()
	if comErr != nil {
		return -1, "", comErr
	}
	defer comCleanup()
	type choice struct {
		index  int
		idSync string
		err    error
	}
	window := newWebWindow("iWebIT ZTNA — escolher empresa", 760, 680)
	if window == nil {
		return -1, "", errors.New("WebView2 não está disponível")
	}
	var companiesMu sync.RWMutex
	currentCompanies := append([]bootstrap.CompanyRegistration(nil), companies...)
	buildItems := func() []companySelectionItem {
		companiesMu.RLock()
		defer companiesMu.RUnlock()
		return companySelectionItems(currentCompanies)
	}
	completed := make(chan choice, 1)
	var once sync.Once
	var registering atomic.Bool
	var windowClosed atomic.Bool
	refreshStop := make(chan struct{})
	defer func() {
		windowClosed.Store(true)
		close(refreshStop)
	}()
	finish := func(value choice) {
		once.Do(func() {
			completed <- value
			go func() {
				time.Sleep(80 * time.Millisecond)
				window.Dispatch(func() { window.Terminate() })
			}()
		})
	}
	if err := window.Bind("chooseCompany", func(index int) (bool, error) {
		companiesMu.RLock()
		valid := index >= 0 && index < len(currentCompanies) && currentCompanies[index].LoginAvailable
		companiesMu.RUnlock()
		if !valid {
			return false, errors.New("esta empresa ainda não tem uma gateway ativa")
		}
		go finish(choice{index: index})
		return true, nil
	}); err != nil {
		return -1, "", err
	}
	if err := window.Bind("registerCompany", func(idSync string) (bool, error) {
		idSync = strings.TrimSpace(idSync)
		if idSync == "" {
			return false, errors.New("introduza o IdSync da empresa")
		}
		if !registering.CompareAndSwap(false, true) {
			return false, errors.New("já existe um registo em curso")
		}
		go func() {
			company, err := registerCompanyEnrollment(ctx, baseURL, idSync, agentVersion)
			if err == nil {
				var upsertErr error
				companiesMu.Lock()
				currentCompanies, upsertErr = bootstrap.UpsertCompany(company)
				companiesMu.Unlock()
				if upsertErr != nil {
					err = upsertErr
				}
			}
			if windowClosed.Load() {
				return
			}
			registering.Store(false)
			if err != nil {
				window.Dispatch(func() {
					window.Eval("document.getElementById('hint').textContent=" + jsQuote("Não foi possível registar: "+err.Error()))
				})
				return
			}
			page := companySelectionHTML(buildItems())
			window.Dispatch(func() {
				if !windowClosed.Load() {
					window.SetHtml(page)
				}
			})
		}()
		return true, nil
	}); err != nil {
		return -1, "", err
	}
	if err := window.Bind("cancelCompanySelection", func() error {
		// Do not complete the channel and then dispatch against the same window:
		// the caller would destroy the WebView2 handle before the queued
		// Terminate callback runs, leaving the selector stuck in "Não responde".
		// Close asynchronously and let window.Run return through its normal path.
		windowClosed.Store(true)
		closeWebWindowAsync(window)
		return nil
	}); err != nil {
		return -1, "", err
	}
	if err := bindAgentUpdateActions(window); err != nil {
		return -1, "", err
	}
	renderWebViewHTML(window, companySelectionHTML(buildItems()))
	// Refresh every 30 seconds while the administrator associates a newly
	// enrolled agent with a gateway. Network work stays off the WebView thread.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-refreshStop:
				return
			case <-ticker.C:
				if windowClosed.Load() {
					return
				}
				companiesMu.RLock()
				snapshot := append([]bootstrap.CompanyRegistration(nil), currentCompanies...)
				companiesMu.RUnlock()
				updated, _ := refreshRegisteredCompanies(ctx, baseURL, snapshot, agentVersion)
				companiesMu.Lock()
				currentCompanies = append([]bootstrap.CompanyRegistration(nil), updated...)
				companiesMu.Unlock()
				if windowClosed.Load() {
					return
				}
				page := companySelectionHTML(buildItems())
				window.Dispatch(func() {
					if !windowClosed.Load() {
						window.SetHtml(page)
					}
				})
			}
		}
	}()
	window.Run()
	select {
	case value := <-completed:
		if value.err != nil || (value.index < 0 && strings.TrimSpace(value.idSync) == "") {
			window.Destroy()
			return value.index, value.idSync, value.err
		}
		// A new IdSync registration does not continue directly to login. Close
		// this selector completely and let the tray reopen a fresh selector
		// after the administrator associates the gateway. Reusing the window
		// here can leave a destroyed WebView2 handle in the next tray action.
		if strings.TrimSpace(value.idSync) != "" {
			window.Destroy()
			return value.index, value.idSync, value.err
		}
		// The next authentication stage reuses this exact WebView2 instance.
		reusableCompanyWindow = window
		companiesMu.RLock()
		reusableCompanyList = append([]bootstrap.CompanyRegistration(nil), currentCompanies...)
		companiesMu.RUnlock()
		return value.index, value.idSync, value.err
	default:
		window.Destroy()
		return -1, "", errors.New("a janela de seleção de empresa foi fechada")
	}
}

func discardReusableCompanyWindow() {
	if reusableCompanyWindow != nil {
		reusableCompanyWindow.Destroy()
		reusableCompanyWindow = nil
	}
}

func bindAgentUpdateActions(window webview2.WebView) error {
	if err := window.Bind("checkAgentUpdate", func() agentUpdateStatus {
		return agentUpdateSnapshotValue()
	}); err != nil {
		return err
	}
	return window.Bind("updateAgent", func() (bool, error) {
		agentUpdateMu.RLock()
		installer := agentUpdateInstall
		agentUpdateMu.RUnlock()
		if installer == nil {
			return false, errors.New("a atualização do agente não está disponível nesta instalação")
		}
		currentUpdate := agentUpdateSnapshotValue()
		setAgentUpdateSnapshot(agentUpdateStatus{CurrentVersion: currentUpdate.CurrentVersion, LatestVersion: currentUpdate.LatestVersion, Available: true, Message: "A descarregar a atualização…"})
		go func() {
			updated, err := installer(context.Background())
			if err != nil {
				log.Printf("agent update failed: %v", err)
				current := agentUpdateSnapshotValue()
				current.Message = "Falha na atualização: " + err.Error()
				setAgentUpdateSnapshot(current)
				return
			}
			if updated {
				current := agentUpdateSnapshotValue()
				current.Message = "Atualização instalada. A reiniciar o agente…"
				setAgentUpdateSnapshot(current)
				// The updater has scheduled a safe replacement process. Exiting
				// here lets it finish without locking the installed executable.
				os.Exit(0)
			}
			current := agentUpdateSnapshotValue()
			current.Message = "O agente já está atualizado."
			current.Available = false
			setAgentUpdateSnapshot(current)
		}()
		return true, nil
	})
}

func companySelectionHTMLLegacy(items []companySelectionItem) string {
	payload, _ := json.Marshal(items)
	template := `<main class="app"><header><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><button class="secondary compact" onclick="cancelCompanySelection()">Fechar</button></header><section class="hero"><div class="status success"></div><div><span class="eyebrow">ACESSO MULTIEMPRESA</span><h1>Escolha a empresa</h1><p>Selecione uma empresa com gateway ativa. As restantes ficam protegidas até serem associadas no Portal.</p></div></section><div class="version" style="display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin:20px 0 4px;padding:12px 14px;border:1px solid rgba(160,190,230,.16);border-radius:10px;background:rgba(7,28,54,.42)"><span>Versão do agente: <strong id="agent-current"></strong></span><span id="agent-latest" style="color:#9fb6d5"></span><button id="agent-update" style="display:none;padding:7px 12px" onclick="updateAgentNow()">Atualizar</button></div><section><div class="section-title"><h2>Empresas disponíveis</h2><span id="hint"></span></div><div id="companies" class="cards"></div><div class="register" style="margin-top:36px;padding:24px 0 0;border-top:1px solid rgba(160,190,230,.16)"><h2>Registar novo agente</h2><p>Adicione outro IdSync a este computador. O administrador terá de associar o agente a uma gateway antes do login.</p><div class="register-row" style="display:flex;gap:12px;align-items:center"><input id="idsync" placeholder="IdSync da empresa"><button onclick="registerNew()">Registar Agente</button></div></div></section></main><script>const items=%s;const agentVersion=%q;document.getElementById('agent-current').textContent=agentVersion;const root=document.getElementById('companies');const hint=document.getElementById('hint');if(!items.length){hint.textContent='Nenhuma gateway ativa';root.innerHTML='<div class="card"><div class="card-body"><h3>Ainda não existem empresas disponíveis</h3><p>Registe um IdSync ou aguarde a associação de uma gateway pelo administrador.</p></div></div>'}else{items.forEach(item=>{const card=document.createElement('article');card.className='card';card.innerHTML='<div class="card-icon">◉</div><div class="card-body"><h3></h3><p></p></div><button>Entrar</button>';card.querySelector('h3').textContent=item.name;card.querySelector('p').textContent='Gateway: '+item.gateway_name;card.querySelector('button').onclick=()=>{card.querySelector('button').disabled=true;chooseCompany(item.index)};root.appendChild(card)})}async function loadAgentUpdate(){try{const info=await checkAgentUpdate();const latest=document.getElementById('agent-latest');const button=document.getElementById('agent-update');if(info.latest_version&&info.latest_version!==info.current_version){latest.textContent='Nova versão disponível: '+info.latest_version;button.style.display='inline-block'}else{latest.textContent=info.message||'Atualizado';}}catch(e){document.getElementById('agent-latest').textContent='Não foi possível verificar atualizações'}}function updateAgentNow(){const button=document.getElementById('agent-update');button.disabled=true;button.textContent='A atualizar…';updateAgent().catch(()=>{button.disabled=false;button.textContent='Tentar novamente'})}loadAgentUpdate();function registerNew(){const input=document.getElementById('idsync');const value=input.value.trim();if(!value){input.focus();return}registerCompany(value)}</script>`
	return webPage("iWebIT ZTNA", fmt.Sprintf(template, string(payload), agentVersionValue))
}

func jsQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func companySelectionHTML(items []companySelectionItem) string {
	payload, _ := json.Marshal(items)
	template := `<main class="app"><header><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><button class="secondary compact" onclick="cancelCompanySelection()">Fechar</button></header><section class="hero"><div class="status success"></div><div><span class="eyebrow">ACESSO MULTIEMPRESA</span><h1>Escolha a empresa</h1><p>Selecione uma empresa ativa. Os registos pendentes ficam nesta janela até o administrador associar uma gateway.</p></div></section><div class="version" style="display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin:20px 0 4px;padding:12px 14px;border:1px solid rgba(160,190,230,.16);border-radius:10px;background:rgba(7,28,54,.42)"><span>Versão do agente: <strong id="agent-current"></strong></span><span id="agent-latest" style="color:#9fb6d5"></span><button id="agent-update" style="display:none;padding:7px 12px" onclick="updateAgentNow()">Atualizar</button></div><section><div class="section-title"><h2>Empresas registadas</h2><span id="hint"></span></div><div id="companies" class="cards"></div><div class="register" style="margin-top:36px;padding:24px 0 0;border-top:1px solid rgba(160,190,230,.16)"><h2>Registar novo agente</h2><p>Adicione outro IdSync a este computador. A empresa fica pendente até ser associada a uma gateway.</p><div class="register-row" style="display:flex;gap:12px;align-items:center"><input id="idsync" placeholder="IdSync da empresa"><button onclick="registerNew()">Registar Agente</button></div></div></section></main><script>const items=%s;const agentVersion=%q;document.getElementById('agent-current').textContent=agentVersion;const root=document.getElementById('companies');const hint=document.getElementById('hint');function paint(list){root.innerHTML='';if(!list.length){hint.textContent='Nenhuma empresa registada';root.innerHTML='<div class="card"><div class="card-body"><h3>Registe um novo agente abaixo</h3><p>Depois da associação da gateway, a empresa ficará disponível para login.</p></div></div>';return}hint.textContent='';list.forEach(item=>{const ready=item.status==='active'&&item.gateway_name;const card=document.createElement('article');card.className='card';card.innerHTML='<div class="card-icon">'+(ready?'◉':'◌')+'</div><div class="card-body"><h3></h3><p></p></div><button></button>';card.querySelector('h3').textContent=item.name;card.querySelector('p').textContent=ready?'Gateway: '+item.gateway_name:'A aguardar atribuição da gateway · IdSync: '+item.id_sync;const button=card.querySelector('button');button.textContent=ready?'Entrar':'A aguardar gateway';button.disabled=!ready;if(ready){button.onclick=()=>{button.disabled=true;chooseCompany(item.index)}}root.appendChild(card)})}paint(items);async function loadAgentUpdate(){try{const info=await checkAgentUpdate();const latest=document.getElementById('agent-latest');const button=document.getElementById('agent-update');if(info.latest_version&&info.latest_version!==info.current_version){latest.textContent='Nova versão disponível: '+info.latest_version;button.style.display='inline-block'}else{latest.textContent=info.message||'Atualizado';}}catch(e){document.getElementById('agent-latest').textContent='Não foi possível verificar atualizações'}}function updateAgentNow(){const button=document.getElementById('agent-update');button.disabled=true;button.textContent='A atualizar…';updateAgent().catch(()=>{button.disabled=false;button.textContent='Tentar novamente'})}loadAgentUpdate();function registerNew(){const input=document.getElementById('idsync');const value=input.value.trim();if(!value){input.focus();return}registerCompany(value)}</script>`
	return webPage("iWebIT ZTNA", fmt.Sprintf(template, string(payload), agentVersionValue))
}

// browserForm renders iWebIT's own HTML/CSS interface inside a WebView2 native
// window. It does not start a web server or open the user's browser.

func runAuthConsole(ctx context.Context, client *controlplane.UserClient, idSync string, setup dashboardSetup, terminate sessionTermination) (controlplane.UserSession, error) {
	var empty controlplane.UserSession
	if strings.EqualFold(os.Getenv("IWEBIT_ZTNA_WEBVIEW_UI"), "false") {
		username, password, err := collectStartupCredentials(idSync)
		if err != nil {
			return empty, err
		}
		login, err := client.Login(ctx, username, password)
		if err != nil {
			return empty, err
		}
		if !login.MFARequired {
			return empty, errors.New("o Portal não exigiu MFA; o acesso por password isolada foi recusado")
		}
		if login.Method == "sms" {
			if err := client.RequestSMS(ctx, login.ChallengeToken); err != nil {
				return empty, err
			}
		}
		code, err := collectMFACode(login.Method)
		if err != nil {
			return empty, err
		}
		return client.VerifyMFA(ctx, login.ChallengeToken, strings.TrimSpace(code))
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	comCleanup, comErr := initializeWebViewCOM()
	if comErr != nil {
		return empty, comErr
	}
	defer comCleanup()
	window := reusableCompanyWindow
	reusableCompanyWindow = nil
	if window == nil {
		window = newWebWindow("iWebIT ZTNA — autenticação", 760, 620)
	}
	if window == nil {
		return empty, errors.New("WebView2 não está disponível. Defina IWEBIT_ZTNA_WEBVIEW_UI=false para usar o modo de compatibilidade.")
	}
	defer window.Destroy()
	type result struct {
		session controlplane.UserSession
		err     error
	}
	completed := make(chan result, 1)
	var completeOnce sync.Once
	var currentSession controlplane.UserSession
	var currentEndpoints []tunnel.Endpoint
	var dashboardGateway string
	complete := func(value result) {
		completeOnce.Do(func() {
			// Queue WM_QUIT after the WebView2 RPC callback returns. Calling
			// Terminate inline can deadlock the COM/UI loop and leave the window
			// in a permanent “Not Responding” state.
			completed <- value
			go func() {
				window.Dispatch(func() { window.Terminate() })
			}()
		})
	}
	setPage := func(stage, message string) {
		window.Dispatch(func() { window.SetHtml(authConsoleHTML(stage, message)) })
	}
	if err := window.Bind("openApplication", func(index int) (string, error) {
		if index < 0 || index >= len(currentEndpoints) {
			return "", fmt.Errorf("aplicação inválida")
		}
		endpoint := currentEndpoints[index]
		if endpoint.TargetPort == 3389 {
			if err := exec.Command("mstsc.exe", "/v:"+endpoint.Address).Start(); err != nil {
				return "", fmt.Errorf("não foi possível abrir o Cliente de Ligação ao Ambiente de Trabalho Remoto: %w", err)
			}
			return "Cliente RDP aberto para " + endpoint.Address, nil
		}
		if endpoint.Protocol == "http" || endpoint.Protocol == "https" {
			if err := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", endpoint.Protocol+"://"+endpoint.Address).Start(); err != nil {
				return "", fmt.Errorf("não foi possível abrir a aplicação: %w", err)
			}
			return "Aplicação aberta", nil
		}
		return "Utilize o endereço local " + endpoint.Address + " no cliente da aplicação.", nil
	}); err != nil {
		return empty, err
	}
	if err := window.Bind("closeWindow", func() error {
		complete(result{session: currentSession, err: func() error {
			if strings.TrimSpace(currentSession.Token) == "" {
				return errors.New("a janela ZTNA foi fechada")
			}
			return nil
		}()})
		return nil
	}); err != nil {
		return empty, err
	}
	if err := window.Bind("terminateSession", func() (bool, error) {
		// Keep the RPC callback completely non-blocking. WebView2 invokes bound
		// functions on its STA thread; touching COM/UI or waiting for logout
		// from this callback can deadlock the renderer and produce “Não responde”.
		go func() {
			time.Sleep(150 * time.Millisecond)
			currentSession = controlplane.UserSession{}
			currentEndpoints = nil
			dashboardGateway = ""
			setPage("login", "Sessão terminada. A preparar uma nova sessão segura…")
			if terminate != nil {
				go terminate()
			}
			go func() { _ = client.Logout(context.Background()) }()
		}()
		return true, nil
	}); err != nil {
		return empty, err
	}
	_ = window.Bind("cancelConsole", func() error {
		// Cancel is a navigation inside the same WebView, not a window close.
		// Dispatching after the RPC reply avoids blocking WebView2's STA thread.
		go func() {
			time.Sleep(60 * time.Millisecond)
			window.Dispatch(func() { window.SetHtml(companySelectionHTML(companySelectionItems(reusableCompanyList))) })
		}()
		return nil
	})
	_ = window.Bind("chooseCompany", func(index int) (bool, error) {
		if companySwitchHandler == nil {
			return false, errors.New("não foi possível trocar de empresa nesta sessão")
		}
		newIDSync, nextClient, err := companySwitchHandler(index)
		if err != nil {
			return false, err
		}
		idSync = newIDSync
		client = nextClient
		currentSession = controlplane.UserSession{}
		currentEndpoints = nil
		window.Dispatch(func() { window.SetHtml(authConsoleHTML("login", "")) })
		return true, nil
	})
	if err := bindAgentUpdateActions(window); err != nil {
		return empty, err
	}
	var challengeToken string
	var challengeMu sync.RWMutex
	// Re-registering the method updates the Go callback used by the WebView2 RPC
	// map while preserving the same native window.
	if err := window.Bind("submitMFA", func(code string) (bool, error) {
		code = strings.TrimSpace(code)
		if code == "" {
			return false, errors.New("introduza o código MFA")
		}
		challengeMu.RLock()
		token := challengeToken
		challengeMu.RUnlock()
		if token == "" {
			return false, errors.New("o desafio MFA expirou; reinicie a autenticação")
		}
		go func() {
			session, verifyErr := client.VerifyMFA(ctx, token, code)
			if verifyErr != nil {
				setPage("mfa", verifyErr.Error())
				return
			}
			if setup == nil {
				currentSession = session
				setPage("mfa", "Sessão autenticada. Pode fechar esta janela.")
				return
			}
			setPage("mfa", "Sessão validada. A preparar as aplicações autorizadas…")
			gateway, endpoints, setupErr := setup(session)
			if setupErr != nil {
				setPage("mfa", setupErr.Error())
				return
			}
			currentSession, dashboardGateway, currentEndpoints = session, gateway, endpoints
			window.Dispatch(func() { window.SetHtml(webDashboardHTML(dashboardGateway, mustEndpointJSON(currentEndpoints))) })
		}()
		return true, nil
	}); err != nil {
		return empty, err
	}
	if err := window.Bind("submitLogin", func(username, password string) (bool, error) {
		username, password = strings.TrimSpace(username), strings.TrimSpace(password)
		if username == "" || password == "" {
			return false, errors.New("introduza o utilizador e a password")
		}
		go func() {
			login, err := client.Login(ctx, username, password)
			if err != nil {
				setPage("login", err.Error())
				return
			}
			if !login.MFARequired {
				setPage("login", "O Portal não exigiu MFA; o acesso por password isolada foi recusado.")
				return
			}
			method := strings.ToLower(strings.TrimSpace(login.Method))
			if method == "sms" {
				if err := client.RequestSMS(ctx, login.ChallengeToken); err != nil {
					setPage("login", err.Error())
					return
				}
			} else if method == "email" || method == "mail" {
				if err := client.RequestEmail(ctx, login.ChallengeToken); err != nil && !strings.Contains(strings.ToLower(err.Error()), "404") {
					setPage("login", err.Error())
					return
				}
			}
			challengeMu.Lock()
			challengeToken = login.ChallengeToken
			challengeMu.Unlock()
			setPage("mfa", "")
		}()
		return true, nil
	}); err != nil {
		return empty, err
	}
	renderWebViewHTML(window, authConsoleHTML("login", ""))
	window.Run()
	select {
	case value := <-completed:
		return value.session, value.err
	default:
		if strings.TrimSpace(currentSession.Token) != "" {
			return currentSession, nil
		}
		return empty, errors.New("a janela ZTNA foi fechada")
	}
}

func mustEndpointJSON(endpoints []tunnel.Endpoint) string {
	payload, err := json.Marshal(endpoints)
	if err != nil {
		return "[]"
	}
	return string(payload)
}

func authConsoleHTML(stage, message string) string {
	loginVisible := stage == "login"
	title, description := "Iniciar sessão segura", "A autenticação e o MFA são tratados nesta mesma consola iWebIT ZTNA."
	if !loginVisible {
		title, description = "Confirmar MFA", "Introduza o código MFA para concluir a sessão segura. Não feche esta janela."
	}
	errorHTML := ""
	if strings.TrimSpace(message) != "" {
		errorHTML = `<div class="error">` + html.EscapeString(message) + `</div>`
	}
	if loginVisible {
		return webPage("iWebIT ZTNA", fmt.Sprintf(`<main class="dialog"><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><div class="steps"><span class="active">1 Credenciais</span><span>2 MFA</span><span>3 Aplicações</span></div><h1>%s</h1><p>%s</p><form id="form"><label>Utilizador ZTNA</label><input id="username" autocomplete="username" required><label>Password</label><input id="password" type="password" autocomplete="current-password" required>%s<div id="busy" class="busy"></div><div class="actions"><button type="button" class="secondary" onclick="cancelConsole()">Cancelar</button><button id="submit" type="submit">Continuar</button></div></form></main><script>document.getElementById('form').addEventListener('submit',async e=>{e.preventDefault();const b=document.getElementById('submit');b.disabled=true;b.textContent='A validar…';document.getElementById('busy').textContent='A contactar o Portal…';try{await submitLogin(document.getElementById('username').value,document.getElementById('password').value)}catch(error){b.disabled=false;b.textContent='Continuar';document.getElementById('busy').textContent=error.message||'Verifique os dados.'}});</script>`, title, description, errorHTML))
	}
	return webPage("iWebIT ZTNA", fmt.Sprintf(`<main class="dialog"><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><div class="steps"><span class="done">1 Credenciais</span><span class="active">2 MFA</span><span>3 Aplicações</span></div><h1>%s</h1><p>%s</p><form id="form"><label>Código MFA</label><input id="code" inputmode="numeric" autocomplete="one-time-code" autofocus required>%s<div id="busy" class="busy"></div><div class="actions"><button type="button" class="secondary" onclick="cancelConsole()">Cancelar</button><button id="submit" type="submit">Confirmar MFA</button></div></form></main><script>document.getElementById('form').addEventListener('submit',async e=>{e.preventDefault();const b=document.getElementById('submit');b.disabled=true;b.textContent='A validar…';document.getElementById('busy').textContent='A confirmar a sessão…';try{await submitMFA(document.getElementById('code').value)}catch(error){b.disabled=false;b.textContent='Confirmar MFA';document.getElementById('busy').textContent=error.message||'Código inválido.'}});</script>`, title, description, errorHTML))
}

func browserForm(title, description string, fields []uiField) (map[string]string, error) {
	// Use the branded WebView2 console by default. The native PowerShell dialog
	// remains an explicit fallback for machines without a working WebView2 runtime.
	if strings.EqualFold(os.Getenv("IWEBIT_ZTNA_WEBVIEW_UI"), "false") {
		return legacyBrowserForm(title, description, fields)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	comCleanup, comErr := initializeWebViewCOM()
	if comErr != nil {
		return nil, comErr
	}
	defer comCleanup()

	type result struct {
		values map[string]string
		err    error
	}

	window := newWebWindow(title, 560, 460)
	if window == nil {
		return legacyBrowserForm(title, description, fields)
	}
	defer window.Destroy()

	completed := make(chan result, 1)
	var completeOnce sync.Once
	complete := func(output result) {
		completeOnce.Do(func() {
			// Terminate directly from the callback so the native message loop
			// cannot remain blocked waiting for a queued Dispatch message.
			window.Terminate()
			completed <- output
		})
	}
	if err := window.Bind("submitForm", func(values map[string]string) (bool, error) {
		for _, field := range fields {
			if strings.TrimSpace(values[field.Name]) == "" {
				return false, fmt.Errorf("preencha o campo %s", field.Label)
			}
		}
		complete(result{values: values})
		return true, nil
	}); err != nil {
		return nil, err
	}
	if err := window.Bind("cancelForm", func() error {
		complete(result{err: fmt.Errorf("a janela ZTNA foi fechada")})
		return nil
	}); err != nil {
		return nil, err
	}
	renderWebViewHTML(window, webFormHTML(title, description, fields))
	window.Run()

	select {
	case output := <-completed:
		return output.values, output.err
	case <-time.After(2 * time.Second):
		return nil, fmt.Errorf("a janela ZTNA foi fechada")
	}
}

func setWebViewIcon(window webview2.WebView) {
	if window == nil {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	iconPath := filepath.Join(filepath.Dir(executable), "iwebit-ztna.ico")
	if _, err := os.Stat(iconPath); err != nil {
		return
	}
	path, err := windows.UTF16PtrFromString(iconPath)
	if err != nil {
		return
	}
	const (
		imageIcon       = 1
		loadFromFile    = 0x10
		loadDefaultSize = 0x40
		wmSetIcon       = 0x0080
		iconSmall       = 0
		iconBig         = 1
	)
	icon, _, _ := webViewLoadImageW.Call(0, uintptr(unsafe.Pointer(path)), imageIcon, 32, 32, loadFromFile|loadDefaultSize)
	if icon == 0 {
		return
	}
	hwnd := uintptr(window.Window())
	_, _, _ = webViewSendMessageW.Call(hwnd, wmSetIcon, iconBig, icon)
	_, _, _ = webViewSendMessageW.Call(hwnd, wmSetIcon, iconSmall, icon)
}

func newWebWindow(title string, width, height int) (window webview2.WebView) {
	// WebView2 can panic during COM/runtime initialisation when the runtime is
	// unavailable or corrupted. Never let that terminate the authenticated
	// agent: callers already have a native UI fallback for this case.
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("WebView2 initialization failed; using native UI fallback: %v", recovered)
			window = nil
		}
	}()
	// Some Windows GPU drivers render the WebView2 child surface completely
	// black while the native window itself is healthy. Prefer the reliable
	// software compositor unless the deployment already supplied its own
	// WebView2 arguments.
	if strings.TrimSpace(os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")) == "" {
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--disable-gpu")
	}
	// Each native surface gets its own profile. A closing MFA window must never
	// lock the dashboard profile and leave the next WebView2 surface blank.
	root := strings.TrimSpace(os.Getenv("ProgramData"))
	if root == "" {
		root = os.TempDir()
	}
	slug := strings.NewReplacer("\\", "_", "/", "_", ":", "_", " ", "_").Replace(strings.ToLower(title))
	// Bump the profile namespace so corrupted profiles from older builds can
	// never keep the new console on a black page. Old profiles are left intact
	// and can be removed later by the normal Windows cleanup process.
	dataPath := filepath.Join(root, "iWebIT", "ZTNA", "WebView2", "v2", slug)
	if err := os.MkdirAll(dataPath, 0755); err != nil {
		fallbackRoot := filepath.Join(os.TempDir(), "iWebIT", "ZTNA", "WebView2", "v2")
		dataPath = filepath.Join(fallbackRoot, slug)
		if fallbackErr := os.MkdirAll(dataPath, 0700); fallbackErr != nil {
			log.Printf("WebView2 profile directory unavailable: %v", fallbackErr)
			dataPath = ""
		}
	}
	window = webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title:  title,
			Width:  uint(width),
			Height: uint(height),
			Center: true,
		},
	})
	setWebViewIcon(window)
	return window
}

// renderWebViewHTML paints immediately and once through the WebView2 message
// queue. Some runtimes finish creating the Chromium surface only when Run
// starts; the queued paint prevents an otherwise black native window.
func renderWebViewHTML(window webview2.WebView, html string) {
	if window == nil {
		return
	}
	// Paint a tiny data document first. It gives the user immediate feedback
	// even on WebView2 runtimes that delay NavigateToString until their first
	// navigation event.
	window.Navigate("data:text/html,<html><body style='margin:0;background:%23071932;color:white;font:16px Segoe UI;padding:28px'>A carregar iWebIT ZTNA...</body></html>")
	window.SetHtml(html)
	window.Dispatch(func() { window.SetHtml(html) })
	log.Printf("WebView2 HTML queued (%d bytes)", len(html))
}

func webFormHTML(title, description string, fields []uiField) string {
	var inputs strings.Builder
	for _, field := range fields {
		inputType := "text"
		if field.Type == "password" {
			inputType = "password"
		}
		fmt.Fprintf(&inputs, `<label for="%s">%s</label><input id="%s" type="%s" value="%s" autocomplete="%s" required>`,
			html.EscapeString(field.Name), html.EscapeString(field.Label), html.EscapeString(field.Name), inputType,
			html.EscapeString(field.Value), map[bool]string{true: "current-password", false: "username"}[field.Type == "password"])
	}
	fieldNames, _ := json.Marshal(func() []string {
		values := make([]string, 0, len(fields))
		for _, field := range fields {
			values = append(values, field.Name)
		}
		return values
	}())
	return webPage(title, fmt.Sprintf(`<main class="dialog"><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><h1>%s</h1><p>%s</p><form id="form">%s<div id="error" class="error"></div><div class="actions"><button type="button" class="secondary" onclick="cancelForm()">Cancelar</button><button type="submit">Continuar</button></div></form></main><script>const fields=%s;document.getElementById('form').addEventListener('submit',async e=>{e.preventDefault();const values={};for(const name of fields){values[name]=document.getElementById(name).value}try{await submitForm(values)}catch(error){document.getElementById('error').textContent=error.message||'Verifique os dados e tente novamente.'}});</script>`, html.EscapeString(title), html.EscapeString(description), inputs.String(), fieldNames))
}

func showWebMessage(title, message, icon string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	comCleanup, comErr := initializeWebViewCOM()
	if comErr != nil {
		log.Printf("WebView2 message COM initialization failed: %v", comErr)
		return
	}
	defer comCleanup()
	window := newWebWindow(title, 520, 310)
	if window == nil {
		return
	}
	defer window.Destroy()
	_ = window.Bind("closeWindow", func() error {
		go func() { window.Dispatch(func() { window.Terminate() }) }()
		return nil
	})
	severity := "notice"
	if strings.EqualFold(icon, "Error") {
		severity = "danger"
	}
	renderWebViewHTML(window, webPage(title, fmt.Sprintf(`<main class="dialog"><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><div class="status %s"></div><h1>%s</h1><p>%s</p><div class="actions"><button onclick="closeWindow()">Compreendi</button></div></main>`, severity, html.EscapeString(title), html.EscapeString(message))))
	window.Run()
}

// showConnectionDashboard is the visible proof of a working session. It is
// opened only after StartClient has tested the route through relay, gateway and
// private target. TCP port 3389 is opened directly in the RDP client.
func showConnectionDashboard(gatewayName string, endpoints []tunnel.Endpoint, terminate sessionTermination) {
	// go-webview2 owns COM and a Win32 message loop. Use a dedicated locked
	// Windows thread for the dashboard so it is independent of the MFA window.
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		comCleanup, err := initializeWebViewCOM()
		if err != nil {
			log.Printf("ZTNA dashboard: COM initialization failed: %v", err)
			legacyConnectionDashboard(gatewayName, endpoints)
			return
		}
		defer comCleanup()
		showConnectionDashboardWindow(gatewayName, endpoints, terminate)
	}()
	<-done
}

func showConnectionDashboardWindow(gatewayName string, endpoints []tunnel.Endpoint, terminate sessionTermination) {
	log.Printf("ZTNA dashboard: starting dedicated WebView2 thread")
	// The MFA window is terminated before this function is called. A short gap
	// lets WebView2 release its COM/message-loop resources before the dashboard
	// window is created.
	time.Sleep(150 * time.Millisecond)
	// WebView2 is the normal dashboard. Set the environment variable to false
	// only as an explicit emergency fallback for machines without WebView2.
	if strings.EqualFold(os.Getenv("IWEBIT_ZTNA_WEBVIEW_DASHBOARD"), "false") {
		legacyConnectionDashboard(gatewayName, endpoints)
		return
	}
	// Dashboard failures must never terminate an authenticated agent.
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("WebView2 dashboard failed: %v", recovered)
			showNativeError("iWebIT ZTNA", "Não foi possível abrir a consola de aplicações WebView2. Atualize o WebView2 Runtime e tente novamente.")
		}
	}()
	log.Printf("ZTNA dashboard: creating WebView2")
	window := newWebWindow("iWebIT ZTNA — Sessão segura", 980, 690)
	log.Printf("ZTNA dashboard: WebView2 creation returned (available=%t)", window != nil)
	if window == nil {
		log.Printf("ZTNA dashboard: WebView2 unavailable; no legacy table will be opened")
		showNativeError("iWebIT ZTNA", "O WebView2 Runtime não está disponível ou está bloqueado. Instale/atualize o WebView2 Runtime para abrir a consola segura.")
		return
	}
	defer window.Destroy()
	_ = window.Bind("openApplication", func(index int) (string, error) {
		if index < 0 || index >= len(endpoints) {
			return "", fmt.Errorf("aplicação inválida")
		}
		endpoint := endpoints[index]
		if endpoint.TargetPort == 3389 {
			if err := exec.Command("mstsc.exe", "/v:"+endpoint.Address).Start(); err != nil {
				return "", fmt.Errorf("não foi possível abrir o Cliente de Ligação ao Ambiente de Trabalho Remoto: %w", err)
			}
			return "Cliente RDP aberto para " + endpoint.Address, nil
		}
		if endpoint.Protocol == "http" || endpoint.Protocol == "https" {
			url := endpoint.Protocol + "://" + endpoint.Address
			if err := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start(); err != nil {
				return "", fmt.Errorf("não foi possível abrir a aplicação: %w", err)
			}
			return "Aplicação aberta", nil
		}
		return "Utilize o endereço local " + endpoint.Address + " no cliente da aplicação.", nil
	})
	_ = window.Bind("closeWindow", func() error { go func() { window.Dispatch(func() { window.Terminate() }) }(); return nil })
	_ = window.Bind("terminateSession", func() (bool, error) {
		// Do not wait for Portal/logout state propagation before closing this
		// secondary dashboard window. Also defer WM_QUIT until the RPC reply is
		// back in JavaScript to avoid a WebView2 callback deadlock.
		if terminate != nil {
			go terminate()
		}
		go func() {
			time.Sleep(75 * time.Millisecond)
			window.Dispatch(func() { window.Terminate() })
		}()
		return true, nil
	})
	if err := bindAgentUpdateActions(window); err != nil {
		log.Printf("ZTNA dashboard update binding failed: %v", err)
	}
	endpointJSON, _ := json.Marshal(endpoints)
	dashboardHTML := webDashboardHTML(gatewayName, string(endpointJSON))
	// Paint a lightweight document first; this avoids a blank WebView2 surface
	// on runtimes that are still initialising after the MFA window closes.
	log.Printf("ZTNA dashboard: painting loading page")
	window.SetHtml(webPage("iWebIT ZTNA", `<main class="dialog"><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><h1>A preparar as aplicações…</h1><p>A sessão foi validada. A carregar os túneis disponíveis.</p></main>`))
	renderDone := make(chan struct{})
	go func() {
		timer := time.NewTimer(120 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			window.Dispatch(func() { window.SetHtml(dashboardHTML) })
		case <-renderDone:
		}
	}()
	log.Printf("ZTNA dashboard: entering WebView2 message loop")
	window.Run()
	log.Printf("ZTNA dashboard: WebView2 message loop ended")
	close(renderDone)
}

func webDashboardHTML(gatewayName, endpointJSON string) string {
	template := `<main class="app"><header><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><button class="secondary compact" onclick="this.disabled=true;this.textContent='A terminar sessão…';setTimeout(()=>{try{terminateSession()}catch(e){}},120)">Terminar sessão</button></header><section class="hero"><div class="status success"></div><div><span class="eyebrow">SESSÃO AUTENTICADA</span><h1>Aplicações disponíveis</h1><p>Ligado à gateway <b>%s</b>. Cada túnel é validado quando abre a aplicação; uma falha não bloqueia as restantes.</p></div></section><div class="version" style="display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin:20px 0 4px;padding:12px 14px;border:1px solid rgba(160,190,230,.16);border-radius:10px;background:rgba(7,28,54,.42)"><span>Versão do agente: <strong id="agent-current"></strong></span><span id="agent-latest" style="color:#9fb6d5"></span><button id="agent-update" style="display:none;padding:7px 12px" onclick="updateAgentNow()">Atualizar</button></div><section><div class="section-title"><h2>Aplicações disponíveis</h2><span>Os túneis são estabelecidos apenas quando necessário</span></div><div id="apps" class="cards"></div></section><footer><span>MFA validado · Os túneis terminam ao fechar sessão ou por inatividade.</span></footer></main><script>const apps=%s;const agentVersion=%q;document.getElementById('agent-current').textContent=agentVersion;const root=document.getElementById('apps');apps.forEach((app,index)=>{const rdp=Number(app.TargetPort)===3389;const card=document.createElement('article');card.className='card';card.innerHTML='<div class="card-icon">'+(rdp?'▣':'◉')+'</div><div class="card-body"><h3></h3><p></p><code></code></div><button></button>';card.querySelector('h3').textContent=app.Name;card.querySelector('p').textContent=rdp?'Ambiente de Trabalho Remoto protegido':String(app.Protocol||'TCP').toUpperCase()+' protegido';card.querySelector('code').textContent=app.Address;const button=card.querySelector('button');button.textContent=rdp?'Abrir RDP':'Abrir aplicação';button.onclick=async()=>{try{button.disabled=true;const response=await openApplication(index);document.getElementById('toast').textContent=response;document.getElementById('toast').className='toast show'}catch(error){document.getElementById('toast').textContent=error.message||'Não foi possível abrir a aplicação.';document.getElementById('toast').className='toast show error'}finally{setTimeout(()=>document.getElementById('toast').className='toast',4200);button.disabled=false}};root.appendChild(card)});async function loadAgentUpdate(){try{const info=await checkAgentUpdate();const latest=document.getElementById('agent-latest');const button=document.getElementById('agent-update');if(info.latest_version&&info.latest_version!==info.current_version){latest.textContent='Nova versão disponível: '+info.latest_version;button.style.display='inline-block'}else{latest.textContent='Atualizado'}}catch(e){document.getElementById('agent-latest').textContent='Não foi possível verificar atualizações'}}function updateAgentNow(){const button=document.getElementById('agent-update');button.disabled=true;button.textContent='A atualizar…';updateAgent().catch(()=>{button.disabled=false;button.textContent='Tentar novamente'})}loadAgentUpdate();</script><div id="toast" class="toast"></div>`
	return webPage("iWebIT ZTNA", fmt.Sprintf(template, html.EscapeString(gatewayName), endpointJSON, agentVersionValue))
}

func webPage(title, body string) string {
	body = strings.ReplaceAll(body, `<span class="mark">i</span>`, fmt.Sprintf(`<img style="width:34px;height:34px;object-fit:contain;display:block" src="%s" alt="iWebIT ZTNA">`, tray.IconDataURI()))
	return `<!doctype html><html lang="pt-PT"><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'"><title>` + html.EscapeString(title) + `</title><style>:root{color-scheme:dark;--navy:#071b35;--navy2:#0c294d;--blue:#1769e0;--light:#eaf2ff;--muted:#9fb6d5;--line:rgba(160,190,230,.16);--danger:#ff6b7a;--ok:#3ed598}*{box-sizing:border-box}body{margin:0;min-height:100vh;background:radial-gradient(circle at 92% 0,#1457ae 0,transparent 32%),linear-gradient(135deg,#06152a,#0a2544);font:15px 'Segoe UI',Arial,sans-serif;color:var(--light)}.dialog{max-width:510px;margin:0 auto;padding:38px 36px}.brand{display:flex;align-items:center;gap:10px;font-size:18px;font-weight:600;letter-spacing:.2px}.mark{display:grid;place-items:center;width:31px;height:31px;border-radius:11px;background:linear-gradient(145deg,#2f8cff,#0b4fae);font-size:23px;font-weight:800;box-shadow:0 8px 22px rgba(0,99,255,.28)}h1{font-size:28px;line-height:1.15;margin:31px 0 12px} .steps{display:flex;gap:8px;margin-top:24px}.steps span{font-size:11px;color:var(--muted);padding:6px 9px;border-radius:20px;background:rgba(151,182,224,.10)}.steps .active{color:#fff;background:#1769e0}.steps .done{color:#9ff0cf;background:rgba(62,213,152,.18)}.busy{min-height:20px;color:var(--muted);margin-top:13px;font-size:13px}h2{font-size:19px;margin:0}h3{font-size:17px;margin:0 0 5px}p{color:var(--muted);line-height:1.55;margin:0 0 25px}label{display:block;margin:18px 0 7px;color:#d4e3f7;font-weight:600}input{width:100%;border:1px solid var(--line);outline:0;border-radius:10px;padding:12px 13px;background:#06172d;color:#fff;font:16px 'Segoe UI'}input:focus{border-color:#4e9dff;box-shadow:0 0 0 3px rgba(65,143,255,.17)}button{border:0;border-radius:10px;padding:11px 17px;background:linear-gradient(135deg,#247cf5,#1460cc);color:white;font:600 14px 'Segoe UI';cursor:pointer;box-shadow:0 8px 18px rgba(0,78,192,.22)}button:hover{filter:brightness(1.08)}button:disabled{opacity:.6;cursor:wait}.actions{display:flex;justify-content:flex-end;gap:10px;margin-top:28px}.secondary{background:rgba(151,182,224,.13);box-shadow:none;border:1px solid var(--line)}.error{min-height:19px;color:var(--danger);margin-top:12px}.status{width:11px;height:11px;border-radius:100%;display:inline-block}.status.notice{background:#67a6ff;box-shadow:0 0 0 6px rgba(103,166,255,.15)}.status.danger{background:var(--danger);box-shadow:0 0 0 6px rgba(255,107,122,.16)}.status.success{background:var(--ok);box-shadow:0 0 0 7px rgba(62,213,152,.14);margin-top:10px}.app{max-width:900px;margin:auto;padding:28px 34px}header{display:flex;align-items:center;justify-content:space-between}.compact{padding:8px 13px}.hero{display:flex;gap:20px;padding:30px 0 27px;border-bottom:1px solid var(--line)}.hero h1{margin:5px 0 9px;font-size:29px}.hero p{margin:0}.eyebrow{font-size:11px;letter-spacing:1.5px;font-weight:700;color:#76b4ff}.section-title{display:flex;align-items:baseline;justify-content:space-between;margin:28px 0 15px}.section-title span,footer{font-size:13px;color:var(--muted)}.cards{display:grid;gap:12px}.card{display:flex;align-items:center;gap:16px;padding:17px;border:1px solid var(--line);border-radius:14px;background:linear-gradient(135deg,rgba(24,66,111,.68),rgba(7,28,54,.72))}.card-icon{display:grid;place-items:center;width:43px;height:43px;border-radius:12px;background:rgba(53,139,255,.17);color:#8fc1ff;font-size:23px}.card-body{flex:1}.card-body p{font-size:13px;margin:0 0 6px}.card code{font:12px Consolas,monospace;color:#b7d3fb}footer{padding:27px 0 0}.toast{position:fixed;right:24px;bottom:20px;opacity:0;transform:translateY(14px);padding:13px 16px;border-radius:10px;background:#123a68;border:1px solid var(--line);transition:.2s}.toast.show{opacity:1;transform:none}.toast.error{background:#62263a}@media(max-width:650px){.dialog,.app{padding:24px}.section-title{display:block}.section-title span{display:block;margin-top:6px}.card{align-items:flex-start;flex-wrap:wrap}.card button{width:100%}}</style></head><body>` + body + `</body></html>`
}

// legacyBrowserForm remains only as a fallback for a Windows installation
// without the WebView2 runtime. It is never used on supported Windows 10/11.
func legacyBrowserForm(title, description string, fields []uiField) (map[string]string, error) {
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
	if strings.EqualFold(os.Getenv("IWEBIT_ZTNA_WEBVIEW_UI"), "true") {
		showWebMessage(title, message, icon)
		return
	}
	quote := func(value string) string { return strings.ReplaceAll(value, "'", "''") }
	messageBoxIcon := "Information"
	if strings.EqualFold(icon, "Error") {
		messageBoxIcon = "Error"
	}
	script := "Add-Type -AssemblyName System.Windows.Forms; " +
		"[void][System.Windows.Forms.MessageBox]::Show('" + quote(message) + "', '" +
		quote(title) + "', [System.Windows.Forms.MessageBoxButtons]::OK, " +
		"[System.Windows.Forms.MessageBoxIcon]::" + messageBoxIcon + ")"
	_ = exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script).Run()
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
func legacyConnectionDashboard(gatewayName string, endpoints []tunnel.Endpoint) {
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
	command := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-STA", "-WindowStyle", "Hidden", "-File", scriptPath)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = command.Run()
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
