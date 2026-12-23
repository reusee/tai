package nets

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
)

func newHTTPConnectDialer(u *url.URL, forward Dialer) (Dialer, error) {
	if u.Hostname() == "" {
		return nil, fmt.Errorf("http proxy: missing host")
	}
	proxyAddr := u.Host
	if u.Port() == "" {
		proxyAddr = net.JoinHostPort(u.Hostname(), "80")
	}
	var authorization string
	if u.User != nil {
		password, _ := u.User.Password()
		credentials := u.User.Username() + ":" + password
		authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(credentials))
	}
	return DialerFunc(func(ctx context.Context, network, target string) (net.Conn, error) {
		conn, err := forward.DialContext(ctx, network, proxyAddr)
		if err != nil {
			return nil, err
		}
		if err := establishHTTPConnect(ctx, conn, target, authorization); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}), nil
}
