package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"os/exec"
	"strings"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/panel"
)

func NotifyFailure(ctx context.Context, to, account string, j job.Job) error {
	if !plan.ValidRecipient(to) || to == "" || !system.Username.MatchString(account) || !system.Digest.MatchString(j.ID) {
		return refuse.Invalid
	}
	// Do not mail paths, configuration, customer content or raw command errors.
	return SendNotice(ctx, ComposeNotice(to, "mail_failure", "{account}", account, "{time}", j.Finished.UTC().Format(time.RFC3339), "{job}", j.ID[:12]))
}

// Mail texts live with the panel texts. Every notice is in English, followed by
// the same text in Greek.
func ComposeNotice(to, key string, values ...string) string {
	text := func(data []byte, name string) string {
		var texts map[string]string
		if err := json.Unmarshal(data, &texts); err != nil {
			panic(err)
		}
		return strings.NewReplacer(append(values, "\n", "\r\n")...).Replace(texts[key+name])
	}
	return "To: " + to + "\r\nSubject: " + mime.BEncoding.Encode("utf-8", text(panel.English, "_subject")) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
		text(panel.English, "_body") + "\r\n\r\n--\r\n\r\n" + text(panel.Greek, "_body") + "\r\n"
}

func SendNotice(ctx context.Context, body string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/sendmail", "-i", "-t")
	system.Isolate(cmd)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/bin", "LANG=C"}
	cmd.Stdin = strings.NewReader(body)
	// A file, because a delivery that goes on in the background would keep a
	// pipe open. A full disk may refuse it. Then only the reason is missing.
	report, unsaved := os.CreateTemp("", "thebackup-mail-")
	if unsaved == nil {
		defer report.Close()
		defer os.Remove(report.Name())
		cmd.Stdout, cmd.Stderr = report, report
	}
	if err := cmd.Run(); err != nil {
		if unsaved != nil {
			return err
		}
		reason := make([]byte, 300)
		n, _ := report.ReadAt(reason, 0)
		return fmt.Errorf("%w: %s", err, strings.Join(strings.Fields(string(reason[:n])), " "))
	}
	return nil
}
