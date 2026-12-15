//go:build windows

package tray

import (
	_ "embed"

	"github.com/getlantern/systray"
)

type Mode int

const (
	Inactive Mode = iota
	Pending
	Connected
	Disconnected
	Blocked
)

// State is received from the Portal heartbeat. The agent never infers whether
// it may display login from a local setting.
type State struct {
	Mode           Mode
	Message        string
	LoginAvailable bool
}

//go:embed assets/ztna_logo.png
var desktopIcon []byte

//go:embed assets/ztna_off.png
var offlineIcon []byte

//go:embed assets/ztna_on.png
var connectedIcon []byte

func Run(states <-chan State, openLogin chan<- struct{}, changePassword chan<- struct{}, reconfigure chan<- struct{}, quit chan<- struct{}) {
	systray.Run(func() {
		status := systray.AddMenuItem("A verificar o estado ZTNA…", "Estado do agente ZTNA")
		status.Disable()
		open := systray.AddMenuItem("Abrir iWebIT ZTNA", "Iniciar sessão ZTNA")
		open.Disable()
		open.Hide()
		change := systray.AddMenuItem("Alterar password", "Alterar password depois da autenticação")
		change.Disable()
		reconfigureCompany := systray.AddMenuItem("Alterar empresa (IdSync)", "Registar este computador noutra empresa")
		exit := systray.AddMenuItem("Sair", "Fechar o agente ZTNA")
		setState(State{Mode: Inactive, Message: "A verificar o estado ZTNA…"}, status, open, change)
		go func() {
			for {
				select {
				case state := <-states:
					setState(state, status, open, change)
				case <-open.ClickedCh:
					select {
					case openLogin <- struct{}{}:
					default:
					}
				case <-change.ClickedCh:
					select {
					case changePassword <- struct{}{}:
					default:
					}
				case <-reconfigureCompany.ClickedCh:
					select {
					case reconfigure <- struct{}{}:
					default:
					}
				case <-exit.ClickedCh:
					select {
					case quit <- struct{}{}:
					default:
					}
					systray.Quit()
					return
				}
			}
		}()
	}, func() {})
}

func setState(state State, status, open, change *systray.MenuItem) {
	if state.Mode == Connected {
		systray.SetIcon(connectedIcon)
	} else {
		systray.SetIcon(offlineIcon)
	}
	message := state.Message
	if message == "" {
		message = "Agente ZTNA inativo."
	}
	systray.SetTooltip("iWebIT ZTNA — " + message)
	status.SetTitle(message)
	if state.LoginAvailable {
		open.Show()
		open.Enable()
	} else {
		open.Disable()
		open.Hide()
	}
	if state.Mode == Connected {
		change.Enable()
	} else {
		change.Disable()
	}
}
