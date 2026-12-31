package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

const (
	loopbackListenAddr = "127.0.0.1"
	anyListenAddr      = "0.0.0.0"
)

// ListenHost is the address the main listener binds. TSFLOW_LISTEN_ADDR
// wins. Without it tsflow stays on loopback, unless header mode trusts a
// proxy that is not on loopback, so callers from other hosts must come
// through that proxy.
func (c *Config) ListenHost() string {
	if host := strings.TrimSpace(c.ListenAddr); host != "" {
		if addr, err := parseListenAddr(host); err == nil {
			return addr
		}
		return host
	}
	v4, v6 := c.trustedLoopback()
	if c.Access.Enabled && c.Access.Mode == AccessModeHeader {
		for _, p := range c.Access.TrustedPrefixes {
			if !p.Addr().Unmap().IsLoopback() {
				return anyListenAddr
			}
		}
	}
	if v6 && !v4 {
		return "::1"
	}
	return loopbackListenAddr
}

// trustedLoopback reports which loopback families header mode trusts.
func (c *Config) trustedLoopback() (v4, v6 bool) {
	if !c.Access.Enabled || c.Access.Mode != AccessModeHeader {
		return false, false
	}
	for _, p := range c.Access.TrustedPrefixes {
		if a := p.Addr().Unmap(); a.IsLoopback() {
			v4 = v4 || a.Is4()
			v6 = v6 || a.Is6()
		}
	}
	return v4, v6
}

// ExtraListenAddress is the IPv6 loopback address to serve beside
// 127.0.0.1 when header mode trusts proxies on both and no address is set.
func (c *Config) ExtraListenAddress(port string) string {
	if v4, v6 := c.trustedLoopback(); v4 && v6 && strings.TrimSpace(c.ListenAddr) == "" && c.ListenHost() == loopbackListenAddr {
		return net.JoinHostPort("::1", port)
	}
	return ""
}

// ExposureWarning describes an open server reachable from other hosts.
func (c *Config) ExposureWarning() string {
	if !c.ExposedWithoutAuth() {
		return ""
	}
	if c.TsnetServe {
		return "access control is off, so anyone on the tailnet who can reach tsflow can read all of its data. Set TSFLOW_ACCESS_CAPABILITY to limit access."
	}
	return fmt.Sprintf("access control is off, so anyone who can reach tsflow on %s can read all of its data. Keep the port private, or put an authenticating proxy in front and set TSFLOW_ACCESS_MODE=header.", c.ListenAddress(c.Port))
}

// ListenAddress is ListenHost joined with port.
func (c *Config) ListenAddress(port string) string {
	return net.JoinHostPort(c.ListenHost(), port)
}

// ExposedWithoutAuth reports whether the main listener accepts callers
// from other hosts without identifying them.
func (c *Config) ExposedWithoutAuth() bool {
	if c.Access.Enabled {
		return false
	}
	return c.TsnetServe || !isLoopbackHost(c.ListenHost())
}

// ChecksHost reports whether requests must name an accepted Host. An open
// server always checks, so a web page cannot reach it through DNS
// rebinding. A server that authenticates callers checks only when
// TSFLOW_ALLOWED_HOSTS is set.
func (c *Config) ChecksHost() bool {
	return len(c.AllowedHosts) > 0 || !c.Access.Enabled
}

func parseListenAddr(raw string) (string, error) {
	host := strings.TrimSpace(raw)
	if strings.EqualFold(host, "localhost") {
		return loopbackListenAddr, nil
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", fmt.Errorf("TSFLOW_LISTEN_ADDR must be an IP address such as 127.0.0.1 or 0.0.0.0, without a port; got %q", raw)
	}
	return addr.String(), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

func (c *Config) validateListen() error {
	if strings.TrimSpace(c.ListenAddr) != "" {
		if _, err := parseListenAddr(c.ListenAddr); err != nil {
			return err
		}
	}
	hosts, err := parseAllowedHosts(c.AllowedHostsRaw)
	if err != nil {
		return err
	}
	c.AllowedHosts = hosts
	for i, origin := range c.AllowedCORSOrigins {
		origin = strings.TrimSuffix(origin, "/")
		c.AllowedCORSOrigins[i] = origin
		if !exactOrigin(origin) {
			return fmt.Errorf("ALLOWED_CORS_ORIGINS: %q is not an exact origin such as https://app.example.com; wildcards and patterns are not accepted", origin)
		}
	}
	return nil
}

func exactOrigin(origin string) bool {
	if strings.ContainsAny(origin, "*\\?#@ ") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.HasPrefix(origin, u.Scheme+"://") {
		return false
	}
	return u.Hostname() != "" && u.Path == "" && origin == u.Scheme+"://"+u.Host
}

var allowedHostPattern = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)

// parseAllowedHosts reads a comma-separated list of bare hostnames. A
// value with no names is an error, so a typo cannot pass unnoticed.
func parseAllowedHosts(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var hosts []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		host := strings.TrimSuffix(strings.ToLower(part), ".")
		if !allowedHostPattern.MatchString(host) {
			return nil, fmt.Errorf("TSFLOW_ALLOWED_HOSTS: %q is not a hostname such as tsflow.example.com", part)
		}
		hosts = append(hosts, host)
	}
	if len(hosts) == 0 {
		return nil, errors.New("TSFLOW_ALLOWED_HOSTS lists no hostnames")
	}
	return hosts, nil
}
