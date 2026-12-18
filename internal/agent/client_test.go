package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"probe/internal/protocol"

	"github.com/gorilla/websocket"
)

func TestTaskResultFitsWebSocketAfterEscaping(t *testing.T) {
	for _, ch := range []string{"a", "\x00"} {
		result := protocol.TaskResult{TaskID: "id", Output: strings.Repeat(ch, maxOutputBytes)}
		data, err := marshalMessage(protocol.TypeTaskResult, result.TaskID, result)
		if err != nil || len(data) > maxMessageBytes {
			t.Fatalf("encoded %d bytes, err=%v", len(data), err)
		}
		var msg protocol.Message
		var got protocol.TaskResult
		if unmarshal(data, &msg) != nil || msg.Decode(&got) != nil {
			t.Fatal("invalid task result")
		}
		if ch == "a" && got.Output != result.Output {
			t.Fatal("ordinary output should fit unchanged")
		}
		if ch == "\x00" && !strings.HasSuffix(got.Output, truncationNotice) {
			t.Fatal("missing truncation notice")
		}
	}
}

func TestAgentLimitsAuthResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var upgrader websocket.Upgrader
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		if _, _, err := ws.ReadMessage(); err != nil {
			t.Error(err)
			return
		}
		_ = ws.WriteMessage(websocket.TextMessage, make([]byte, maxMessageBytes+1))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := NewClient(Config{Server: "ws" + strings.TrimPrefix(srv.URL, "http")})
	if err := c.connectOnce(ctx); !errors.Is(err, websocket.ErrReadLimit) {
		t.Fatalf("unexpected auth error: %v", err)
	}
}

func TestPanelURLTransport(t *testing.T) {
	for _, v := range []string{"ws://127.0.0.1:8008/api/agent", "ws://[::1]:8008/", "ws://localhost/", "wss://example.invalid/"} {
		if err := ValidateServerURL(v, false); err != nil {
			t.Error(v, err)
		}
	}
	for _, v := range []string{"http://localhost", "wss://", "wss://example.invalid/#bad", "ws://user@127.0.0.1"} {
		if ValidateServerURL(v, false) == nil {
			t.Error("accepted", v)
		}
	}
	// 跨机明文只提示不拦截，否则按 ws:// 装机的老节点升级后会起不来。
	if err := ValidateServerURL("ws://example.invalid/", false); err != nil {
		t.Error(err)
	}
	if !InsecureServerURL("ws://example.invalid/") || InsecureServerURL("ws://127.0.0.1:8008/api/agent") ||
		InsecureServerURL("wss://example.invalid/") {
		t.Error("insecure detection mismatch")
	}
}

func TestTaskLimitRespondsWithoutQueueing(t *testing.T) {
	replies := make(chan protocol.TaskResult, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var upgrader websocket.Upgrader
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		var msg protocol.Message
		if err := ws.ReadJSON(&msg); err != nil {
			t.Error(err)
			return
		}
		var res protocol.TaskResult
		if err := msg.Decode(&res); err != nil {
			t.Error(err)
			return
		}
		replies <- res
	}))
	defer srv.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	client := NewClient(Config{})
	for range maxConcurrentTasks {
		client.taskSlots <- struct{}{}
	}
	s := clientSession{Client: client, conn: ws}
	msg, err := protocol.NewMessage(protocol.TypeTaskDispatch, "t", time.Now().Unix(), protocol.TaskDispatch{TaskID: "t", Type: protocol.TaskTCPing})
	if err != nil {
		t.Fatal(err)
	}
	s.handle(t.Context(), msg)
	select {
	case res := <-replies:
		if res.Success || res.TaskID != "t" || res.Error != "agent task limit reached" {
			t.Fatalf("unexpected result: %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request queued")
	}
}

func TestSignedTaskBoundToLiveSession(t *testing.T) {
	task := protocol.TaskDispatch{TaskSession: "previous", TaskID: "test", Type: protocol.TaskUpgrade, Nonce: "fixture", SignTs: time.Now().Unix(), Timeout: 5}
	task.Sign = protocol.SignTask("fixture", task)
	session := clientSession{Client: NewClient(Config{Secret: "fixture", DisableUpgrade: true}), taskSession: "current"}
	if res := session.runTask(t.Context(), task); res.Error != "task session mismatch" {
		t.Fatal("accepted another connection's task")
	}
	task.TaskSession = "current"
	if res := session.runTask(t.Context(), task); !strings.Contains(res.Error, "invalid task signature") {
		t.Fatal("signature must cover connection")
	}
	task.Sign = protocol.SignTask("fixture", task)
	if res := session.runTask(t.Context(), task); !strings.Contains(res.Error, "disabled") {
		t.Fatal("correct session did not reach upgrade policy")
	}
}
