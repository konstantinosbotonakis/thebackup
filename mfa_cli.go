package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// Keep authentication material out of command arguments, process
// environments and shell history. The caller pipes the JSON request
// on stdin. The code is read separately from the controlling terminal.
func verificationInput() ([]byte, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.New("verification requires a terminal or --code-fd 3")
	}
	defer tty.Close()
	fmt.Fprint(tty, "Authenticator or recovery code: ")
	code, err := term.ReadPassword(int(tty.Fd()))
	fmt.Fprintln(tty)
	return code, err
}

func controlBody(args []string) (io.Reader, error) {
	if len(args) == 0 {
		return os.Stdin, nil
	}
	interactive := len(args) == 1 && args[0] == "--verify"
	pipe := len(args) == 2 && args[0] == "--code-fd" && args[1] == "3"
	if !interactive && !pipe {
		return nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 16385))
	if err != nil || len(raw) > 16384 {
		return nil, invalid
	}
	var q Request
	if readJSON(bytes.NewReader(raw), &q) != nil || strings.HasPrefix(q.Action, "mfa") || q.Auth != nil || q.Session != "" {
		return nil, invalid
	}
	var code []byte
	if interactive {
		code, err = verificationInput()
	} else {
		f := os.NewFile(3, "verification input")
		if f == nil {
			return nil, invalid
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
		return nil, invalid
	}
	for _, ch := range code {
		if ch != '-' && (ch < '0' || ch > '9') && (ch < 'A' || ch > 'Z') && (ch < 'a' || ch > 'z') {
			return nil, invalid
		}
	}
	var body map[string]json.RawMessage
	if q.Action == "" || json.Unmarshal(raw, &body) != nil {
		return nil, invalid
	}
	body["Auth"], err = json.Marshal(factorInput{Code: string(code)})
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	return bytes.NewReader(encoded), err
}
