package alert

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"
)

// 仅监听本机回环地址，发送方使用虚构的测试账号。
func localSMTP(t *testing.T, timeout time.Duration, anonymous bool) (*textproto.Conn, <-chan error) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	cfg := emailConfig{
		Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port,
		Username: "test@example.invalid", Password: "mock", To: "a@example.invalid, b@example.invalid",
	}
	if anonymous {
		cfg.From = cfg.Username
		cfg.Username, cfg.Password = "", ""
	}
	done := make(chan error, 1)
	go func() { done <- cfg.send("alert", "body", timeout) }()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return textproto.NewConn(conn), done
}

func TestSMTPTimeout(t *testing.T) {
	_, done := localSMTP(t, 250*time.Millisecond, false) // 对端接受连接后不发欢迎语
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected deadline, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SMTP did not time out")
	}
}

func TestSMTPDelivery(t *testing.T) {
	t.Run("authenticated", func(t *testing.T) { testDelivery(t, false) })
	t.Run("anonymous", func(t *testing.T) { testDelivery(t, true) })
}

func testDelivery(t *testing.T, anonymous bool) {
	t.Helper()
	server, done := localSMTP(t, 3*time.Second, anonymous)
	expect := func(reply, want string) {
		t.Helper()
		if err := server.PrintfLine("%s", reply); err != nil {
			t.Fatal(err)
		}
		if got, err := server.ReadLine(); err != nil || got != want {
			t.Fatalf("expected %q, got %q, err=%v", want, got, err)
		}
	}
	expect("220 localhost", "EHLO localhost")
	if anonymous {
		expect("250 localhost", "MAIL FROM:<test@example.invalid>")
	} else {
		expect("250-localhost\r\n250 AUTH PLAIN", "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00test@example.invalid\x00mock")))
		expect("235 OK", "MAIL FROM:<test@example.invalid>")
	}
	expect("250 OK", "RCPT TO:<a@example.invalid>")
	expect("250 OK", "RCPT TO:<b@example.invalid>")
	expect("250 OK", "DATA")
	if err := server.PrintfLine("354 OK"); err != nil {
		t.Fatal(err)
	}
	body, err := server.ReadDotBytes()
	if err != nil || !strings.Contains(string(body), "Subject: alert\n") || !strings.HasSuffix(string(body), "\n\nbody\n") {
		t.Fatalf("unexpected SMTP body %q, err=%v", body, err)
	}
	expect("250 OK", "QUIT")
	if err := server.PrintfLine("221 Bye"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPStartTLSRequiredWhenAdvertised(t *testing.T) {
	server, done := localSMTP(t, 3*time.Second, false)
	server.PrintfLine("220 localhost")
	if got, err := server.ReadLine(); err != nil || got != "EHLO localhost" {
		t.Fatalf("expected EHLO, got %q, err=%v", got, err)
	}
	server.PrintfLine("250-localhost\r\n250-STARTTLS\r\n250 AUTH PLAIN")
	if got, err := server.ReadLine(); err != nil || got != "STARTTLS" {
		t.Fatalf("expected STARTTLS before AUTH, got %q, err=%v", got, err)
	}
	server.PrintfLine("454 TLS unavailable")
	var smtpErr *textproto.Error
	if err := <-done; !errors.As(err, &smtpErr) || smtpErr.Code != 454 {
		t.Fatalf("expected TLS failure, got %v", err)
	}
}

func TestSMTPRejectMissingAuth(t *testing.T) {
	server, done := localSMTP(t, 3*time.Second, false)
	server.PrintfLine("220 localhost")
	if _, err := server.ReadLine(); err != nil {
		t.Fatal(err)
	}
	server.PrintfLine("250 localhost")
	if err := <-done; err == nil || !strings.Contains(err.Error(), "AUTH") {
		t.Fatalf("expected missing AUTH error, got %v", err)
	}
}

func TestSMTPImplicitTLS(t *testing.T) {
	// 无需绑定真实 465 端口。模拟服务端在发送欢迎语前等待 ClientHello。
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	deadline := time.Now().Add(3 * time.Second)
	client.SetDeadline(deadline)
	server.SetDeadline(deadline)
	cfg := emailConfig{Host: "smtp.example.invalid", Port: 465}
	done := make(chan error, 1)
	go func() {
		_, err := cfg.smtpClient(client)
		done <- err
	}()
	rejected := errors.New("mock rejection")
	peer := tls.Server(server, &tls.Config{
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if hello.ServerName != cfg.Host {
				t.Errorf("unexpected server name %q", hello.ServerName)
			}
			return nil, rejected
		},
	})
	if err := peer.Handshake(); !errors.Is(err, rejected) {
		t.Fatalf("expected TLS ClientHello, got %v", err)
	}
	if err := <-done; err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected TLS error, got %v", err)
	}
}
