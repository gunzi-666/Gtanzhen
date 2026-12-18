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
