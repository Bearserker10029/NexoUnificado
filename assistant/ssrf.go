package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var errPrivateEndpoint = errors.New("la URL debe apuntar a un servidor público, no a la red interna")

type ipLookup func(ctx context.Context, host string) ([]netip.Addr, error)

func defaultLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (a *App) validatePublicURL(ctx context.Context, raw string) (string, error) {
	return publicHTTPSURL(ctx, raw, a.lookupIP)
}

func publicHTTPSURL(ctx context.Context, raw string, lookup ipLookup) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parts, err := url.Parse(trimmed)
	if err != nil || parts.Scheme != "https" || parts.Hostname() == "" ||
		parts.User != nil || parts.Fragment != "" || parts.Opaque != "" {
		return "", errors.New("La URL debe usar HTTPS y no incluir credenciales.")
	}
	if lookup == nil {
		lookup = defaultLookup
	}
	addresses, err := lookup(ctx, parts.Hostname())
	if err != nil || len(addresses) == 0 {
		return "", errors.New("No se pudo resolver el servidor indicado.")
	}
	for _, address := range addresses {
		if !isPublicIP(address) {
			return "", errPrivateEndpoint
		}
	}
	return strings.TrimRight(trimmed, "/"), nil
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

func isPublicIP(address netip.Addr) bool {
	if !address.IsValid() {
		return false
	}
	address = address.Unmap()
	if address.IsUnspecified() || address.IsLoopback() || address.IsPrivate() ||
		address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() ||
		address.IsMulticast() || address.IsInterfaceLocalMulticast() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

type safeDialer struct {
	dialer net.Dialer
	lookup ipLookup
}

func (d *safeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	lookup := d.lookup
	if lookup == nil {
		lookup = defaultLookup
	}
	addresses, err := lookup(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, errors.New("no se pudo resolver el servidor")
	}
	for _, address := range addresses {
		if !isPublicIP(address) {
			return nil, errPrivateEndpoint
		}
	}
	var lastErr error
	for _, address := range addresses {
		connection, dialErr := d.dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
		if dialErr == nil {
			return connection, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errors.New("no se pudo conectar con el servidor")
	}
	return nil, lastErr
}

func newSafeHTTPClient(lookup ipLookup, connectTimeout, headerTimeout, totalTimeout time.Duration) *http.Client {
	dialer := &safeDialer{
		dialer: net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second},
		lookup: lookup,
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			MaxIdleConns:          20,
			MaxIdleConnsPerHost:   5,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
			ExpectContinueTimeout: time.Second,
		},
		Timeout:       totalTimeout,
		CheckRedirect: noRedirect,
	}
}

func newPlainHTTPClient(connectTimeout, headerTimeout, totalTimeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:          20,
			MaxIdleConnsPerHost:   5,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
			ExpectContinueTimeout: time.Second,
		},
		Timeout:       totalTimeout,
		CheckRedirect: noRedirect,
	}
}

func describeEndpointError(err error) string {
	if errors.Is(err, errPrivateEndpoint) {
		return "La URL debe apuntar a un servidor público, no a la red interna."
	}
	return fmt.Sprint(err)
}
