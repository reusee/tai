package nets

import (
	"fmt"
	"net/url"
	"os"
	"sync"

	"cuelang.org/go/cue"
	"github.com/reusee/tai/configs"
	"github.com/reusee/tai/flags"
	"github.com/reusee/tai/modes"
	"golang.org/x/net/proxy"
)

type ProxyAddr string

var _ flags.Flag = ProxyAddr("")

func (p ProxyAddr) Handle(key string, args []string) (newDef any, remainArgs []string, err error) {
	if len(args) == 0 {
		return nil, nil, fmt.Errorf("expecting string argument, got empty")
	}
	ret := ProxyAddr(args[0])
	return &ret, args[1:], nil
}

func (p ProxyAddr) Keys() map[string]string {
	return map[string]string{
		"-proxy": "set proxy address",
	}
}

var _ configs.Config = ProxyAddr("")

func (p ProxyAddr) ConfigPaths() []string {
	return []string{
		"proxy",
		"proxy_addr",
		"proxy_address",
		"http_proxy",
		"socks_proxy",
	}
}

func (p ProxyAddr) HandleConfig(path string, values []*cue.Value) (any, error) {
	return configs.DecodeConfig[ProxyAddr](values)
}

func (Module) ProxyAddr(
	mode modes.Mode,
) (ret ProxyAddr) {
	if mode == modes.ModeDevelopment {
		return ""
	}
	for _, env := range []string{"ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy", "SOCKS_PROXY", "socks_proxy"} {
		if v := os.Getenv(env); v != "" {
			return ProxyAddr(v)
		}
	}
	return ""
}

type GetProxyURL func() (*url.URL, error)

func (Module) GetProxyURL(
	proxyAddr ProxyAddr,
) GetProxyURL {
	return sync.OnceValues(func() (*url.URL, error) {
		if proxyAddr == "" {
			return nil, nil
		}
		u, err := url.Parse(string(proxyAddr))
		if err != nil {
			return nil, err
		}
		if u.Scheme == "socks" {
			u.Scheme = "socks5"
		}
		return u, nil
	})
}

type GetProxyDialer func() (Dialer, error)

const TheoryOfHTTPProxy = `
HTTP proxy URLs are supported because HTTP_PROXY and proxy configuration
accept them. A CONNECT tunnel is established by the dialer, which honors
dialing deadlines and context cancellation. Cancellation aborts only an
unfinished handshake; a successfully established tunnel is not closed by
later cancellation. The dialer preserves target data sent with the proxy
response. URL credentials authenticate to the proxy. Other schemes retain
proxy.FromURL behavior.
`

func (Module) GetProxyDialer(
	getURL GetProxyURL,
) GetProxyDialer {
	forward := newDirectDialer()
	direct := Dialer(&forward)
	return sync.OnceValues(func() (Dialer, error) {
		u, err := getURL()
		if err != nil {
			return nil, err
		}
		if u != nil {
			if u.Scheme == "http" {
				return newHTTPConnectDialer(u, direct)
			}
			var proxyDialer proxy.Dialer
			proxyDialer, err = proxy.FromURL(u, direct)
			if err != nil {
				return nil, err
			}
			dialer, ok := proxyDialer.(Dialer)
			if !ok {
				return nil, fmt.Errorf("proxy scheme %q does not support context-aware dialing", u.Scheme)
			}
			return dialer, nil
		}
		return direct, nil
	})
}
