package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type GatewayOptions struct {
	RelayURL     string
	Ticket       func(context.Context) (string, error)
	Applications func() []map[string]any
}

type relayHello struct {
	Type   string `json:"type"`
	Ticket string `json:"ticket"`
}
type relayCommand struct {
	Type        string `json:"type"`
	StreamID    string `json:"stream_id,omitempty"`
	OK          bool   `json:"ok,omitempty"`
	Error       string `json:"error,omitempty"`
	Application Ticket `json:"application,omitempty"`
}

// RunGateway keeps exactly one outbound WSS control channel. No listener is
// opened on the company network.
func RunGateway(ctx context.Context, options GatewayOptions) {
	for {
		if ctx.Err() != nil {
			return
		}
		_ = runGatewayOnce(ctx, options)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func runGatewayOnce(ctx context.Context, options GatewayOptions) error {
	ticket, err := options.Ticket(ctx)
	if err != nil {
		return err
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, strings.TrimRight(options.RelayURL, "/")+"/v1/gateway", nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.WriteJSON(relayHello{Type: "gateway_hello", Ticket: ticket}); err != nil {
		return err
	}
	var write sync.Mutex
	streams := map[string]net.Conn{}
	var streamsMu sync.Mutex
	closeStream := func(id string) {
		streamsMu.Lock()
		c := streams[id]
		delete(streams, id)
		streamsMu.Unlock()
		if c != nil {
			_ = c.Close()
		}
	}
	defer func() {
		streamsMu.Lock()
		for _, c := range streams {
			_ = c.Close()
		}
		streamsMu.Unlock()
	}()
	writeCommand := func(c relayCommand) error { write.Lock(); defer write.Unlock(); return conn.WriteJSON(c) }
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if kind == websocket.BinaryMessage && len(data) > 16 {
			streamsMu.Lock()
			target := streams[string(data[:16])]
			streamsMu.Unlock()
			if target != nil {
				_, _ = target.Write(data[16:])
			}
			continue
		}
		if kind != websocket.TextMessage {
			continue
		}
		var command relayCommand
		if json.Unmarshal(data, &command) != nil {
			continue
		}
		if command.Type == "close" {
			closeStream(command.StreamID)
			continue
		}
		if command.Type != "open" {
			continue
		}
		application, ok := allowedApplication(options.Applications(), command.Application)
		if !ok {
			_ = writeCommand(relayCommand{Type: "open_result", StreamID: command.StreamID, Error: "application_not_allowed"})
			continue
		}
		target, dialErr := net.DialTimeout("tcp", net.JoinHostPort(application.Hostname, strconv.Itoa(application.Port)), 10*time.Second)
		if dialErr != nil {
			_ = writeCommand(relayCommand{Type: "open_result", StreamID: command.StreamID, Error: "target_unavailable"})
			continue
		}
		streamsMu.Lock()
		streams[command.StreamID] = target
		streamsMu.Unlock()
		if writeCommand(relayCommand{Type: "open_result", StreamID: command.StreamID, OK: true}) != nil {
			closeStream(command.StreamID)
			continue
		}
		go func(id string, c net.Conn) {
			buffer := make([]byte, 32*1024)
			for {
				n, e := c.Read(buffer)
				if n > 0 {
					payload := append([]byte(id), buffer[:n]...)
					write.Lock()
					e = conn.WriteMessage(websocket.BinaryMessage, payload)
					write.Unlock()
				}
				if e != nil {
					closeStream(id)
					_ = writeCommand(relayCommand{Type: "close", StreamID: id})
					return
				}
			}
		}(command.StreamID, target)
	}
}

func allowedApplication(applications []map[string]any, ticket Ticket) (Ticket, bool) {
	for _, application := range applications {
		id, _ := number(application["IdZtnaApplication"])
		port, _ := number(application["Port"])
		host, _ := application["Hostname"].(string)
		protocol, _ := application["Protocol"].(string)
		if id == ticket.ApplicationID && host == ticket.Hostname && port == ticket.Port && strings.EqualFold(protocol, ticket.Protocol) && (strings.EqualFold(protocol, "tcp") || strings.EqualFold(protocol, "http") || strings.EqualFold(protocol, "https")) {
			return Ticket{ApplicationID: id, Hostname: host, Port: port, Protocol: protocol}, true
		}
	}
	return Ticket{}, false
}
func number(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case string:
		n, e := strconv.Atoi(v)
		return n, e == nil
	default:
		return 0, false
	}
}

var _ = errors.New
