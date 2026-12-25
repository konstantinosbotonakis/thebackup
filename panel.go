package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

//go:embed panel/index.html
var layout string

//go:embed panel/style.css
var css string

//go:embed panel/text.js
var textScript string

//go:embed panel/i18n/el.json
var greek []byte

//go:embed panel/i18n/en.json
var english []byte

//go:embed panel/i18n/service.el.json
var greekService []byte

//go:embed panel/app.js
var javascript string

//go:embed panel/security.js
var securityScript string

//go:embed panel/privacy.js
var privacyScript string

//go:embed panel/reseller.js
var resellerScript string

//go:embed panel/plans.js
var planScript string

//go:embed panel/account-history.js
var accountHistoryScript string

//go:embed panel/deleted.js
var deletedScript string

//go:embed panel/orphan.js
var orphanScript string

//go:embed panel/reassignment.js
var reassignmentScript string

//go:embed panel/account-recovery.js
var accountRecoveryScript string

//go:embed panel/recovery.js
var recoveryScript string

//go:embed panel/hooks.js
var hookScript string

//go:embed panel/conditions.js
var conditionScript string

//go:embed panel/monitor.js
var monitorScript string

//go:embed panel/queue.js
var queueScript string

//go:embed panel/activity.js
var activityScript string

//go:embed panel/dns.js
var dnsScript string

//go:embed panel/cron.js
var cronScript string

//go:embed panel/ssl.js
var sslScript string

//go:embed panel/mailboxes.js
var mailboxScript string

//go:embed panel/ftp.js
var ftpScript string

//go:embed panel/database-users.js
var databaseUsersScript string

//go:embed panel/database-switch.js
var databaseSwitchScript string

//go:embed panel/database-rules.js
var databaseScript string

//go:embed panel/filters.js
var filtersScript string

//go:embed panel/clone.js
var cloneScript string

//go:embed panel/groups.js
var groupsScript string

//go:embed panel/mail-rules.js
var mailRuleScript string

//go:embed panel/forwarders.js
var forwardScript string

//go:embed panel/archives.js
var archiveScript string

//go:embed panel/storage.js
var storageScript string

//go:embed panel/home.js
var homeScript string

//go:embed panel/story.js
var storyScript string

//go:embed panel/bringback.js
var bringBackScript string

//go:embed panel/choose.js
var chooseScript string

//go:embed panel/customer.js
var customerScript string

//go:embed panel/location.js
var locationScript string

//go:embed brand/icon.svg
var icon []byte

// English is the default. The page carries one language, and the service keeps
// writing its messages in English.
func page(nonce, lang string) string {
	texts, service := english, []byte("{}")
	if lang == "el" {
		texts, service = greek, greekService
	} else {
		lang = "en"
	}
	return strings.NewReplacer("@lang", lang, "@texts", script(texts), "@service", script(service), "@nonce", nonce, "@icon", base64.StdEncoding.EncodeToString(icon), "@version", version, "@style", css, "@app", strings.Join([]string{textScript, javascript, securityScript, privacyScript, resellerScript, planScript, accountHistoryScript, orphanScript, deletedScript, reassignmentScript, accountRecoveryScript, recoveryScript, conditionScript, hookScript, monitorScript, queueScript, activityScript, dnsScript, cronScript, sslScript, ftpScript, mailboxScript, databaseScript, databaseUsersScript, databaseSwitchScript, filtersScript, groupsScript, cloneScript, mailRuleScript, forwardScript, archiveScript, storageScript, locationScript, homeScript, storyScript, bringBackScript, chooseScript, customerScript}, "\n")).Replace(layout)
}

func script(data []byte) string {
	var safe bytes.Buffer
	json.HTMLEscape(&safe, data)
	return safe.String()
}

func panel(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	nonce := token()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; img-src data:; connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'self'")
	if r.Method == "GET" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, page(nonce, r.URL.Query().Get("lang")))
		return
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if r.Method != "POST" || err != nil || origin.Scheme != "https" || origin.Host == "" || origin.Host != r.Host || origin.User != nil || origin.Path != "" {
		http.Error(w, "Invalid origin", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	var body io.Reader = r.Body
	switch r.Header.Get("Content-Type") {
	case "application/json":
		if r.Header.Get("X-TheBackup") != "1" {
			http.Error(w, "Missing request header", 403)
			return
		}
	case "application/x-www-form-urlencoded":
		if err = r.ParseForm(); err != nil {
			http.Error(w, "Invalid form", 400)
			return
		}
		q := Request{Action: "fetch", Account: r.PostForm.Get("account"), ID: r.PostForm.Get("id"), Session: r.PostForm.Get("session")}
		if h := r.PostForm.Get("history"); h != "" {
			q.Action, q.HistoryID, q.Target, q.Approval, q.Path = "historyDownload", h, r.PostForm.Get("copy"), r.PostForm.Get("approval"), r.PostForm.Get("path")
		}
		b, _ := json.Marshal(q)
		body = bytes.NewReader(b)
	default:
		http.Error(w, "Invalid content type", 415)
		return
	}
	// Only a digest of the CGI host and authenticated path reaches the
	// daemon. Never forward a browser-supplied transport identifier.
	panelID := reviewDigest([]string{r.Host, r.URL.Path})
	resp, err := call(r.Context(), body, panelID)
	if err != nil {
		http.Error(w, "The backup service is unavailable.", 503)
		return
	}
	defer resp.Body.Close()
	// A download submitted from an older tab must render the current
	// acknowledgement flow without presenting a raw API response.
	if resp.StatusCode == http.StatusPreconditionRequired && r.Header.Get("Content-Type") == "application/x-www-form-urlencoded" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(resp.StatusCode)
		io.WriteString(w, page(nonce, r.URL.Query().Get("lang")))
		return
	}
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Disposition", "Content-Security-Policy"} {
		if v := resp.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
