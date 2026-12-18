package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/hub"
	"probe/internal/server/store"

	"github.com/gorilla/websocket"
)

func TestPublicConnectionCounts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := st.CreateServer("test", "")
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st.AuthBySecret, 2)
	agg := store.NewAggregator(st)
	ready := make(chan struct{}, 1)
	h.SetMetricsHandler(func(id uint64, m protocol.Metrics) {
		agg.Add(id, m)
		agg.FlushAll()
		ready <- struct{}{}
	})
	a := &API{deps: Deps{Store: st, Hub: h}}
	p := newPusher(a)
	mux := http.NewServeMux()
	mux.HandleFunc("/agent", h.HandleWS)
	mux.HandleFunc("/ws", p.handle)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	dial := func(path string) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		return ws
	}
	agent := dial("/agent")
	defer agent.Close()
	send := func(kind protocol.MessageType, data any) {
		t.Helper()
		msg, err := protocol.NewMessage(kind, "", time.Now().Unix(), data)
		if err != nil {
			t.Fatal(err)
		}
		if err := agent.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	send(protocol.TypeAuth, protocol.AuthRequest{Secret: srv.Secret})
	if _, _, err := agent.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	report := func(tcp, udp uint64) {
		t.Helper()
		send(protocol.TypeMetrics, protocol.Metrics{TCPConnCount: tcp, UDPConnCount: udp})
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Fatal("metrics not received")
		}
	}

	// 指针确保真实的零值没有被 omitempty 隐藏。
	type counts struct {
		TCP *uint64 `json:"tcp_conn_count"`
		UDP *uint64 `json:"udp_conn_count"`
	}
	type row struct {
		Metrics counts `json:"metrics"`
	}
	check := func(path string, c counts, tcp, udp uint64) {
		t.Helper()
		if c.TCP == nil || c.UDP == nil || *c.TCP != tcp || *c.UDP != udp {
			t.Fatalf("%s: expected TCP=%d UDP=%d, got %+v", path, tcp, udp, c)
		}
	}
	report(1674, 39)
	ws := dial("/ws")
	defer ws.Close()
	checkLive := func(tcp, udp uint64) {
		t.Helper()
		rr := httptest.NewRecorder()
		a.handlePublicServers(rr, httptest.NewRequest("GET", "/api/public/servers", nil))
		var list []row
		if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list) != 1 {
			t.Fatal(rr.Body.String(), err)
		}
		check("REST", list[0].Metrics, tcp, udp)
		var push struct {
			Data []row `json:"data"`
		}
		if err := ws.ReadJSON(&push); err != nil || len(push.Data) != 1 {
			t.Fatal(push, err)
		}
		check("WS", push.Data[0].Metrics, tcp, udp)
	}
	checkLive(1674, 39)
	rr := httptest.NewRecorder()
	a.handleHistory(rr, httptest.NewRequest("GET", fmt.Sprintf("/api/public/history?server_id=%d", srv.ID), nil))
	var points []counts
	if err := json.Unmarshal(rr.Body.Bytes(), &points); err != nil || len(points) != 1 {
		t.Fatal(rr.Body.String(), err)
	}
	check("history", points[0], 1674, 39)

	report(0, 0)
	p.broadcast()
	checkLive(0, 0)
}
