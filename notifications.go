package main

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/mail"
	"os"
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
	return sendNotice(ctx, composeNotice(to, "mail_failure", "{account}", account, "{time}", j.Finished.UTC().Format(time.RFC3339), "{job}", j.ID[:12]))
}

// Mail texts live with the panel texts. Every notice is in English, followed by
// the same text in Greek.
func composeNotice(to, key string, values ...string) string {
	text := func(data []byte, name string) string {
		var texts map[string]string
		if err := json.Unmarshal(data, &texts); err != nil {
			panic(err)
		}
		return strings.NewReplacer(append(values, "\n", "\r\n")...).Replace(texts[key+name])
	}
	return "To: " + to + "\r\nSubject: " + mime.BEncoding.Encode("utf-8", text(english, "_subject")) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
		text(english, "_body") + "\r\n\r\n--\r\n\r\n" + text(greek, "_body") + "\r\n"
}

func sendNotice(ctx context.Context, body string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// A file, because a delivery that goes on in the background would keep a pipe open.
	report, err := os.CreateTemp("", "thebackup-mail-")
	if err != nil {
		return err
	}
	defer report.Close()
	if err = os.Remove(report.Name()); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "/usr/sbin/sendmail", "-i", "-t")
	isolate(cmd)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/bin", "LANG=C"}
	cmd.Stdin = strings.NewReader(body)
	cmd.Stdout, cmd.Stderr = report, report
	if err = cmd.Run(); err != nil {
		reason := make([]byte, 300)
		n, _ := report.ReadAt(reason, 0)
		return fmt.Errorf("%w: %s", err, strings.Join(strings.Fields(string(reason[:n])), " "))
	}
	return nil
}
