package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type routeKind string

const (
	defaultAddresses routeKind = "defaultAddresses"
	globalFilters    routeKind = "globalFilters"
	mailboxFilters   routeKind = "mailboxFilters"
	maxRoutingBytes            = 8 << 20
	maxRoutingRules            = 10000
	maxRuleSteps               = 64
)

var routeKinds = []routeKind{defaultAddresses, globalFilters, mailboxFilters}
var (
	routeUnavailable = refuse(http.StatusBadRequest, "cPanel could not verify the mail rules. Check the email features, domains and mailboxes.")
	routeChanged     = refuse(http.StatusConflict, "Mail settings or ownership changed. Review the current rules again.")
	routeUnverified  = errors.New("The last mail rule change could not be verified. Check delivery settings in cPanel before continuing.")
	routePartial     = errors.New("Only some mail rules were restored. Check Activity and review the remaining rules in cPanel.")
	routeRejected    = errors.New("cPanel refused the change. The reviewed mail rules are still in place.")
)

type routeFlags struct{ Defaults, Global, Mailbox bool }

func (k routeKind) valid() bool  { return slices.Contains(routeKinds, k) }
func (k routeKind) file() string { return "thebackup-" + string(k) + ".json" }
func (k routeKind) app() string {
	switch k {
	case defaultAddresses:
		return "default_address"
	case globalFilters:
		return "global_email_filters"
	case mailboxFilters:
		return "email_filters"
	}
	return ""
}
func (g routeFlags) has(k routeKind) bool {
	return k == defaultAddresses && g.Defaults || k == globalFilters && g.Global || k == mailboxFilters && g.Mailbox
}
func (g *routeFlags) set(k routeKind, on bool) {
	switch k {
	case defaultAddresses:
		g.Defaults = on
	case globalFilters:
		g.Global = on
	case mailboxFilters:
		g.Mailbox = on
	}
}
func (t *Tenant) routeAccess(uid uint32, s State, k routeKind) bool {
	return k.valid() && t.permits(uid, string(k), s.MailRules.has(k))
}

type mailPredicate struct{ Part, Match, Opt, Val string }
type mailAction struct{ Action, Dest string }
type mailRoute struct {
	Scope               string
	Method, Destination string          `json:",omitempty"`
	Name                string          `json:",omitempty"`
	Rules               []mailPredicate `json:",omitempty"`
	Actions             []mailAction    `json:",omitempty"`
}
type filterRow struct {
	FilterName string
	Enabled    json.Number
	Actions    []mailAction
	Rules      []mailPredicate
}
type defaultRow struct{ Domain, DefaultAddress string }

// Values are literal, not Exim expressions. Never pass a program, arbitrary
// file name, regex, expansion or unrecognised header to the panel.
func mailLiteral(s string, limit int) bool {
	if s == "" || len(s) > limit || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && !strings.ContainsRune(" _@.!,?+-=:/()[]#%&'", r) {
			return false
		}
	}
	return true
}

var spamNumber = regexp.MustCompile("^-?[0-9]{1,6}$")

func (rule mailPredicate) valid(last bool) bool {
	if last && rule.Opt != "" || !last && rule.Opt != "and" && rule.Opt != "or" || !mailLiteral(rule.Val, 512) {
		return false
	}
	switch rule.Part {
	case "$header_from:", "$header_to:", "$header_subject:", "$reply_address:", "$message_body", "$message_headers", "$h_x-Spam-Bar:", "$h_x-Spam-Score:", "$h_X-Spam-Status:", "$h_List-Id:":
	default:
		return false
	}
	switch rule.Match {
	case "is", "contains", "does not contain", "begins", "does not begin", "ends", "does not end":
		return true
	case "is above", "is not above", "is below", "is not below":
		return rule.Part == "$h_x-Spam-Score:" && spamNumber.MatchString(rule.Val)
	}
	return false
}
func routeAddress(s string) bool {
	return asciiAddress(s) && validMailbox(strings.ToLower(s)) && zoneName(routingDomain(s))
}

// Keep a rejection notice to one literal reason, never an address list.
func rejectionReason(value string) bool {
	return value == "" || mailLiteral(value, 250) && !strings.ContainsAny(value, ",:@/")
}
func (a mailAction) valid() bool {
	switch a.Action {
	case "deliver":
		return routeAddress(a.Dest)
	case "fail":
		return rejectionReason(a.Dest)
	case "finish":
		return a.Dest == ""
	case "save":
		return a.Dest == "/dev/null"
	}
	return false
}
func (r mailRoute) valid(k routeKind, account string) bool {
	if k == defaultAddresses {
		if !zoneName(r.Scope) || r.Name != "" || len(r.Rules)+len(r.Actions) > 0 {
			return false
		}
		switch r.Method {
		case "system", "blackhole":
			return r.Destination == ""
		case "fail":
			return rejectionReason(r.Destination)
		case "fwd":
			return routeAddress(r.Destination)
		}
		return false
	}
	if !(k == globalFilters && r.Scope == account || k == mailboxFilters && mailboxName(r.Scope)) || r.Method != "" || r.Destination != "" || !mailLiteral(r.Name, 128) || strings.ContainsAny(r.Name, "/:") || len(r.Rules) == 0 || len(r.Rules) > maxRuleSteps || len(r.Actions) == 0 || len(r.Actions) > maxRuleSteps {
		return false
	}
	for i, rule := range r.Rules {
		if !rule.valid(i == len(r.Rules)-1) {
			return false
		}
	}
	for _, a := range r.Actions {
		if !a.valid() || a.Action == "deliver" && strings.EqualFold(a.Dest, r.Scope) {
			return false
		}
	}
	return true
}
func (row defaultRow) route(account string) (mailRoute, bool) {
	r := mailRoute{Scope: row.Domain}
	switch value := row.DefaultAddress; {
	case value == account:
		r.Method = "system"
	case value == ":blackhole:":
		r.Method = "blackhole"
	case value == ":fail:":
		r.Method = "fail"
	case strings.HasPrefix(value, ":fail: "):
		r.Method = "fail"
		r.Destination = strings.TrimPrefix(value, ":fail: ")
	case routeAddress(value):
		r.Method = "fwd"
		r.Destination = value
	}
	return r, r.valid(defaultAddresses, account)
}
func (row filterRow) route(k routeKind, account, scope string) (mailRoute, bool) {
	r := mailRoute{Scope: scope, Name: row.FilterName, Rules: slices.Clone(row.Rules), Actions: row.Actions}
	if n := len(r.Rules); n > 0 {
		switch r.Rules[n-1].Opt {
		case "and", "or", "null":
			r.Rules[n-1].Opt = ""
		}
	}
	// store_filter cannot create a disabled rule atomically.
	return r, row.Enabled == "1" && r.valid(k, account)
}

func (r mailRoute) params(k routeKind, account string, undo bool) (string, map[string]string, error) {
	if !r.valid(k, account) {
		return "", nil, invalid
	}
	if k == defaultAddresses {
		args := map[string]string{"domain": r.Scope, "fwdopt": r.Method}
		if r.Method == "fail" {
			args["failmsgs"] = r.Destination
		}
		if r.Method == "fwd" {
			args["fwdemail"] = r.Destination
		}
		return "set_default_address", args, nil
	}
	p := map[string]string{"filtername": r.Name}
	if k == mailboxFilters || undo {
		p["account"] = r.Scope
	}
	if undo {
		return "delete_filter", p, nil
	}
	for i, rule := range r.Rules {
		n := strconv.Itoa(i + 1)
		p["part"+n], p["match"+n], p["val"+n] = rule.Part, rule.Match, rule.Val
		if rule.Opt != "" {
			p["opt"+n] = rule.Opt
		}
	}
	for i, a := range r.Actions {
		n := strconv.Itoa(i + 1)
		p["action"+n] = a.Action
		if a.Dest != "" {
			p["dest"+n] = a.Dest
		}
	}
	return "store_filter", p, nil
}
