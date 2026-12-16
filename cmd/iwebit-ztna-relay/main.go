package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/hostmetrics"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/relaytelemetry"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/updates"
	"github.com/gorilla/websocket"
)

var version = "dev"

type hello struct { Type string `json:"type"`; Ticket string `json:"ticket"` }
type command struct { Type string `json:"type"`; StreamID string `json:"stream_id,omitempty"`; OK bool `json:"ok,omitempty"`; Error string `json:"error,omitempty"`; Application tunnel.Ticket `json:"application,omitempty"` }

type gateway struct {
	connector string
	conn *websocket.Conn
	write sync.Mutex
	streams map[string]*bridge
	mu sync.Mutex
}
type bridge struct {
	id string
	client *websocket.Conn
	clientWrite sync.Mutex
	ready chan error
	lastActivity atomic.Int64
}
type relay struct {
	key string
	mu sync.Mutex
	gateways map[string]*gateway
	used map[string]int64
	upgrader websocket.Upgrader
	startedAt time.Time
	host hostmetrics.Sampler
	bytesReceived atomic.Int64
	bytesSent atomic.Int64
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--update" {
		runUpdate()
		return
	}
	key := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_RELAY_SIGNING_KEY"))
	if len(key) < 32 { log.Fatal("IWEBIT_ZTNA_RELAY_SIGNING_KEY must contain at least 32 characters") }
	listen := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_RELAY_LISTEN")); if listen == "" { listen = "127.0.0.1:9100" }
	r := &relay{key:key, gateways:map[string]*gateway{}, used:map[string]int64{}, startedAt:time.Now().UTC(), upgrader:websocket.Upgrader{CheckOrigin: relayOriginAllowed, ReadBufferSize:32*1024, WriteBufferSize:32*1024}}
	logs := logbuffer.New(filepath.Join(dataDir(), "runtime-logs.jsonl"))
	record := func(severity, eventType, message string) { if err:=logs.Add(logbuffer.Event{Severity:severity,EventType:eventType,Message:message,OccurredAt:time.Now().UTC()});err!=nil{log.Printf("relay log queue failed: %v",err)} }
	record("info", "relay.started", "Relay ZTNA iniciado na versão "+version)
	if telemetry, err:=relaytelemetry.New(envOrDefault("IWEBIT_ZTNA_CONTROL_PLANE_URL", "https://agent.iwebit.app"), os.Getenv("IWEBIT_ZTNA_RELAY_API_KEY"));err!=nil { log.Printf("relay telemetry disabled: %v",err); record("warning", "relay.telemetry_disabled", "Telemetria do relay não configurada") } else { go r.telemetryLoop(context.Background(), telemetry, logs) }
	mux := http.NewServeMux(); mux.HandleFunc("/healthz", r.healthHandler); mux.HandleFunc("/v1/gateway", r.gatewayHandler); mux.HandleFunc("/v1/client", r.clientHandler)
	server := &http.Server{Addr:listen, Handler:mux, ReadHeaderTimeout:10*time.Second, IdleTimeout:90*time.Second}
	go r.cleanupLoop(context.Background())
	log.Printf("iWebIT ZTNA relay listening on %s", listen)
	log.Fatal(server.ListenAndServe())
}

func (r *relay) healthHandler(w http.ResponseWriter, _ *http.Request) {
	gateways, clients := r.connections()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"status":"ok","version":version,"started_at":r.startedAt,"active_gateways":gateways,"active_clients":clients})
}

func (r *relay) connections() (int, int) {
	r.mu.Lock(); defer r.mu.Unlock()
	clients:=0
	for _, gateway:=range r.gateways {
		gateway.mu.Lock()
		clients += len(gateway.streams)
		gateway.mu.Unlock()
	}
	return len(r.gateways), clients
}

const bridgeIdleTimeout = 5 * time.Minute

func (r *relay) cleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done(): return
		case <-ticker.C: r.cleanupIdleBridges()
		}
	}
}

func (r *relay) cleanupIdleBridges() {
	now := time.Now()
	r.mu.Lock()
	gateways := make([]*gateway, 0, len(r.gateways))
	for _, g := range r.gateways { gateways = append(gateways, g) }
	r.mu.Unlock()
	for _, g := range gateways {
		var stale []*bridge
		g.mu.Lock()
		for id, b := range g.streams {
			lastNano := b.lastActivity.Load()
			if lastNano == 0 || now.Sub(time.Unix(0, lastNano)) >= bridgeIdleTimeout {
				delete(g.streams, id)
				stale = append(stale, b)
			}
		}
		g.mu.Unlock()
		for _, b := range stale {
			_ = b.client.Close()
			_ = g.control(command{Type: "close", StreamID: b.id})
			log.Printf("closed idle tunnel %s after %s without traffic", b.id, bridgeIdleTimeout)
		}
	}
}

func (b *bridge) touch() { b.lastActivity.Store(time.Now().UnixNano()) }

func (r *relay) telemetryLoop(ctx context.Context, client *relaytelemetry.Client, logs *logbuffer.Buffer) {
	ticker:=time.NewTicker(time.Minute); defer ticker.Stop(); lastFlush:=time.Time{}
	for {
		gateways, clients:=r.connections()
		metrics := r.host.Sample()
		status := relaytelemetry.Status{
			Name: envOrDefault("IWEBIT_ZTNA_RELAY_NAME", "ztna.iwebit.app"), Version: version,
			StartedAt: r.startedAt, ActiveGateways: gateways, ActiveClients: clients,
			ActiveTunnels: clients, QueuedEvents: logs.Pending(10000),
			CPUPercent: metrics.CPUPercent, MemoryUsedBytes: metrics.MemoryUsedBytes,
			MemoryTotalBytes: metrics.MemoryTotalBytes, DiskUsedBytes: metrics.DiskUsedBytes,
			DiskTotalBytes: metrics.DiskTotalBytes, Load1: metrics.Load1, Load5: metrics.Load5,
			Load15: metrics.Load15, UptimeSeconds: metrics.UptimeSeconds,
			BytesReceived: r.bytesReceived.Load(), BytesSent: r.bytesSent.Load(),
		}
		if err:=client.Status(ctx, status);err!=nil { log.Printf("relay telemetry status failed: %v",err) }
		if lastFlush.IsZero() || time.Since(lastFlush)>=5*time.Minute { if err:=logs.FlushLimited(ctx,50,64*1024,client.Logs);err!=nil{log.Printf("relay telemetry batch failed: %v",err)}else{lastFlush=time.Now()} }
		select { case <-ctx.Done(): return; case <-ticker.C: }
	}
}

func runUpdate() {
	logs:=logbuffer.New(filepath.Join(dataDir(), "runtime-logs.jsonl"))
	report:=func(severity,eventType,message string){ _=logs.Add(logbuffer.Event{Severity:severity,EventType:eventType,Message:message,OccurredAt:time.Now().UTC()}); log.Printf("%s: %s",eventType,message) }
	if !boolEnv("IWEBIT_ZTNA_RELAY_AUTO_UPDATE", true) { return }
	updates.NewBinary(updates.BinaryConfig{Repository:envOrDefault("IWEBIT_ZTNA_GITHUB_REPOSITORY","RDFonseca82/iWebIT_ZTNA"),AssetName:"iwebit-ztna_relay_linux_amd64",ServiceName:"iwebit-ztna-relay",TargetPath:"/usr/local/lib/iwebit-ztna/iwebit-ztna-relay",Version:version,Interval:6*time.Hour,RestartAfter:true,Report:report}).Check(context.Background())
}

func dataDir() string { return envOrDefault("IWEBIT_ZTNA_RELAY_DATA_DIR", "/var/lib/iwebit-ztna-relay") }
func envOrDefault(key, fallback string) string { if value:=strings.TrimSpace(os.Getenv(key));value!=""{return value};return fallback }
func boolEnv(key string, fallback bool) bool { value:=strings.TrimSpace(os.Getenv(key));if value==""{return fallback};parsed,err:=strconv.ParseBool(value);return err==nil&&parsed }

func (r *relay) upgrade(w http.ResponseWriter, req *http.Request) (*websocket.Conn, tunnel.Ticket, error) {
	conn, err := r.upgrader.Upgrade(w, req, nil); if err != nil { return nil, tunnel.Ticket{}, err }
	conn.SetReadLimit(4 * 1024 * 1024)
	_ = conn.SetReadDeadline(time.Now().Add(15*time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(90*time.Second)) })
	var h hello; if err := conn.ReadJSON(&h); err != nil { conn.Close(); return nil, tunnel.Ticket{}, err }
	_ = conn.SetReadDeadline(time.Now().Add(90*time.Second))
	t, err := tunnel.VerifyTicket(h.Ticket, r.key, time.Now()); if err != nil { conn.Close(); return nil, tunnel.Ticket{}, err }
	startKeepalive(conn)
	return conn, t, nil
}

func startKeepalive(conn *websocket.Conn) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		}
	}()
}

func relayOriginAllowed(req *http.Request) bool {
	origin := strings.TrimSpace(req.Header.Get("Origin"))
	return origin == "" || origin == "https://ztna.iwebit.app"
}
func (r *relay) gatewayHandler(w http.ResponseWriter, req *http.Request) {
	conn, ticket, err := r.upgrade(w, req); if err != nil || ticket.Role != "gateway" { if conn != nil { conn.Close() }; return }
	g := &gateway{connector:ticket.ConnectorKey, conn:conn, streams:map[string]*bridge{}}
	r.mu.Lock(); previous:=r.gateways[g.connector]; r.gateways[g.connector]=g; r.mu.Unlock(); if previous != nil { previous.conn.Close() }
	defer func(){ r.mu.Lock(); if r.gateways[g.connector] == g { delete(r.gateways,g.connector) }; r.mu.Unlock(); g.closeAll(errors.New("gateway disconnected")); conn.Close() }()
	for { kind, data, err:=conn.ReadMessage(); if err!=nil{return}; if kind==websocket.TextMessage { var c command; if json.Unmarshal(data,&c)!=nil{continue}; if c.Type=="open_result" { g.mu.Lock(); b:=g.streams[c.StreamID]; g.mu.Unlock(); if b!=nil { if c.OK { b.ready<-nil } else { b.ready<-errors.New(c.Error) } } } } else if kind==websocket.BinaryMessage && len(data)>16 { id:=string(data[:16]); g.mu.Lock(); b:=g.streams[id]; g.mu.Unlock(); if b!=nil {
			payload := data[16:]
			b.touch()
			r.bytesReceived.Add(int64(len(payload)))
			b.clientWrite.Lock()
			_=b.client.WriteMessage(websocket.BinaryMessage, payload)
			b.clientWrite.Unlock()
			r.bytesSent.Add(int64(len(payload)))
		} } }
}
func (r *relay) clientHandler(w http.ResponseWriter, req *http.Request) {
	conn, ticket, err := r.upgrade(w, req); if err != nil || ticket.Role != "client" { if conn != nil { conn.Close() }; return }; defer conn.Close()
	if !r.consume(ticket) { _=conn.WriteJSON(command{Type:"error",Error:"ticket_replayed"}); return }
	r.mu.Lock(); g:=r.gateways[ticket.ConnectorKey]; r.mu.Unlock(); if g==nil { _=conn.WriteJSON(command{Type:"error",Error:"gateway_offline"}); return }
	id:=randomID()
	b:=&bridge{id:id,client:conn,ready:make(chan error,1)}
	b.touch()
	g.mu.Lock(); g.streams[id]=b; g.mu.Unlock(); defer func(){g.mu.Lock();delete(g.streams,id);g.mu.Unlock();g.control(command{Type:"close",StreamID:id})}()
	if err:=g.control(command{Type:"open",StreamID:id,Application:ticket});err!=nil { return }
	select { case err:=<-b.ready: if err!=nil { _=conn.WriteJSON(command{Type:"error",Error:err.Error()});return }; case <-time.After(15*time.Second): _=conn.WriteJSON(command{Type:"error",Error:"gateway_timeout"});return }
	if err:=conn.WriteJSON(command{Type:"ready"});err!=nil{return}
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil { return }
		b.touch()
		if kind == websocket.BinaryMessage {
			r.bytesReceived.Add(int64(len(data)))
			payload := append([]byte(id), data...)
			if g.binary(payload) != nil { return }
			r.bytesSent.Add(int64(len(data)))
		}
	}
}
func (r *relay) consume(ticket tunnel.Ticket) bool { r.mu.Lock();defer r.mu.Unlock();now:=time.Now().Unix();for id,exp:=range r.used{if exp<now{delete(r.used,id)}};if _,exists:=r.used[ticket.ID];exists{return false};r.used[ticket.ID]=ticket.ExpiresAt;return true }
func (g *gateway) control(c command) error { g.write.Lock();defer g.write.Unlock();return g.conn.WriteJSON(c) }
func (g *gateway) binary(data []byte) error { g.write.Lock();defer g.write.Unlock();return g.conn.WriteMessage(websocket.BinaryMessage,data) }
func (g *gateway) closeAll(err error) { g.mu.Lock();defer g.mu.Unlock();for _,b:=range g.streams{select{case b.ready<-err:default:{}};b.client.Close()};g.streams=map[string]*bridge{} }
func randomID() string { b:=make([]byte,12);_,_=rand.Read(b);return base64.RawURLEncoding.EncodeToString(b) }
var _ = context.Background
