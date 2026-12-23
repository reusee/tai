package nets

import (
	"bufio"
	"context"
	"net"
	"net/url"
	"testing"
	"time"
)

func TestGetProxyDialerHTTPConnect(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	requestLine := make(chan string, 1)
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			return
		}
		requestLine <- line
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		<-release
	}()

	getDialer := (Module{}).GetProxyDialer(func() (*url.URL, error) {
		return &url.URL{Scheme: "http", Host: listener.Addr().String()}, nil
	})
	dialer, err := getDialer()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "tcp", "example.com:80")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	select {
	case line := <-requestLine:
		if line != "CONNECT example.com:80 HTTP/1.1\r\n" {
			t.Fatalf("unexpected request line %q", line)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestEstablishHTTPConnectHonorsContextCancellation(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	requestRead := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	go func() {
		reader := bufio.NewReader(server)
		for i := 0; i < 3; i++ {
			if _, err := reader.ReadString('\n'); err != nil {
				return
			}
		}
		close(requestRead)
		<-release
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- establishHTTPConnect(ctx, client, "example.com:80", "")
	}()

	select {
	case <-requestRead:
	case <-time.After(time.Second):
		t.Fatal("proxy request was not written")
	}

	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("expected cancellation to fail the CONNECT handshake")
		}
	case <-time.After(500 * time.Millisecond):
		client.Close()
		server.Close()
		select {
		case <-result:
		case <-time.After(time.Second):
		}
		t.Fatal("CONNECT handshake ignored context cancellation")
	}
}
