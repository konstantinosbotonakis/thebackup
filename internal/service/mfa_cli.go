package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
)

func ControlBody(args []string) (io.Reader, error) {
	if len(args) == 0 {
		return os.Stdin, nil
	}
	interactive := len(args) == 1 && args[0] == "--verify"
	pipe := len(args) == 2 && args[0] == "--code-fd" && args[1] == "3"
	if !interactive && !pipe {
		return nil, refuse.Invalid
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	if err != nil || len(raw) > maxRequest {
		return nil, refuse.Invalid
	}
	// Find a mistake before the person types a code that works only once.
	q, rest := address(raw)
	var own common
	if new(Service).routes().check(rest) != nil || json.Unmarshal(rest, &own) != nil || q.Action == "" || strings.HasPrefix(q.Action, "mfa") || own.Auth != nil || q.Session != "" {
		return nil, refuse.Invalid
	}
	var code []byte
	if interactive {
		code, err = mfa.VerificationInput()
	} else {
		f := os.NewFile(3, "verification input")
		if f == nil {
			return nil, refuse.Invalid
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || st.Mode()&os.ModeNamedPipe == 0 {
			return nil, errors.New("pass a private pipe on file descriptor 3")
		}
		code, err = io.ReadAll(io.LimitReader(f, 42))
	}
	defer clear(code)
	code = bytes.TrimSpace(code)
	if err != nil || len(code) == 0 || len(code) > 40 {
		return nil, refuse.Invalid
	}
	for _, ch := range code {
		if ch != '-' && (ch < '0' || ch > '9') && (ch < 'A' || ch > 'Z') && (ch < 'a' || ch > 'z') {
			return nil, refuse.Invalid
		}
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return nil, refuse.Invalid
	}
	body["Auth"], err = json.Marshal(mfa.Input{Code: string(code)})
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	return bytes.NewReader(encoded), err
}
