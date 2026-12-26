package moonraker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxResponse = 1 << 20

func local(ip net.IP) bool { return ip.IsPrivate() || ip.IsLoopback() }

// ValidateAddress accepts a host with an optional port, never a full URL.
// Hostnames are checked again at the socket boundary after DNS resolution.
func ValidateAddress(address string) error {
	invalid := fmt.Errorf("expected a LAN printer host with optional port")
	if address == "" || strings.ContainsAny(address, "/?#@%") || strings.HasSuffix(address, ":") {
		return invalid
	}
	u, err := url.Parse("http://" + address)
	if err != nil || u.Hostname() == "" || u.Host != address {
		return invalid
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return invalid
		}
	}
	host := u.Hostname()
	if strings.Contains(host, ":") && !strings.HasPrefix(address, "[") {
		return invalid
	}
	if ip := net.ParseIP(host); ip != nil {
		if !local(ip) {
			return invalid
		}
	} else if strings.ContainsAny(address, "[]") || strings.Contains(host, ":") {
		return invalid
	}
	return nil
}

func checkPeer(_ context.Context, _, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !local(net.ParseIP(host)) {
		return fmt.Errorf("printer address outside local network")
	}
	return nil
}

// Share connections across polls. Never send printer traffic via environment proxies.
var transport = &http.Transport{
	DialContext:            (&net.Dialer{Timeout: 5 * time.Second, ControlContext: checkPeer}).DialContext,
	IdleConnTimeout:        60 * time.Second,
	MaxIdleConns:           128,
	MaxResponseHeaderBytes: 64 << 10,
}

func request(ctx context.Context, method, address, path string, body io.Reader) (*http.Request, error) {
	if err := ValidateAddress(address); err != nil {
		return nil, err
	}
	return http.NewRequestWithContext(ctx, method, "http://"+address+path, body)
}

func execute(req *http.Request, timeout time.Duration, allowCreated bool) ([]byte, error) {
	client := http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	accepted := resp.StatusCode == http.StatusOK || (allowCreated && resp.StatusCode == http.StatusCreated)
	if !accepted {
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return nil, fmt.Errorf("%w: HTTP status %d", ErrRejected, resp.StatusCode)
		}
		return nil, fmt.Errorf("printer HTTP status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponse {
		return nil, fmt.Errorf("printer response exceeds %d bytes", maxResponse)
	}
	return body, nil
}

func get(ctx context.Context, address, path string, timeout time.Duration) ([]byte, error) {
	req, err := request(ctx, http.MethodGet, address, path, nil)
	if err != nil {
		return nil, err
	}
	return execute(req, timeout, false)
}
