package main

import (
	"context"
	"fmt"
	"net/mail"
	"os/exec"
	"strings"
	"time"
)

func validRecipient(to string) bool {
	if to == "" {
		return true
	}
	if len(to) > 254 || strings.ContainsAny(to, "\r\n\x00") || strings.HasPrefix(to, "-") {
		return false
	}
	address, err := mail.ParseAddress(to)
	return err == nil && address.Address == to && address.Name == ""
}

func notifyFailure(ctx context.Context, to, account string, j Job) error {
	if !validRecipient(to) || to == "" || !username.MatchString(account) || !digest.MatchString(j.ID) {
		return invalid
	}
	// Do not mail paths, configuration, customer content or raw command errors.
	return sendNotice(ctx, fmt.Sprintf("To: %s\r\nSubject: TheBackup needs attention for %s\r\n\r\nAn operation for %s did not finish cleanly at %s.\r\nOpen Activity in WHM to review job %s.\r\n", to, account, account, j.Finished.UTC().Format(time.RFC3339), j.ID[:12]))
}

func sendNotice(ctx context.Context, body string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/sendmail", "-i", "-t")
	isolate(cmd)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/bin", "LANG=C"}
	cmd.Stdin = strings.NewReader(body)
	return cmd.Run()
}
