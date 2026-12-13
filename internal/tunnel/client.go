package tunnel

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
)

type ClientTicket struct { RelayURL string; Ticket string }
type Endpoint struct { ApplicationID int; Name string; Protocol string; Address string }
type ClientManager struct { listeners []net.Listener; close sync.Once }
func (m *ClientManager) Close() { m.close.Do(func(){for _,listener:=range m.listeners{_ = listener.Close()}}) }

// StartClient exposes approved TCP applications only on loopback. The client
// obtains a one-use Portal ticket for every new local connection, after MFA.
func StartClient(ctx context.Context, applications []map[string]any, ticket func(context.Context,int)(ClientTicket,error)) (*ClientManager, []Endpoint, error) {
	manager:=&ClientManager{}; endpoints:=[]Endpoint{}
	for _, app:=range applications { id,ok:=number(app["IdZtnaApplication"]); if !ok||id<1{continue}; protocol,_:=app["Protocol"].(string); if !supported(protocol){continue}; name,_:=app["Name"].(string); listener,err:=net.Listen("tcp","127.0.0.1:0");if err!=nil{manager.Close();return nil,nil,err}; manager.listeners=append(manager.listeners,listener); endpoints=append(endpoints,Endpoint{ApplicationID:id,Name:name,Protocol:protocol,Address:listener.Addr().String()}); go acceptLoop(ctx,listener,id,ticket) }
	return manager,endpoints,nil
}
func supported(protocol string) bool { protocol=strings.ToLower(protocol);return protocol=="tcp"||protocol=="http"||protocol=="https" }
func acceptLoop(ctx context.Context, listener net.Listener, appID int, ticket func(context.Context,int)(ClientTicket,error)) { for { local,err:=listener.Accept();if err!=nil{return};go bridgeClient(ctx,local,appID,ticket) } }
func bridgeClient(ctx context.Context, local net.Conn, appID int, ticket func(context.Context,int)(ClientTicket,error)) { defer local.Close(); issued,err:=ticket(ctx,appID);if err!=nil{return}; ws,_,err:=websocket.DefaultDialer.DialContext(ctx,strings.TrimRight(issued.RelayURL,"/")+"/v1/client",nil);if err!=nil{return};defer ws.Close();if ws.WriteJSON(relayHello{Type:"client_hello",Ticket:issued.Ticket})!=nil{return};_,data,err:=ws.ReadMessage();if err!=nil{return};var ready relayCommand;if json.Unmarshal(data,&ready)!=nil||ready.Type!="ready"{return};var write sync.Mutex;done:=make(chan struct{});go func(){defer close(done);buffer:=make([]byte,32*1024);for{n,e:=local.Read(buffer);if n>0{write.Lock();e=ws.WriteMessage(websocket.BinaryMessage,buffer[:n]);write.Unlock()};if e!=nil{return}}}();for{kind,data,e:=ws.ReadMessage();if e!=nil{return};if kind==websocket.BinaryMessage{if _,e=local.Write(data);e!=nil{return}};select{case<-done:return;default:} } }
var _ = strconv.Itoa
