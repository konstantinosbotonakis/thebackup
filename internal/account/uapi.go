package account

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Use WHM's stdin JSON interface to keep database and FTP credentials
// and SSL keys out of the process list.
func (a Account) UAPI(ctx context.Context, module, fn string, params map[string]string, out any) error {
	input := make(map[string]any, len(params)+3)
	for key, value := range params {
		input[key] = value
	}
	return a.UAPIInput(ctx, module, fn, input, out)
}

// Some APIs accept several values for one parameter, e.g. DNS record adds.
func (a Account) UAPIInput(ctx context.Context, module, fn string, params map[string]any, out any) error {
	params["cpanel.user"] = a.Name
	params["cpanel.module"] = module
	params["cpanel.function"] = fn
	var reply struct {
		Metadata struct{ Result int }
		Data     struct{ UAPI answer }
	}
	err := a.ask(ctx, params, &reply, "whmapi1", "--output=json", "--input=json", "uapi_cpanel")
	if errors.Is(err, refuse.Denied) || errors.Is(err, refuse.Invalid) {
		return err
	}
	if err == nil && (reply.Metadata.Result != 1 || len(reply.Data.UAPI.Warnings) != 0 && (fn == "set_default_address" || fn == "list_default_address" || fn == "list_filters" || fn == "store_filter" || fn == "delete_filter" || fn == "get_filter")) {
		err = rejected
	}
	if err == nil {
		err = reply.Data.UAPI.read(out)
	}
	if err != nil {
		return fmt.Errorf("WHM %s %s %w", module, fn, err)
	}
	return nil
}

var (
	unavailable = errors.New("is unavailable")
	rejected    = errors.New("rejected the operation")
	unreadable  = errors.New("gave an empty or invalid result")
)

// answer is what a UAPI function returns, whichever way it was called.
type answer struct {
	Status           int
	Errors, Warnings []json.RawMessage
	Data             json.RawMessage
}

func (r answer) read(out any) error {
	if r.Status != 1 || len(r.Errors) != 0 {
		return fmt.Errorf("%w%s", rejected, r.reason())
	}
	if out != nil && (bytes.Equal(r.Data, []byte("null")) || json.Unmarshal(r.Data, out) != nil) {
		return unreadable
	}
	return nil
}

// reason is the first error of cPanel for the service log, which only root can read.
func (r answer) reason() string {
	var text string
	if len(r.Errors) == 0 || json.Unmarshal(r.Errors[0], &text) != nil {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	return ": " + strings.ToValidUTF8(text[:min(len(text), 300)], "")
}

var featureName = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

// HasFeature tells whether the hosting plan of the account includes a feature.
// cPanel answers every such question without an error, so only the value counts.
// It joins alternatives with "||".
func (a Account) HasFeature(ctx context.Context, names string) bool {
	for name := range strings.SplitSeq(names, "||") {
		name = strings.TrimSpace(name)
		var value json.Number
		if featureName.MatchString(name) && a.UAPI(ctx, "Features", "has_feature", map[string]string{"name": name}, &value) == nil && value == "1" {
			return true
		}
	}
	return false
}

// Unread logs why cPanel did not show some settings. A backup of the whole
// account goes on without them, and nobody would learn the reason. A hosting
// plan without the feature is no fault.
func (a Account) Unread(what string, err error) {
	if !strings.Contains(err.Error(), "do not have the feature") {
		log.Printf("%s: cannot read the %s: %v", a.Name, what, err)
	}
}

// ask runs a program of cPanel for the account and reads its whole reply.
func (a Account) ask(ctx context.Context, input map[string]any, reply any, program string, args ...string) error {
	live, _, err := Identify(a.Name)
	if err != nil || live != a.Identity {
		return refuse.Denied
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return refuse.Invalid
	}
	defer clear(payload)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/bin/"+program, args...)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	cmd.Stdin = bytes.NewReader(payload)
	var b system.Bounded
	cmd.Stdout = &b
	system.Isolate(cmd)
	if cmd.Run() != nil {
		return unavailable
	}
	if json.Unmarshal(b.Bytes(), reply) != nil {
		return unreadable
	}
	return nil
}
