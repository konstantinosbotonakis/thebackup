// Package ssl restores website certificates.
package ssl

import (
	"context"
	"crypto/x509"
	"errors"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
)

const UndoLifetime = 24 * time.Hour

var Rejected = errors.New("cPanel did not install the requested certificate")

type Review struct {
	Target, Revision      string
	Names                 []string
	Current               *sslCertificate
	AutoSSL, UndoPossible bool
	Options               []sslOption
}

type History struct {
	Target, After string
	PublicChain   []byte
}

type Plan struct {
	Review   Review
	Site     Site
	Previous []byte
	Material map[string]Material
}

func (p Plan) SelectSSL(choice *job.SSLSelection) (Material, error) {
	if choice == nil || !choice.Confirm {
		return Material{}, refuse.Denied
	}
	if p.Review.Revision != choice.Revision {
		return Material{}, Changed
	}
	m, ok := p.Material[choice.Fingerprint]
	if !ok || len(m.key) == 0 {
		return Material{}, Blocked
	}
	return m, nil
}

func InstallSSL(ctx context.Context, a account.Account, site Site, m Material) (bool, error) {
	// whmapi1 accepts decoded parameter values over JSON stdin. Never put
	// credentials in URLs, process arguments, history, stderr or API results.
	params := map[string]any{"domain": site.Target, "vhost_names": []string{site.Target}, "cert": string(PublicPEM([]*x509.Certificate{m.Leaf}))}
	if len(m.key) > 0 {
		params["key"] = string(m.key)
	}
	if len(m.chain) > 0 {
		params["cabundle"] = string(PublicPEM(m.chain))
	}
	defer clear(params)
	var answer struct {
		Domain, User string
		Warning      []string `json:"warning_domains"`
		Working      []string `json:"working_domains"`
	}
	if err := a.UAPIInput(ctx, "SSL", "install_ssl", params, &answer); err != nil {
		return false, err
	}
	if answer.User != "" && answer.User != a.Name || answer.Domain != "" && !strings.EqualFold(answer.Domain, site.Target) {
		return false, nil
	}
	for _, name := range site.Required {
		if slices.Contains(answer.Warning, name) || len(answer.Working) > 0 && !slices.Contains(answer.Working, name) {
			return false, nil
		}
	}
	return true, nil
}
