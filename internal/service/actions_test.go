package service

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/testkit"
)

// Everything a customer or reseller can start. Add an action here only after
// checking what its handler does for a stranger, a neighbour and a reseller.
var forAccounts = strings.Fields(`
	list status backup cancel browse compare copy download downloadArchive previewFiles fileReview applyFiles undoFiles
	mailboxes prepareMail mailReview mailMessages restoreMail mailboxReview restoreMailbox undoMailbox
	forwardReview restoreForwarders forwardUndoReview undoForwarders routingReview restoreMailRules routingUndoReview undoMailRules
	databases downloadDatabase restoreDatabase databaseSwapReview restoreDatabaseInPlace databaseUndoReview undoDatabase
	databaseUsers dbUserReview restoreDBUser dbUserUndoReview undoDBUser
	zones dnsReview restoreDNS undoDNS cronReview restoreCron undoCron sslSites sslReview restoreSSL undoSSL ftpReview restoreFTP undoFTP`)

func TestActionAudience(t *testing.T) {
	table := new(Service).routes()
	var open, closed []string
	for name := range table.actions {
		switch steps := table.stepsOf(name); {
		case steps["onlyAdministrator"] && name != "savePrivacy":
			closed = append(closed, name)
		case !steps["onlyAdministrator"] && !slices.Contains(forEverybody, name):
			open = append(open, name)
		}
	}
	slices.Sort(open)
	slices.Sort(closed)
	if want := slices.Sorted(slices.Values(forAccounts)); !slices.Equal(open, want) {
		t.Fatalf("actions for accounts changed:\n got %v\nwant %v", open, want)
	}
	if want := slices.Sorted(slices.Values(forAdministrator)); !slices.Equal(closed, want) {
		t.Fatalf("actions for the administrator changed:\n got %v\nwant %v", closed, want)
	}
	// 1001 is the account itself, 4242 has nothing to do with it.
	s := entryService()
	for _, uid := range []uint32{1001, 4242} {
		file := socketOf(t, s, uid)
		for _, address := range []string{"/", "/accounts/alice/", "/accounts/bob/"} {
			for name := range table.actions {
				if strings.HasPrefix(name, "mfa") {
					continue
				}
				if status, _, body := raw(t, file, post(address+name, "{}")); status != 403 {
					t.Errorf("%s%s for user %d: %d %s", address, name, uid, status, body)
				}
			}
		}
	}
}

// Every request passes all steps, in this order.
func TestRouteSteps(t *testing.T) {
	order := []string{"read", "known", "verified", "informed", "onlyAdministrator", "reaches", "inUse", "mayBrowse", "reading"}
	for _, route := range new(Service).routes().router.Routes() {
		var steps []string
		for _, name := range route.Middleware {
			steps = append(steps, name[strings.LastIndex(name, ".")+1:])
		}
		sorted := slices.SortedFunc(slices.Values(steps), func(a, b string) int { return slices.Index(order, a) - slices.Index(order, b) })
		if !slices.Equal(steps, sorted) || len(steps) < 2 || steps[0] != "read" || steps[1] != "known" {
			t.Errorf("%s: %v", route.URI, steps)
		}
		name := route.URI[strings.LastIndex(route.URI, "/")+1:]
		switch {
		case strings.HasPrefix(name, "mfa"):
		case !slices.Contains(steps, "verified"), !slices.Contains(steps, "informed") && !slices.Contains([]string{"privacy", "acceptPrivacy", "savePrivacy"}, name):
			t.Errorf("%s skips a step: %v", route.URI, steps)
		}
		if !slices.Equal(route.Methods, []string{"POST"}) {
			t.Errorf("%s answers %v", route.URI, route.Methods)
		}
	}
}

// pageCall finds the end of a call and its arguments in a page.
func pageCall(text string) []string {
	var args []string
	depth, start, quote := 0, 0, byte(0)
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case strings.IndexByte("([{", c) >= 0:
			depth++
		case c == ',' && depth == 0:
			args, start = append(args, strings.TrimSpace(text[start:i])), i+1
		case strings.IndexByte(")]}", c) >= 0:
			if depth--; depth < 0 {
				return append(args, strings.TrimSpace(text[start:i]))
			}
		}
	}
	return args
}

var plainName = regexp.MustCompile(`^[A-Za-z]\w*$`)

// pageFields lists the fields of an object in a page. A name stands for the
// last object that was given to it. known is false when that is not enough.
func pageFields(before, object string) (fields []string, known bool) {
	if plainName.MatchString(object) {
		at := regexp.MustCompile(`(?:const|let)\s+`+object+`\s*=\s*\{`).FindAllStringIndex(before, -1)
		if at == nil {
			return nil, false
		}
		end := at[len(at)-1][1]
		return pageFields(before[:end], "{"+strings.Join(pageCall(before[end:]), ",")+"}")
	}
	if !strings.HasPrefix(object, "{") {
		return nil, object == ""
	}
	known = true
	for _, part := range pageCall(object[1:]) {
		name, _, _ := strings.Cut(part, ":")
		if spread, ok := strings.CutPrefix(part, "..."); ok {
			more, all := pageFields(before, spread)
			fields, known = append(fields, more...), known && all
		} else if name = strings.TrimSpace(name); plainName.MatchString(name) {
			fields = append(fields, name)
		}
	}
	return fields, known
}

// The pages must not ask for something that the service does not know, and
// every field must mean something to its action. The service ignores a field
// of another action, so a mistake would stay unnoticed.
func TestPagesUseKnownActions(t *testing.T) {
	files, err := filepath.Glob("../../panel/*.js")
	testkit.Must(t, err)
	table := new(Service).routes()
	call := regexp.MustCompile(`\b(?:api|submit|confirmTask)\(\s*"([a-zA-Z]+)"`)
	used, complete, partly := map[string]bool{}, 0, 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		testkit.Must(t, err)
		text := string(data)
		for _, m := range call.FindAllStringSubmatchIndex(text, -1) {
			name := text[m[2]:m[3]]
			used[name] = true
			a := table.actions[name]
			if a == nil {
				t.Errorf("%s asks for %s", file, name)
				continue
			}
			args := pageCall(text[m[2]-1:])
			if len(args) < 2 {
				continue
			}
			fields, known := pageFields(text[:m[0]], args[1])
			if known {
				complete++
			} else {
				partly++
			}
			for _, field := range fields {
				_, own := a.input.FieldByName(field)
				_, shared := reflect.TypeFor[common]().FieldByName(field)
				if !own && !shared {
					t.Errorf("%s: %s does not know the field %s", file, name, field)
				}
			}
		}
	}
	if len(used) < 60 || complete < 80 || partly > 40 {
		t.Fatal("the search no longer finds the calls", len(used), complete, partly)
	}
}
