package access

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const PrivacyFile = "privacy-notices"

var InvalidPrivacy = refuse.New(http.StatusBadRequest, "Use plain text, up to 6,000 UTF-8 bytes per notice.")
var StalePrivacy = refuse.New(http.StatusConflict, "These notices have changed. Refresh and review the current version.")

type ProviderNotices struct {
	Revision  string
	Agreement string
	Policy    string
}
type NoticeReview struct {
	ProviderNotices
	Approval   string     `json:",omitempty"`
	AcceptedAt *time.Time `json:",omitempty"`
}
type NoticeReceipt struct {
	Approval string
	At       time.Time
}

func (p ProviderNotices) Active() bool { return p.Agreement != "" || p.Policy != "" }
func (p ProviderNotices) Valid() bool {
	if !system.Digest.MatchString(p.Revision) {
		return false
	}
	for _, message := range []string{p.Agreement, p.Policy} {
		if len(message) > 6000 || strings.TrimSpace(message) != message || strings.IndexFunc(message, func(r rune) bool {
			return r == utf8.RuneError || r != '\n' && unicode.IsControl(r) || unicode.In(r, unicode.Cf)
		}) >= 0 {
			return false
		}
	}
	return true
}
func LoadNotices(dir string) (ProviderNotices, error) {
	path := filepath.Join(dir, PrivacyFile)
	if err := system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return ProviderNotices{}, nil
	} else if err != nil {
		return ProviderNotices{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return ProviderNotices{}, err
	}
	defer f.Close()
	var p ProviderNotices
	if system.ReadJSON(f, &p) != nil || !p.Valid() {
		return ProviderNotices{}, InvalidPrivacy
	}
	return p, nil
}
func (p ProviderNotices) Review(id account.Identity) NoticeReview {
	return NoticeReview{ProviderNotices: p, Approval: system.ReviewDigest([]any{id, p})}
}
