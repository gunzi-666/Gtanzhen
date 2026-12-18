package hub

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/store"

	"github.com/gorilla/websocket"
)

// 真实 WebSocket + 临时 SQLite，覆盖旧版无采集器标识的上报和新版跨连接续计。
func TestMoveAgentWithSameSecret(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := st.CreateServer("test", "")
	if err != nil {
		t.Fatal(err)
	}
	h := New(st.AuthBySecret, 2)
	agg := store.NewAggregator(st)
	done := make(chan struct{}, 1)
	h.SetMetricsHandler(func(id uint64, m protocol.Metrics) { agg.Add(id, m); done <- struct{}{} })
	ts := httptest.NewServer(http.HandlerFunc(h.HandleWS))
	defer ts.Close()
	send := func(ws *websocket.Conn, typ protocol.MessageType, payload any) {
		t.Helper()
		msg, err := protocol.NewMessage(typ, "", time.Now().Unix(), payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	connect := func(wantOK bool) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		send(ws, protocol.TypeAuth, protocol.AuthRequest{Secret: s.Secret})
		var msg protocol.Message
		if err := ws.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		var res protocol.AuthResult
		if err := msg.Decode(&res); err != nil || res.OK != wantOK {
			t.Fatalf("auth=%+v err=%v", res, err)
		}
		return ws
	}
	report := func(ws *websocket.Conn, source string, n, want uint64) {
		t.Helper()
		send(ws, protocol.TypeMetrics, protocol.Metrics{NetInTransfer: n, NetOutTransfer: 2 * n, NetCounterID: source})
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("report timed out")
		}
		servers, err := st.ListServers()
		if err != nil || len(servers) != 1 {
			t.Fatal(err)
		}
		if servers[0].TrafficIn != want || servers[0].TrafficOut != want*2 {
			t.Fatalf("got %d / %d, want %d / %d", servers[0].TrafficIn, servers[0].TrafficOut, want, 2*want)
		}
	}
	disconnect := func(ws *websocket.Conn) {
		t.Helper()
		ws.Close()
		for end := time.Now().Add(time.Second); h.IsOnline(s.ID); {
			if time.Now().After(end) {
				t.Fatal("still online")
			}
			time.Sleep(time.Millisecond)
		}
	}
	a := connect(true)
	report(a, "", 10<<30, 0)
	report(a, "", 11<<30, 1<<30)
	connect(false).Close()  // 两个持同一密钥的在线 Agent 不得互踢
	report(a, "", 0, 1<<30) // 临时取不到读数
	report(a, "", 11<<30+1, 1<<30+1)
	disconnect(a)
	b := connect(true)
	report(b, "", 2<<50, 1<<30+1)
	report(b, "", 2<<50+10, 1<<30+11)
	disconnect(b)
	c := connect(true)
	report(c, "new", 0, 1<<30+11)
	report(c, "new", 100, 1<<30+111)
	disconnect(c)
	d := connect(true)
	report(d, "new", 200, 1<<30+211)
	h.ForgetServer(s.ID)
	if _, ok := h.StateOf(s.ID); ok {
		t.Fatal("retained deleted state")
	}
	if _, _, err := d.ReadMessage(); err == nil {
		t.Fatal("deleted agent still connected")
	}
}

func TestStaleSessionIgnored(t *testing.T) {
	h := New(nil, 2)
	old, current := &conn{serverID: 1}, &conn{serverID: 1}
	h.reserve(old)
	h.register(old, "old", "", "")
	h.setHost(old, &protocol.HostInfo{Hostname: "old"})
	h.setMetrics(old, &protocol.Metrics{CPU: 15})
	h.unregister(old)
	h.reserve(current)
	h.register(current, "new", "", "")
	h.setHost(old, &protocol.HostInfo{Hostname: "stale"})
	if h.setMetrics(old, &protocol.Metrics{CPU: 90}) {
		t.Fatal("accepted old metrics")
	}
	h.unregister(old)
	state, _ := h.StateOf(1)
	if !state.Online || state.Name != "new" || state.Host != nil || state.Metrics != nil {
		t.Fatalf("old state leaked: %+v", state)
	}
}

func TestHostIPsOnReconnect(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ips.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := st.CreateServer("test", "")
	if err != nil {
		t.Fatal(err)
	}
	h := New(st.AuthBySecret, 2)
	h.SetConnectHandler(func(id uint64, ip string) {
		if err := st.SaveLastIP(id, ip); err != nil {
			t.Error(err)
		}
	})
	h.SetHostIPHandler(func(id uint64, v4, v6 string) {
		if err := st.SaveHostIPs(id, v4, v6); err != nil {
			t.Error(err)
		}
	})
	reconnect := func(src, report4, report6, want4, want6 string) {
		t.Helper()
		c := &conn{serverID: s.ID}
		if !h.reserve(c) || !h.register(c, "test", "", src) {
			t.Fatal("register")
		}
		h.setHost(c, &protocol.HostInfo{IPv4: report4, IPv6: report6})
		h.unregister(c)
		rows, err := st.ListServers()
		if err != nil || len(rows) != 1 {
			t.Fatal(err, rows)
		}
		got := rows[0]
		if got.LastIP != src || got.LastIPv4 != want4 || got.LastIPv6 != want6 {
			t.Fatalf("stored %q / %q / %q, want %q / %q / %q", got.LastIP, got.LastIPv4, got.LastIPv6, src, want4, want6)
		}
	}
	const src, v4, v6 = "192.0.2.1", "192.0.2.2", "2001:db8::1"
	reconnect(src, v4, v6, v4, v6)
	reconnect(src, v4, "", v4, v6)
	reconnect(src, "", "", v4, v6)
	reconnect(src, "192.0.2.3", "", "192.0.2.3", "")
	reconnect(src, v4, v6, v4, v6)
	reconnect(src, "", "2001:db8::2", "", "2001:db8::2")
	reconnect("192.0.2.4", v4, "", v4, "")
	reconnect("192.0.2.5", "", "", "", "")
}
