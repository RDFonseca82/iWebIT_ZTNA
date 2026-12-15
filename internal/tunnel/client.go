package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type ClientTicket struct {
	RelayURL string
	Ticket   string
}

type Endpoint struct {
	ApplicationID int
	Name          string
	Protocol      string
	Address       string
	TargetPort    int
}

// Failure is emitted when a user opens a local endpoint but the relay or
// gateway cannot complete the connection. A local listener alone is not
// evidence that a ZTNA tunnel exists.
type Failure struct {
	Endpoint Endpoint
	Stage    string
	Err      error
}

type ClientManager struct {
	listeners []net.Listener
	failures  chan Failure
	done      chan struct{}
	cancel       context.CancelFunc
	close        sync.Once
	lastActivity atomic.Int64
}

func (m *ClientManager) Close() {
	m.close.Do(func() {
		m.cancel()
		close(m.done)
		for _, listener := range m.listeners {
			_ = listener.Close()
		}
	})
}

func (m *ClientManager) Failures() <-chan Failure { return m.failures }

func (m *ClientManager) Done() <-chan struct{} { return m.done }

// Touch records activity on a local endpoint or relay stream. It is intentionally
// monotonic and lock-free so high-throughput tunnels do not contend on a mutex.
func (m *ClientManager) Touch() {
	m.lastActivity.Store(time.Now().UnixNano())
}

func (m *ClientManager) IdleDuration() time.Duration {
	last := m.lastActivity.Load()
	if last <= 0 {
		return 0
	}
	return time.Since(time.Unix(0, last))
}


func (m *ClientManager) report(failure Failure) {
	select {
	case <-m.done:
		return
	case m.failures <- failure:
	default:
		// Retain the first visible failure instead of allowing unbounded
		// diagnostics or repeated UI popups when a user retries quickly.
	}
}

// StartClient creates loopback listeners for every authorized application without
// blocking the console on a gateway probe. The private target is verified when
// the user opens an application, so one unavailable target cannot hide the
// remaining applications or terminate the authenticated session.
func StartClient(ctx context.Context, applications []map[string]any, ticket func(context.Context, int) (ClientTicket, error)) (*ClientManager, []Endpoint, error) {
	clientContext, cancel := context.WithCancel(ctx)
	manager := &ClientManager{
		failures: make(chan Failure, 16),
		done:     make(chan struct{}),
		cancel:   cancel,
	}
	manager.Touch()
	endpoints := make([]Endpoint, 0, len(applications))
	for _, application := range applications {
		id, ok := number(application["IdZtnaApplication"])
		if !ok || id < 1 { continue }
		protocol, _ := application["Protocol"].(string)
		if !supported(protocol) { continue }
		name, _ := application["Name"].(string)
		port, _ := number(application["Port"])
		endpoint := Endpoint{ApplicationID: id, Name: name, Protocol: strings.ToLower(protocol), TargetPort: port}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			manager.Close()
			return nil, nil, err
		}
		endpoint.Address = listener.Addr().String()
		manager.listeners = append(manager.listeners, listener)
		endpoints = append(endpoints, endpoint)
		go acceptLoop(clientContext, manager, listener, endpoint, ticket)
	}
	if len(endpoints) == 0 {
		manager.Close()
		return nil, nil, fmt.Errorf("não existem aplicações TCP, HTTP ou HTTPS autorizadas")
	}
	return manager, endpoints, nil
}

func supported(protocol string) bool {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "tcp", "http", "https":
		return true
	default:
		return false
	}
}

func acceptLoop(ctx context.Context, manager *ClientManager, listener net.Listener, endpoint Endpoint, ticket func(context.Context, int) (ClientTicket, error)) {
	for {
		local, err := listener.Accept()
		if err != nil {
			return
		}
		manager.Touch()
		go func() {
			if err := bridgeClient(ctx, manager, local, endpoint, ticket); err != nil {
				manager.report(Failure{Endpoint: endpoint, Stage: "connection", Err: err})
			}
		}()
	}
}

func probeClient(ctx context.Context, endpoint Endpoint, ticket func(context.Context, int) (ClientTicket, error)) error {
	probeContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	issued, err := ticket(probeContext, endpoint.ApplicationID)
	if err != nil {
		return fmt.Errorf("não foi possível obter autorização do Portal: %w", err)
	}
	connection, err := connectRelay(probeContext, issued)
	if err != nil {
		return err
	}
	return connection.Close()
}

func bridgeClient(ctx context.Context, manager *ClientManager, local net.Conn, endpoint Endpoint, ticket func(context.Context, int) (ClientTicket, error)) error {
	defer local.Close()
	issued, err := ticket(ctx, endpoint.ApplicationID)
	if err != nil {
		return fmt.Errorf("não foi possível obter autorização do Portal: %w", err)
	}
	websocketConnection, err := connectRelay(ctx, issued)
	if err != nil {
		return err
	}
	defer websocketConnection.Close()

	var write sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 32*1024)
		for {
			count, readErr := local.Read(buffer)
			if count > 0 {
				manager.Touch()
				write.Lock()
				writeErr := websocketConnection.WriteMessage(websocket.BinaryMessage, buffer[:count])
				write.Unlock()
				if writeErr != nil {
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}()

	for {
		kind, data, readErr := websocketConnection.ReadMessage()
		if readErr != nil {
			return fmt.Errorf("o relay interrompeu a ligação: %w", readErr)
		}
		if kind == websocket.BinaryMessage {
			manager.Touch()
			if _, writeErr := local.Write(data); writeErr != nil {
				return writeErr
			}
		}
		select {
		case <-done:
			return nil
		default:
		}
	}
}

func connectRelay(ctx context.Context, issued ClientTicket) (*websocket.Conn, error) {
	relayURL := strings.TrimRight(strings.TrimSpace(issued.RelayURL), "/")
	if relayURL == "" {
		return nil, fmt.Errorf("o relay ZTNA ainda não está configurado no Portal")
	}
	if strings.TrimSpace(issued.Ticket) == "" {
		return nil, fmt.Errorf("o Portal não devolveu uma autorização de túnel")
	}
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	connection, _, err := dialer.DialContext(ctx, relayURL+"/v1/client", nil)
	if err != nil {
		return nil, fmt.Errorf("não foi possível ligar ao relay ZTNA: %w", err)
	}
	if err := connection.WriteJSON(relayHello{Type: "client_hello", Ticket: issued.Ticket}); err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("não foi possível autenticar no relay ZTNA: %w", err)
	}
	_ = connection.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, data, err := connection.ReadMessage()
	_ = connection.SetReadDeadline(time.Time{})
	if err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("o relay não confirmou a gateway: %w", err)
	}
	var response relayCommand
	if err := json.Unmarshal(data, &response); err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("resposta inválida do relay")
	}
	if response.Type != "ready" {
		_ = connection.Close()
		message := strings.TrimSpace(response.Error)
		if message == "" {
			message = "a gateway não confirmou a aplicação"
		}
		return nil, fmt.Errorf("relay recusou a ligação: %s", message)
	}
	return connection, nil
}

func displayName(endpoint Endpoint) string {
	if strings.TrimSpace(endpoint.Name) != "" {
		return endpoint.Name
	}
	return fmt.Sprintf("aplicação %d", endpoint.ApplicationID)
}
