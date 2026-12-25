// Package panel holds the pages: their scripts, styles and texts.
package panel

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"strings"

	"thebackup/internal/system"
)

//go:embed index.html
var layout string

//go:embed style.css
var css string

//go:embed text.js
var textScript string

//go:embed i18n/el.json
var Greek []byte

//go:embed i18n/en.json
var English []byte

//go:embed i18n/service.el.json
var greekService []byte

//go:embed app.js
var javascript string

//go:embed security.js
var securityScript string

//go:embed privacy.js
var privacyScript string

//go:embed reseller.js
var resellerScript string

//go:embed plans.js
var planScript string

//go:embed account-history.js
var accountHistoryScript string

//go:embed deleted.js
var deletedScript string

//go:embed orphan.js
var orphanScript string

//go:embed reassignment.js
var reassignmentScript string

//go:embed account-recovery.js
var accountRecoveryScript string

//go:embed recovery.js
var recoveryScript string

//go:embed hooks.js
var hookScript string

//go:embed conditions.js
var conditionScript string

//go:embed monitor.js
var monitorScript string

//go:embed queue.js
var queueScript string

//go:embed activity.js
var activityScript string

//go:embed dns.js
var dnsScript string

//go:embed cron.js
var cronScript string

//go:embed ssl.js
var sslScript string

//go:embed mailboxes.js
var mailboxScript string

//go:embed ftp.js
var ftpScript string

//go:embed database-users.js
var databaseUsersScript string

//go:embed database-switch.js
var databaseSwitchScript string

//go:embed database-rules.js
var databaseScript string

//go:embed filters.js
var filtersScript string

//go:embed clone.js
var cloneScript string

//go:embed groups.js
var groupsScript string

//go:embed mail-rules.js
var mailRuleScript string

//go:embed forwarders.js
var forwardScript string

//go:embed archives.js
var archiveScript string

//go:embed storage.js
var storageScript string

//go:embed home.js
var homeScript string

//go:embed story.js
var storyScript string

//go:embed bringback.js
var bringBackScript string

//go:embed choose.js
var chooseScript string

//go:embed customer.js
var customerScript string

//go:embed location.js
var locationScript string

//go:embed icon.svg
var icon []byte

// English is the default. The page carries one language, and the service keeps
// writing its messages in English.
func Page(nonce, lang string) string {
	texts, service := English, []byte("{}")
	if lang == "el" {
		texts, service = Greek, greekService
	} else {
		lang = "en"
	}
	return strings.NewReplacer("@lang", lang, "@texts", script(texts), "@service", script(service), "@nonce", nonce, "@icon", base64.StdEncoding.EncodeToString(icon), "@version", system.Version, "@style", tight(css), "@app", tight(textScript, javascript, securityScript, privacyScript, resellerScript, planScript, accountHistoryScript, orphanScript, deletedScript, reassignmentScript, accountRecoveryScript, recoveryScript, conditionScript, hookScript, monitorScript, queueScript, activityScript, dnsScript, cronScript, sslScript, ftpScript, mailboxScript, databaseScript, databaseUsersScript, databaseSwitchScript, filtersScript, groupsScript, cloneScript, mailRuleScript, forwardScript, archiveScript, storageScript, locationScript, homeScript, storyScript, bringBackScript, chooseScript, customerScript)).Replace(layout)
}

// The files stay easy to read. Without indentation and comments the page is a
// tenth smaller, and it is sent again on every visit.
func tight(files ...string) string {
	var out strings.Builder
	for _, file := range files {
		for line := range strings.Lines(file) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "//") {
				out.WriteString(line + "\n")
			}
		}
	}
	return out.String()
}

func script(data []byte) string {
	var safe bytes.Buffer
	json.HTMLEscape(&safe, data)
	return safe.String()
}
