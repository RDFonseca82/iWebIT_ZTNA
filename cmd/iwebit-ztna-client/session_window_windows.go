//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/activity"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tray"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
)

func useUnifiedSessionWindow() bool {
	return !strings.EqualFold(strings.TrimSpace(envOrDefault("IWEBIT_ZTNA_LEGACY_UI", "false")), "true")
}

// runUnifiedSessionWindow owns the complete login/MFA/application lifecycle in
// one WebView. Closing the window returns to the tray and closes the session.
func runUnifiedSessionWindow(ctx context.Context, client *controlplane.UserClient, idSync, gatewayName string, record func(string, string, string), updateStarted *bool, states chan<- tray.State) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("ZTNA WebView session failed; tray agent remains active: %v", recovered)
			err = fmt.Errorf("a interface ZTNA não está disponível: %v", recovered)
		}
	}()
	window := newWebWindow("iWebIT ZTNA", 980, 700)
	if window == nil {
		return errors.New("o componente WebView2 necessário para a consola ZTNA não está disponível")
	}
	defer window.Destroy()

	var mu sync.Mutex
	var manager *tunnel.ClientManager
	var endpoints []tunnel.Endpoint
	authenticated := false
	sessionDone := make(chan struct{})
	defer func() {
		close(sessionDone)
		mu.Lock()
		current := manager
		manager = nil
		wasAuthenticated := authenticated
		mu.Unlock()
		if current != nil {
			current.Close()
		}
		if wasAuthenticated {
			_ = client.Logout(context.Background())
			record("info", "agent.session_closed", "Sessão ZTNA encerrada pelo utilizador")
		}
		states <- tray.State{Mode: tray.Inactive, Message: "Sessão ZTNA terminada.", LoginAvailable: true}
	}()

	var challenge string
	var method string
	if err := window.Bind("beginLogin", func(username, password string) (map[string]any, error) {
		username, password = strings.TrimSpace(username), strings.TrimSpace(password)
		if username == "" || password == "" {
			return nil, errors.New("Introduza o utilizador e a password")
		}
		loginResult, err := client.Login(ctx, username, password)
		if err != nil {
			return nil, errors.New(userFacingLoginError(err))
		}
		if !loginResult.MFARequired || strings.TrimSpace(loginResult.ChallengeToken) == "" {
			return nil, errors.New("este utilizador não tem MFA ZTNA ativo; peça ao administrador para o configurar")
		}
		if loginResult.Method == "sms" {
			if err := client.RequestSMS(ctx, loginResult.ChallengeToken); err != nil {
				return nil, fmt.Errorf("não foi possível enviar o código SMS: %w", err)
			}
		}
		saveConfiguredUsername(username)
		challenge, method = loginResult.ChallengeToken, loginResult.Method
		return map[string]any{"method": method, "masked_mobile": loginResult.MaskedMobile}, nil
	}); err != nil {
		return err
	}
	if err := window.Bind("verifyMFA", func(code string) (map[string]any, error) {
		if challenge == "" {
			return nil, errors.New("inicie primeiro sessão com utilizador e password")
		}
		session, err := client.VerifyMFA(ctx, challenge, strings.TrimSpace(code))
		if err != nil {
			return nil, fmt.Errorf("o código MFA não foi aceite: %w", err)
		}
		if err := applyConfiguration(ctx, client, updateStarted); err != nil {
			_ = client.Logout(context.Background())
			return nil, fmt.Errorf("a configuração ZTNA não está disponível: %w", err)
		}
		config, err := client.Config(ctx)
		if err != nil {
			_ = client.Logout(context.Background())
			return nil, fmt.Errorf("não foi possível obter as aplicações autorizadas: %w", err)
		}
		created, createdEndpoints, err := tunnel.StartClient(ctx, config.Applications, func(ticketContext context.Context, applicationID int) (tunnel.ClientTicket, error) {
			issued, issueErr := client.TunnelTicket(ticketContext, applicationID)
			return tunnel.ClientTicket{RelayURL: issued.RelayURL, Ticket: issued.Ticket}, issueErr
		})
		if err != nil || len(createdEndpoints) == 0 {
			_ = client.Logout(context.Background())
			if created != nil {
				created.Close()
			}
			if err != nil {
				return nil, fmt.Errorf("não foi possível criar os túneis autorizados: %w", err)
			}
			return nil, errors.New("não existem aplicações compatíveis autorizadas")
		}
		mu.Lock()
		manager, endpoints, authenticated = created, createdEndpoints, true
		mu.Unlock()
		// Keep the session ready while it is used, but do not leave a gateway
		// connection or tunnel alive indefinitely after five idle minutes.
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-sessionDone:
					return
				case <-ticker.C:
				}
				if activity.IdleDuration() < 5*time.Minute {
					continue
				}
				log.Printf("ZTNA session closed after five minutes without user activity")
				window.Dispatch(func() { window.Terminate() })
				return
			}
		}()
		for _, endpoint := range createdEndpoints {
			log.Printf("ZTNA local tunnel %s (%s) available at %s", endpoint.Name, endpoint.Protocol, endpoint.Address)
		}
		record("info", "agent.authenticated", "MFA validado; túneis ZTNA autorizados e ativos")
		states <- tray.State{Mode: tray.Connected, Message: "Sessão ZTNA segura estabelecida para a gateway " + gatewayName + ".", LoginAvailable: true}
		return map[string]any{"gateway_name": gatewayName, "applications": createdEndpoints, "expires_at": session.ExpiresAt}, nil
	}); err != nil {
		return err
	}
	if err := window.Bind("openApplication", func(index int) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if index < 0 || index >= len(endpoints) {
			return "", errors.New("aplicação inválida")
		}
		return "Utilize o endereço local " + endpoints[index].Address + " no cliente da aplicação.", nil
	}); err != nil {
		return err
	}
	if err := window.Bind("closeSession", func() error {
		window.Dispatch(func() { window.Terminate() })
		return nil
	}); err != nil {
		return err
	}

	window.SetHtml(unifiedSessionHTML(idSync, gatewayName))
	window.Run()
	return nil
}

func unifiedSessionHTML(idSync, gatewayName string) string {
	return webPage("iWebIT ZTNA", fmt.Sprintf(`<main class="app"><header><div class="brand"><span class="mark">i</span><span>iWebIT <b>ZTNA</b></span></div><button class="secondary compact" onclick="closeSession()">Terminar sessão</button></header><section class="hero"><div id="indicator" class="status notice"></div><div><span class="eyebrow">ACESSO PROTEGIDO</span><h1>Iniciar sessão</h1><p>Autentique-se para aceder apenas às aplicações autorizadas.</p></div></section><section><div class="section-title"><h2>Credenciais ZTNA</h2><span>Empresa: %s · Gateway: %s</span></div><div class="form-card"><label>Utilizador</label><input id="username" autocomplete="username" autofocus><label>Password</label><input id="password" type="password" autocomplete="current-password"><div id="error" class="error"></div><div class="actions"><button id="loginButton" onclick="login()">Continuar</button></div></div></section><section id="mfa" hidden><div class="section-title"><h2>Verificação MFA</h2></div><div class="form-card"><label>Código de segurança</label><input id="mfaCode" inputmode="numeric" autocomplete="one-time-code"><div id="mfaError" class="error"></div><div class="actions"><button id="mfaButton" onclick="verify()">Validar e ligar</button></div></div></section><section id="applications" hidden><div class="section-title"><h2>Aplicações disponíveis</h2><span>Rota verificada através do relay e da gateway</span></div><div id="apps" class="cards"></div></section><script>const err=(id,v)=>document.getElementById(id).textContent=v||'';async function login(){err('error','');try{const r=await beginLogin(username.value,password.value);document.querySelector('section').hidden=true;document.getElementById('mfa').hidden=false;mfaCode.focus()}catch(e){err('error',e.message)}}async function verify(){err('mfaError','');try{const r=await verifyMFA(mfaCode.value);document.getElementById('mfa').hidden=true;document.getElementById('applications').hidden=false;document.getElementById('indicator').className='status success';const root=document.getElementById('apps');(r.applications||[]).forEach((a,i)=>{const c=document.createElement('article');c.className='card';c.innerHTML='<div class="card-body"><h3></h3><code></code></div><button>Abrir</button>';c.querySelector('h3').textContent=a.Name;c.querySelector('code').textContent=a.Address;c.querySelector('button').onclick=()=>openApplication(i);root.appendChild(c)})}catch(e){err('mfaError',e.message)}}</script></main>`, html.EscapeString(idSync), html.EscapeString(gatewayName)))
}
