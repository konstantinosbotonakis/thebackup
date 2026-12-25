package mfa

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/term"
)

// Keep authentication material out of command arguments, process
// environments and shell history. The caller pipes the JSON request
// on stdin. The code is read separately from the controlling terminal.
func VerificationInput() ([]byte, error) {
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
