//go:build windows

package tray

import (
	"encoding/binary"

	"github.com/getlantern/systray"
)

type State int

const (
	Inactive State = iota
	Connected
	Disconnected
)

func Run(states <-chan State, changePassword chan<- struct{}, quit chan<- struct{}) {
	systray.Run(func() {
		status := systray.AddMenuItem("ZTNA inativo", "Estado da ligação ZTNA")
		change := systray.AddMenuItem("Alterar password", "Alterar password depois da autenticação")
		exit := systray.AddMenuItem("Sair", "Fechar o agente ZTNA")
		setState(Inactive, status)
		go func() {
			for {
				select {
				case state := <-states:
					setState(state, status)
				case <-change.ClickedCh:
					select {
					case changePassword <- struct{}{}:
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

func setState(state State, status *systray.MenuItem) {
	switch state {
	case Connected:
		systray.SetIcon(icon(46, 180, 90))
		systray.SetTooltip("iWebIT ZTNA ligado")
		status.SetTitle("ZTNA ligado")
	case Disconnected:
		systray.SetIcon(icon(220, 70, 70))
		systray.SetTooltip("iWebIT ZTNA desligado")
		status.SetTitle("ZTNA desligado")
	default:
		systray.SetIcon(icon(130, 130, 130))
		systray.SetTooltip("iWebIT ZTNA inativo")
		status.SetTitle("ZTNA inativo")
	}
}

func icon(red, green, blue byte) []byte {
	// Minimal 1x1 32-bit ICO generated in memory; Windows scales it in the tray.
	data := make([]byte, 70)
	binary.LittleEndian.PutUint16(data[0:2], 0)
	binary.LittleEndian.PutUint16(data[2:4], 1)
	binary.LittleEndian.PutUint16(data[4:6], 1)
	data[6] = 1
	data[7] = 1
	binary.LittleEndian.PutUint16(data[10:12], 1)
	binary.LittleEndian.PutUint16(data[12:14], 32)
	binary.LittleEndian.PutUint32(data[14:18], 48)
	binary.LittleEndian.PutUint32(data[18:22], 22)
	binary.LittleEndian.PutUint32(data[22:26], 40)
	binary.LittleEndian.PutUint32(data[26:30], 1)
	binary.LittleEndian.PutUint32(data[30:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 1)
	binary.LittleEndian.PutUint16(data[36:38], 32)
	binary.LittleEndian.PutUint32(data[42:46], 4)
	data[62], data[63], data[64], data[65] = blue, green, red, 255
	return data
}
