package mail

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

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
)

const (
	maxRoutingBytes = 8 << 20
	maxRoutingRules = 10000
	maxRuleSteps    = 64
)

var (
	RouteUnavailable = refuse.New(http.StatusBadRequest, "cPanel could not verify the mail rules. Check the email features, domains and mailboxes.")
	RouteChanged     = refuse.New(http.StatusConflict, "Mail settings or ownership changed. Review the current rules again.")
	RouteUnverified  = errors.New("The last mail rule change could not be verified. Check delivery settings in cPanel before continuing.")
	RoutePartial     = errors.New("Only some mail rules were restored. Check Activity and review the remaining rules in cPanel.")
	RouteRejected    = errors.New("cPanel refused the change. The reviewed mail rules are still in place.")
)

func App(k plan.RouteKind) string {
	switch k {
	case plan.DefaultAddresses:
		return "default_address"
	case plan.GlobalFilters:
		return "global_email_filters"
	case plan.MailboxFilters:
		return "email_filters"
	}
	return ""
}
func Has(g plan.RouteFlags, k plan.RouteKind) bool {
	return k == plan.DefaultAddresses && g.Defaults || k == plan.GlobalFilters && g.Global || k == plan.MailboxFilters && g.Mailbox
}

type Predicate struct{ Part, Match, Opt, Val string }
type Action struct{ Action, Dest string }
type Route struct {
	Scope               string
	Method, Destination string      `json:",omitempty"`
	Name                string      `json:",omitempty"`
	Rules               []Predicate `json:",omitempty"`
	Actions             []Action    `json:",omitempty"`
}
type FilterRow struct {
	FilterName string
	Enabled    json.Number
	Actions    []Action
	Rules      []Predicate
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

func (rule Predicate) valid(last bool) bool {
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
	return asciiAddress(s) && ValidMailbox(strings.ToLower(s)) && plan.ZoneName(RoutingDomain(s))
}

// Keep a rejection notice to one literal reason, never an address list.
func rejectionReason(value string) bool {
	return value == "" || mailLiteral(value, 250) && !strings.ContainsAny(value, ",:@/")
}
func (a Action) Valid() bool {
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
func (r Route) Valid(k plan.RouteKind, account string) bool {
	if k == plan.DefaultAddresses {
		if !plan.ZoneName(r.Scope) || r.Name != "" || len(r.Rules)+len(r.Actions) > 0 {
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
	if !(k == plan.GlobalFilters && r.Scope == account || k == plan.MailboxFilters && MailboxName(r.Scope)) || r.Method != "" || r.Destination != "" || !mailLiteral(r.Name, 128) || strings.ContainsAny(r.Name, "/:") || len(r.Rules) == 0 || len(r.Rules) > maxRuleSteps || len(r.Actions) == 0 || len(r.Actions) > maxRuleSteps {
		return false
	}
	for i, rule := range r.Rules {
		if !rule.valid(i == len(r.Rules)-1) {
			return false
		}
	}
	for _, a := range r.Actions {
		if !a.Valid() || a.Action == "deliver" && strings.EqualFold(a.Dest, r.Scope) {
			return false
		}
	}
	return true
}
func (row defaultRow) route(account string) (Route, bool) {
	r := Route{Scope: row.Domain}
	// The mail server also accepts these instructions between quotation marks.
	value := row.DefaultAddress
	if inner, ok := strings.CutPrefix(value, `":`); ok && strings.HasSuffix(inner, `"`) {
		value = ":" + strings.TrimSuffix(inner, `"`)
	}
	switch {
	case value == account:
		r.Method = "system"
	case value == ":blackhole:":
		r.Method = "blackhole"
	case strings.HasPrefix(value, ":fail:"):
		r.Method = "fail"
		r.Destination = strings.TrimSpace(strings.TrimPrefix(value, ":fail:"))
	case routeAddress(value):
		r.Method = "fwd"
		r.Destination = value
	}
	return r, r.Valid(plan.DefaultAddresses, account)
}
func (row FilterRow) route(k plan.RouteKind, account, scope string) (Route, bool) {
	r := Route{Scope: scope, Name: row.FilterName, Rules: slices.Clone(row.Rules), Actions: row.Actions}
	if n := len(r.Rules); n > 0 {
		switch r.Rules[n-1].Opt {
		case "and", "or", "null":
			r.Rules[n-1].Opt = ""
		}
	}
	// store_filter cannot create a disabled rule atomically.
	return r, row.Enabled == "1" && r.Valid(k, account)
}

func (r Route) Params(k plan.RouteKind, account string, undo bool) (string, map[string]string, error) {
	if !r.Valid(k, account) {
		return "", nil, refuse.Invalid
	}
	if k == plan.DefaultAddresses {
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
	if k == plan.MailboxFilters || undo {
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
