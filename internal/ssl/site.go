package ssl

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/dns"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var Changed = refuse.New(http.StatusConflict, "the website or certificate changed after review. Compare the certificates again")
var Unverified = errors.New("the SSL installation could not be verified")
var Unavailable = refuse.New(http.StatusBadRequest, "cPanel could not confirm the SSL configuration for this website")
var Blocked = refuse.New(http.StatusBadRequest, "this certificate is not eligible for installation")

type Site struct {
	Target   string
	Current  *sslCertificate
	AutoSSL  bool
	Names    []string
	ip       string
	Required []string `json:"-"`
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

// cPanel's website inventory binds alias and service names to accounts.
// A name in a saved certificate alone never grants installation permission.
func Sites(ctx context.Context, a account.Account) (map[string]Site, error) {
	var owned map[string]bool
	var rows []webName
	if err := system.Together(
		func() (err error) { owned, err = dns.Domains(ctx, a); return },
		func() error {
			if a.UAPI(ctx, "WebVhosts", "list_ssl_capable_domains", map[string]string{"hide_temporary_domains": "1"}, &rows) != nil {
				return Unavailable
			}
			return nil
		},
	); err != nil {
		return nil, err
	}
	return groupSites(owned, rows)
}

func groupSites(domains map[string]bool, rows []webName) (map[string]Site, error) {
	names := map[string]bool{}
	sites := map[string]Site{}
	assigned := map[string]string{}
	for _, row := range rows {
		host, name := strings.ToLower(row.Host), strings.ToLower(row.Domain)
		if !domains[host] || !plan.ZoneName(host) || !plan.ZoneName(name) {
			continue
		}
		if row.Proxy == nil || *row.Proxy < 0 || *row.Proxy > 1 {
			return nil, Unavailable
		}
		if previous := assigned[name]; previous != "" && previous != host {
			return nil, Unavailable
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
		site.Names = plan.Normalized(site.Names)
		site.Required = site.Names
		site.owned = names
		sites[host] = site
	}
	return sites, nil
}

func (s Site) OwnsNames(cert *x509.Certificate) bool {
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

func CurrentSSL(ctx context.Context, a account.Account, target string) (Site, error) {
	var site Site
	var installed []installedSSL
	if err := system.Together(
		func() error {
			sites, err := Sites(ctx, a)
			if err != nil {
				return err
			}
			var ok bool
			if site, ok = sites[target]; !ok {
				return refuse.Denied
			}
			return nil
		},
		func() error {
			if a.UAPI(ctx, "SSL", "installed_hosts", nil, &installed) != nil {
				return Unavailable
			}
			return nil
		},
	); err != nil {
		return Site{}, err
	}
	return site.withInstalled(installed)
}

// withInstalled adds the current certificate. It may be of any kind, because a
// homemade one is a good reason to bring the saved one back.
func (site Site) withInstalled(installed []installedSSL) (Site, error) {
	for _, host := range installed {
		if !strings.EqualFold(host.Servername, site.Target) {
			if slices.ContainsFunc(host.FQDNs, func(n string) bool { return strings.EqualFold(n, site.Target) }) {
				return Site{}, Unavailable
			}
			continue
		}
		if site.Current != nil {
			return Site{}, Unavailable
		}
		block, _ := pem.Decode([]byte(host.PEM))
		if block == nil || block.Type != "CERTIFICATE" {
			return Site{}, Unavailable
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return Site{}, Unavailable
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
				return Site{}, Unavailable
			}
			// The homemade certificate of cPanel names every service as well.
			// Nobody trusts it or an expired one, so losing those names loses
			// nothing.
			if !bytes.Equal(leaf.RawIssuer, leaf.RawSubject) && time.Now().Before(leaf.NotAfter) {
				site.Required = append(site.Required, n)
			}
		}
		site.Required = plan.Normalized(site.Required)
	}
	return site, nil
}

// CanReturnTo tells if an undo could install the current certificate again.
func (s Site) CanReturnTo(chain []*x509.Certificate) bool {
	leaf := chain[0]
	return !leaf.IsCA && s.OwnsNames(leaf) && Coverage(leaf, s.Required) && SupportedSSLKey(leaf.PublicKey)
}

func (s Site) Revision() string {
	return system.ReviewDigest([]any{s.Target, s.Current, s.AutoSSL, s.ip, s.Names, s.Required})
}

// natList holds one "local public" pair per line on a server behind NAT.
const natList = "/var/cpanel/cpnat"

// localHTTPS finds the address of the website on this server. Behind NAT,
// cPanel can name the public address, which only the router has.
func localHTTPS(ip, pairs string) (string, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.IsUnspecified() || addr.IsMulticast() || addr.Zone() != "" {
		return "", Unavailable
	}
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return "", Unavailable
	}
	here := map[netip.Addr]bool{}
	for _, local := range interfaces {
		if network, err := netip.ParsePrefix(local.String()); err == nil {
			here[network.Addr().Unmap()] = true
		}
	}
	candidates := []netip.Addr{addr.Unmap()}
	for line := range strings.Lines(pairs) {
		pair := strings.Fields(line)
		if len(pair) != 2 {
			continue
		}
		local, e1 := netip.ParseAddr(pair[0])
		public, e2 := netip.ParseAddr(pair[1])
		if e1 == nil && e2 == nil && public.Unmap() == addr.Unmap() {
			candidates = append(candidates, local.Unmap())
		}
	}
	for _, candidate := range candidates {
		if here[candidate] {
			return net.JoinHostPort(candidate.String(), "443"), nil
		}
	}
	return "", Unavailable
}

// Dial only a literal address already bound on this server. SNI and the
// trust store verify the website independently of its public DNS or CDN.
func (s Site) Handshake(ctx context.Context) ([]*x509.Certificate, error) {
	if s.Current == nil {
		return nil, Unavailable
	}
	pairs, err := os.ReadFile(natList)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, Unavailable
	}
	addr, err := localHTTPS(s.ip, string(pairs))
	if err != nil {
		return nil, err
	}
	// A website can have many names. Only the first failure ends the check.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var chain []*x509.Certificate
	for _, name := range s.Names {
		dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12}}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, Unverified
		}
		peer := conn.(*tls.Conn).ConnectionState().PeerCertificates
		conn.Close()
		if len(peer) == 0 || ID(peer[0].Raw) != s.Current.Fingerprint {
			return nil, Unverified
		}
		if name == s.Target {
			chain = peer
		}
	}
	if len(chain) == 0 {
		return nil, Unavailable
	}
	return chain, nil
}
