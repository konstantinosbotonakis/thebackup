package account

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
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
	live, _, err := Identify(a.Name)
	if err != nil || live != a.Identity {
		return refuse.Denied
	}
	params["cpanel.user"] = a.Name
	params["cpanel.module"] = module
	params["cpanel.function"] = fn
	payload, err := json.Marshal(params)
	if err != nil {
		return refuse.Invalid
	}
	defer clear(payload)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/bin/whmapi1", "--output=json", "--input=json", "uapi_cpanel")
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	cmd.Stdin = bytes.NewReader(payload)
	var b system.Bounded
	cmd.Stdout = &b
	system.Isolate(cmd)
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("WHM %s %s unavailable", module, fn)
	}
	var reply struct {
		Metadata struct{ Result int }
		Data     struct {
			UAPI struct {
				Status   int
				Errors   []json.RawMessage
				Warnings []json.RawMessage
				Data     json.RawMessage
			}
		}
	}
	if err = json.Unmarshal(b.Bytes(), &reply); err != nil || reply.Metadata.Result != 1 || reply.Data.UAPI.Status != 1 || len(reply.Data.UAPI.Errors) != 0 || len(reply.Data.UAPI.Warnings) != 0 && (fn == "set_default_address" || fn == "list_default_address" || fn == "list_filters" || fn == "store_filter" || fn == "delete_filter" || fn == "get_filter") {
		return fmt.Errorf("WHM %s %s rejected the operation", module, fn)
	}
	if out != nil {
		if bytes.Equal(reply.Data.UAPI.Data, []byte("null")) {
			return fmt.Errorf("empty WHM %s %s result", module, fn)
		}
		if err = json.Unmarshal(reply.Data.UAPI.Data, out); err != nil {
			return fmt.Errorf("invalid WHM %s %s result", module, fn)
		}
	}
	return nil
}
