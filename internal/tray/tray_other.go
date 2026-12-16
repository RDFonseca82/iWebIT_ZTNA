//go:build !windows

package tray

type Mode int

const (
	Inactive Mode = iota
	Pending
	Connected
	Disconnected
	Blocked
)

type State struct {
	Mode           Mode
	Message        string
	LoginAvailable bool
	OpenAvailable  bool
}

func Run(_ <-chan State, _ chan<- struct{}, _ chan<- struct{}, _ chan<- struct{}, _ chan<- struct{}) {}
