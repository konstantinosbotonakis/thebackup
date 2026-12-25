package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

var sslChanged = refuse(http.StatusConflict, "the website or certificate changed after review. Compare the certificates again")
var sslUnverified = errors.New("the SSL installation could not be verified")
var sslUnavailable = refuse(http.StatusBadRequest, "cPanel could not confirm the SSL configuration for this website")
var sslBlocked = refuse(http.StatusBadRequest, "this certificate is not eligible for installation")

type sslSite struct {
	Target   string
	Current  *sslCertificate
	AutoSSL  bool
	Names    []string
	ip       string
	required []string
	owned    map[string]bool
}

type webName struct {
	Domain string
	Host   string `json:"vhost_name"`
	Proxy  *int   `json:"is_proxy"`
}

type installedSSL struct {
	Servername, IP string
	FQDNs          []string
	PEM            string `json:"certificate_text"`
	Certificate    struct {
		AutoSSL int `json:"is_autossl"`
	}
}

func (t *Tenant) sslAccess(uid uint32, s State) bool {
	return t.permits(uid, "ssl", s.SSLRecovery)
}

func (t *Tenant) authorizeSSL(ctx context.Context, uid uint32) error {
	if !t.sslAccess(uid, t.view()) {
		return denied
	}
	if uid != 0 {
		if err := t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": "sslinstall"}, nil); err != nil {
			return denied
		}
	}
	return nil
}

// cPanel's website inventory binds alias and service names to accounts.
// A name in a saved certificate alone never grants installation permission.
func (a Account) sslSites(ctx context.Context) (map[string]sslSite, error) {
	owned, err := a.dnsDomains(ctx)
	if err != nil {
		return nil, err
	}
	var rows []webName
	if err = a.uapi(ctx, "WebVhosts", "list_ssl_capable_domains", map[string]string{"hide_temporary_domains": "1"}, &rows); err != nil {
		return nil, sslUnavailable
	}
	return groupSites(owned, rows)
}

func groupSites(domains map[string]bool, rows []webName) (map[string]sslSite, error) {
	names := map[string]bool{}
	sites := map[string]sslSite{}
	assigned := map[string]string{}
	for _, row := range rows {
		host, name := strings.ToLower(row.Host), strings.ToLower(row.Domain)
		if !domains[host] || !zoneName(host) || !zoneName(name) {
			continue
		}
		if row.Proxy == nil || *row.Proxy < 0 || *row.Proxy > 1 {
			return nil, sslUnavailable
		}
		if previous := assigned[name]; previous != "" && previous != host {
			return nil, sslUnavailable
		}
		assigned[name] = host
		names[name] = true
		if *row.Proxy == 1 {
			continue
		}
		site := sites[host]
		site.Target = host
		site.Names = append(site.Names, name)
		sites[host] = site
	}
	for host, site := range sites {
		if !slices.Contains(site.Names, host) {
			delete(sites, host)
			continue
		}
		site.Names = normalized(site.Names)
		site.required = site.Names
		site.owned = names
		sites[host] = site
	}
	return sites, nil
}

func (s sslSite) ownsNames(cert *x509.Certificate) bool {
	if len(cert.DNSNames) == 0 || len(cert.EmailAddresses)+len(cert.IPAddresses)+len(cert.URIs) != 0 {
		return false
	}
	for _, name := range cert.DNSNames {
		if !s.owned[strings.TrimPrefix(strings.ToLower(name), "*.")] {
			return false
		}
	}
	return true
}

func (a Account) currentSSL(ctx context.Context, target string) (sslSite, error) {
	sites, err := a.sslSites(ctx)
	if err != nil {
		return sslSite{}, err
	}
	site, ok := sites[target]
	if !ok {
		return sslSite{}, denied
	}
	var installed []installedSSL
	if err = a.uapi(ctx, "SSL", "installed_hosts", nil, &installed); err != nil {
		return sslSite{}, sslUnavailable
	}
	for _, host := range installed {
		if !strings.EqualFold(host.Servername, target) {
			if slices.ContainsFunc(host.FQDNs, func(n string) bool { return strings.EqualFold(n, target) }) {
				return sslSite{}, sslUnavailable
			}
			continue
		}
		if site.Current != nil {
			return sslSite{}, sslUnavailable
		}
		block, _ := pem.Decode([]byte(host.PEM))
		if block == nil || block.Type != "CERTIFICATE" {
			return sslSite{}, sslUnavailable
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil || leaf.IsCA {
			return sslSite{}, sslUnavailable
		}
		info := sslDetails(leaf)
		// Older certificates may contain domains that no longer belong here.
		info.Names = slices.DeleteFunc(info.Names, func(n string) bool { return !site.owned[strings.TrimPrefix(strings.ToLower(n), "*.")] })
		site.Current = &info
		site.AutoSSL = host.Certificate.AutoSSL == 1
		site.ip = host.IP
		for _, fqdn := range host.FQDNs {
			n := strings.ToLower(fqdn)
			if leaf.VerifyHostname(n) != nil {
				continue
			}
			if !site.owned[n] {
				return sslSite{}, sslUnavailable
			}
			site.required = append(site.required, n)
		}
		site.required = normalized(site.required)
	}
	return site, nil
}

func (s sslSite) revision() string {
	return reviewDigest([]any{s.Target, s.Current, s.AutoSSL, s.ip, s.Names, s.required})
}

func localHTTPS(ip string) (string, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.IsUnspecified() || addr.IsMulticast() || addr.Zone() != "" {
		return "", sslUnavailable
	}
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return "", sslUnavailable
	}
	for _, local := range interfaces {
		network, err := netip.ParsePrefix(local.String())
		if err == nil && network.Addr().Unmap() == addr.Unmap() {
			return net.JoinHostPort(addr.String(), "443"), nil
		}
	}
	return "", sslUnavailable
}

// Dial only a literal address already bound on this server. SNI and the
// trust store verify the website independently of its public DNS or CDN.
func (s sslSite) handshake(ctx context.Context) ([]*x509.Certificate, error) {
	if s.Current == nil {
		return nil, sslUnavailable
	}
	addr, err := localHTTPS(s.ip)
	if err != nil {
		return nil, err
	}
	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var chain []*x509.Certificate
	for _, name := range s.Names {
		dialer := tls.Dialer{Config: &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12}}
		conn, err := dialer.DialContext(timeout, "tcp", addr)
		if err != nil {
			return nil, sslUnverified
		}
		peer := conn.(*tls.Conn).ConnectionState().PeerCertificates
		conn.Close()
		if len(peer) == 0 || sslID(peer[0].Raw) != s.Current.Fingerprint {
			return nil, sslUnverified
		}
		if name == s.Target {
			chain = peer
		}
	}
	if len(chain) == 0 {
		return nil, sslUnavailable
	}
	return chain, nil
}
