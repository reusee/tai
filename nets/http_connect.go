package nets

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

func establishHTTPConnect(ctx context.Context, conn net.Conn, target, authorization string) (err error) {
	if target == "" || strings.ContainsAny(target, "\r\n") {
		return fmt.Errorf("http proxy: invalid target address %q", target)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(dialTimeout)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	watchDone := make(chan struct{})
	stopWatch := context.AfterFunc(ctx, func() {
		conn.Close()
		close(watchDone)
	})
	defer func() {
		if !stopWatch() {
			<-watchDone
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
	}()
	request := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if authorization != "" {
		request += "Proxy-Authorization: " + authorization + "\r\n"
	}
	request += "\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		return err
	}
	var response []byte
	headerEnd := []byte("\r\n\r\n")
	for !bytes.HasSuffix(response, headerEnd) {
		if len(response) >= 16<<10 {
			return fmt.Errorf("http proxy: response headers too large")
		}
		var b [1]byte
		n, err := conn.Read(b[:])
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
		response = append(response, b[0])
	}
	statusLine, _, _ := strings.Cut(string(response), "\r\n")
	parts := strings.SplitN(statusLine, " ", 3)
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "HTTP/") {
		return fmt.Errorf("http proxy: malformed response %q", statusLine)
	}
	if parts[1] != "200" {
		return fmt.Errorf("http proxy: %s", statusLine)
	}
	return conn.SetDeadline(time.Time{})
}
