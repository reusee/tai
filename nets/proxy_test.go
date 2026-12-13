package nets

import (
	"net"
	"net/url"
	"testing"

	"golang.org/x/net/proxy"
)

func TestProxyAddrHandleRequiresArgument(t *testing.T) {
	if _, _, err := (ProxyAddr("")).Handle("-proxy", nil); err == nil {
		t.Fatal("expected a missing proxy argument to return an error")
	}
}

type dialOnlyDialer struct{}

func (dialOnlyDialer) Dial(string, string) (net.Conn, error) {
	return nil, nil
}

func TestGetProxyDialerRejectsContextUnawareDialer(t *testing.T) {
	const scheme = "tai-test-dial-only"
	proxy.RegisterDialerType(scheme, func(*url.URL, proxy.Dialer) (proxy.Dialer, error) {
		return dialOnlyDialer{}, nil
	})
	getDialer := (Module{}).GetProxyDialer(func() (*url.URL, error) {
		return &url.URL{Scheme: scheme, Host: "localhost"}, nil
	})
	if _, err := getDialer(); err == nil {
		t.Fatal("expected a context-unaware proxy dialer to return an error")
	}
}
