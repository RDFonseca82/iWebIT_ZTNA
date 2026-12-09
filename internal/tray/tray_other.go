//go:build !windows

package tray

type State int

const (
	Inactive State = iota
	Connected
	Disconnected
)

func Run(_ <-chan State, _ chan<- struct{}, _ chan<- struct{}) {}
