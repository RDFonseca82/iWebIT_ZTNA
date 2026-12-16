package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type GatewayStats struct {
	activeTunnels atomic.Int64
	bytesReceived atomic.Int64
	bytesSent     atomic.Int64
}

func (s *GatewayStats) Snapshot() (activeTunnels, activeSessions int, bytesReceived, bytesSent int64) {
	if s == nil {
		return 0, 0, 0, 0
	}
	active := s.activeTunnels.Load()
	if active < 0 {
		active = 0
	}
	return int(active), int(active), s.bytesReceived.Load(), s.bytesSent.Load()
}

type GatewayOptions struct {
	RelayURL     string
	Ticket       func(context.Context) (string, error)
	Applications func() []map[string]any
	Stats        *GatewayStats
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
		c, exists := streams[id]
		delete(streams, id)
		streamsMu.Unlock()
		if exists && options.Stats != nil {
			options.Stats.activeTunnels.Add(-1)
		}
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
		if options.Stats != nil {
			options.Stats.activeTunnels.Store(0)
		}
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
				payload := data[16:]
				if options.Stats != nil {
					options.Stats.bytesReceived.Add(int64(len(payload)))
				}
				n, _ := target.Write(payload)
				if n > 0 && options.Stats != nil {
					options.Stats.bytesSent.Add(int64(n))
				}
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
		target, targetAddress, dialErr := dialApplicationTarget(application.Hostname, application.Port)
		if dialErr != nil {
			// Preserve a safe, actionable diagnostic. The client must know which
			// configured destination failed; otherwise every RDP error looks like
			// an authentication failure.
			_ = writeCommand(relayCommand{
				Type: "open_result", StreamID: command.StreamID,
				Error: "target_unavailable:" + targetAddress + ":" + dialErr.Error(),
			})
			continue
		}
		streamsMu.Lock()
		streams[command.StreamID] = target
		streamsMu.Unlock()
		if options.Stats != nil {
			options.Stats.activeTunnels.Add(1)
		}
		if writeCommand(relayCommand{Type: "open_result", StreamID: command.StreamID, OK: true}) != nil {
			closeStream(command.StreamID)
			continue
		}
		go func(id string, c net.Conn) {
			buffer := make([]byte, 32*1024)
			for {
				n, e := c.Read(buffer)
				if n > 0 {
					if options.Stats != nil {
						options.Stats.bytesReceived.Add(int64(n))
					}
					payload := append([]byte(id), buffer[:n]...)
					write.Lock()
					e = conn.WriteMessage(websocket.BinaryMessage, payload)
					write.Unlock()
					if e == nil && options.Stats != nil {
						options.Stats.bytesSent.Add(int64(n))
					}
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

func dialApplicationTarget(hostname string, port int) (net.Conn, string, error) {
	address := applicationTargetAddress(hostname, port)
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return nil, address, errors.New("invalid application target")
	}
	if strings.EqualFold(host, "localhost") || strings.EqualFold(host, "ip6-localhost") {
		return nil, address, errors.New("loopback application targets are not allowed")
	}
	if literal := net.ParseIP(host); literal != nil {
		if deniedTargetIP(literal) {
			return nil, address, errors.New("restricted application target")
		}
		connection, dialErr := net.DialTimeout("tcp", net.JoinHostPort(literal.String(), service), 10*time.Second)
		return connection, address, dialErr
	}
	ips, lookupErr := net.LookupIP(host)
	if lookupErr != nil {
		return nil, address, lookupErr
	}
	for _, ip := range ips {
		if deniedTargetIP(ip) {
			continue
		}
		connection, dialErr := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), service), 10*time.Second)
		if dialErr == nil {
			return connection, address, nil
		}
	}
	return nil, address, errors.New("all resolved application targets are restricted or unavailable")
}

func deniedTargetIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	v4 := ip.To4()
	return v4 != nil && (v4.Equal(net.IPv4(169, 254, 169, 254)) || v4.Equal(net.IPv4(100, 100, 100, 200)))
}

func applicationTargetAddress(hostname string, port int) string {
	hostname = strings.TrimSpace(hostname)
	// Older Portal records sometimes stored host and port together in
	// Hostname (for example 10.1.10.100:10000) while retaining Port=443.
	// Accept that representation so existing applications keep working.
	if host, embeddedPort, err := net.SplitHostPort(hostname); err == nil {
		if parsed, parseErr := strconv.Atoi(embeddedPort); parseErr == nil && parsed >= 1 && parsed <= 65535 {
			hostname, port = host, parsed
		}
	}
	if port < 1 || port > 65535 {
		port = 1
	}
	return net.JoinHostPort(hostname, strconv.Itoa(port))
}
