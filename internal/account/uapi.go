package account

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Use WHM's stdin JSON interface to keep database and FTP credentials
// and SSL keys out of the process list. WHM refuses lists and objects as
// values, see Several.
func (a Account) UAPI(ctx context.Context, module, fn string, params map[string]string, out any) error {
	input := make(map[string]string, len(params)+3)
	maps.Copy(input, params)
	input["cpanel.user"], input["cpanel.module"], input["cpanel.function"] = a.Name, module, fn
	defer clear(input)
	var reply struct {
		Metadata struct {
			Result int
			Reason string
		}
		Data struct{ UAPI answer }
	}
	err := a.ask(ctx, input, &reply, "whmapi1", "--output=json", "--input=json", "uapi_cpanel")
	if errors.Is(err, refuse.Denied) || errors.Is(err, refuse.Invalid) {
		return err
	}
	if err == nil && reply.Metadata.Result != 1 {
		err = fmt.Errorf("%w%s", rejected, reason(reply.Metadata.Reason))
	}
	if err == nil && len(reply.Data.UAPI.Warnings) != 0 && (fn == "set_default_address" || fn == "list_default_address" || fn == "list_filters" || fn == "store_filter" || fn == "delete_filter" || fn == "get_filter") {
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

// FeatureOff is how cPanel refuses a function that the hosting plan leaves out.
// That also applies when an administrator asks for the account.
var FeatureOff = refuse.New(http.StatusConflict, "The hosting plan of this account does not include this cPanel feature. Switch it on in WHM, then try again.")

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
		var first string
		if len(r.Errors) > 0 {
			_ = json.Unmarshal(r.Errors[0], &first)
		}
		if strings.Contains(first, "You do not have the feature") {
			return fmt.Errorf("%w%s (%w)", rejected, reason(first), FeatureOff)
		}
		return fmt.Errorf("%w%s", rejected, reason(first))
	}
	if out != nil && (bytes.Equal(r.Data, []byte("null")) || json.Unmarshal(r.Data, out) != nil) {
		return unreadable
	}
	return nil
}

// reason shortens what cPanel says for the service log, which only root can read.
func reason(text string) string {
	if text = strings.Join(strings.Fields(text), " "); text == "" {
		return ""
	}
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
	if !errors.Is(err, FeatureOff) {
		log.Printf("%s: cannot read the %s: %v", a.Name, what, err)
	}
}

// ask runs a program of cPanel for the account and reads its whole reply.
func (a Account) ask(ctx context.Context, input map[string]string, reply any, program string, args ...string) error {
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
