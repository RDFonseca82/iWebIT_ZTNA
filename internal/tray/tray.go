//go:build windows

package tray

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"image/png"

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
	OpenAvailable  bool
}

//go:embed assets/ztna_logo.png
var desktopPNG []byte

//go:embed assets/ztna_off.png
var offlinePNG []byte

//go:embed assets/ztna_on.png
var connectedPNG []byte

//go:embed assets/iwebit-ztna.ico
var fallbackICO []byte

var (
	offlineICO   = pngToICO(offlinePNG)
	connectedICO = pngToICO(connectedPNG)
)

// IconDataURI exposes the branded ZTNA logo to the native WebView without
// loading a file or opening a browser/network resource.
func IconDataURI() string {
	// Keep the WebView document small. The full marketing PNG is over 1 MiB;
	// embedding it in every NavigateToString call can leave older WebView2
	// runtimes with a black surface. The tray and desktop still use the full
	// PNG/ICO assets.
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><path fill="#1769e0" d="M32 3 57 12v18c0 16-10 26-25 31C17 56 7 46 7 30V12z"/><path fill="none" stroke="#fff" stroke-width="5" stroke-linecap="round" d="M22 31h20M25 31v-6a7 7 0 0 1 14 0v6M25 31v13h14V31"/><circle cx="32" cy="37" r="2.5" fill="#fff"/></svg>`
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func pngToICO(source []byte) []byte {
	decoded, err := png.Decode(bytes.NewReader(source))
	if err != nil {
		return nil
	}
	const size = 32
	var imageData bytes.Buffer
	_ = binary.Write(&imageData, binary.LittleEndian, uint32(40))
	_ = binary.Write(&imageData, binary.LittleEndian, int32(size))
	_ = binary.Write(&imageData, binary.LittleEndian, int32(size*2))
	_ = binary.Write(&imageData, binary.LittleEndian, uint16(1))
	_ = binary.Write(&imageData, binary.LittleEndian, uint16(32))
	_ = binary.Write(&imageData, binary.LittleEndian, uint32(0))
	_ = binary.Write(&imageData, binary.LittleEndian, uint32(size*size*4))
	_ = binary.Write(&imageData, binary.LittleEndian, int32(0))
	_ = binary.Write(&imageData, binary.LittleEndian, int32(0))
	_ = binary.Write(&imageData, binary.LittleEndian, uint32(0))
	_ = binary.Write(&imageData, binary.LittleEndian, uint32(0))

	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			sx := bounds.Min.X + (x*width)/size
			sy := bounds.Min.Y + (y*height)/size
			r, g, b, a := decoded.At(sx, sy).RGBA()
			imageData.WriteByte(byte(b >> 8))
			imageData.WriteByte(byte(g >> 8))
			imageData.WriteByte(byte(r >> 8))
			imageData.WriteByte(byte(a >> 8))
		}
	}
	// A zeroed AND mask keeps the PNG alpha channel authoritative.
	imageData.Write(make([]byte, size*4))

	var ico bytes.Buffer
	_ = binary.Write(&ico, binary.LittleEndian, uint16(0))
	_ = binary.Write(&ico, binary.LittleEndian, uint16(1))
	_ = binary.Write(&ico, binary.LittleEndian, uint16(1))
	ico.Write([]byte{byte(size), byte(size), 0, 0})
	_ = binary.Write(&ico, binary.LittleEndian, uint16(1))
	_ = binary.Write(&ico, binary.LittleEndian, uint16(32))
	_ = binary.Write(&ico, binary.LittleEndian, uint32(imageData.Len()))
	_ = binary.Write(&ico, binary.LittleEndian, uint32(22))
	ico.Write(imageData.Bytes())
	return ico.Bytes()
}

func iconForState(state Mode) []byte {
	if state == Connected && len(connectedICO) > 0 {
		return connectedICO
	}
	if len(offlineICO) > 0 {
		return offlineICO
	}
	return fallbackICO
}

func Run(states <-chan State, openLogin chan<- struct{}, changePassword chan<- struct{}, reconfigure chan<- struct{}, quit chan<- struct{}) {
	systray.Run(func() {
		status := systray.AddMenuItem("A verificar o estado ZTNA…", "Estado do agente ZTNA")
		status.Disable()
		open := systray.AddMenuItem("Abrir iWebIT ZTNA", "Iniciar sessão ZTNA")
		open.Disable()
		change := systray.AddMenuItem("Alterar password", "Alterar password depois da autenticação")
		change.Disable()
		reconfigureCompany := systray.AddMenuItem("Registar nova empresa", "Adicionar outro IdSync a este computador")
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
	systray.SetIcon(iconForState(state.Mode))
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
		// Keep the command visible while registration is pending or offline.
		open.Disable()
	}
	if state.Mode == Connected {
		change.Enable()
	} else {
		change.Disable()
	}
}
