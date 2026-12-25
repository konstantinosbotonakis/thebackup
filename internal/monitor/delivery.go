package monitor

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const Config = "monitor-delivery"
const Status = system.DataDir + "/monitor-state"
const monitorHistoryLimit = 100

var Unavailable = refuse.New(http.StatusConflict, "Monitor history and email are paused. Check the private monitor files and restart the service.")
var Changed = refuse.New(http.StatusConflict, "Monitor delivery settings changed. Refresh the monitor before saving.")

type Delivery struct {
	Revision, Email, Frequency string
	HourUTC                    int
	Changed                    time.Time
}

func (d Delivery) Valid() bool {
	if !plan.ValidRecipient(d.Email) || d.HourUTC < 0 || d.HourUTC > 23 {
		return false
	}
	return d.Frequency == "" || d.Email != "" && (d.Frequency == "immediate" || d.Frequency == "daily")
}
func LoadMonitorDelivery(dir string) (Delivery, error) {
	var d Delivery
	file := filepath.Join(dir, Config)
	if err := system.Private(file, false); errors.Is(err, os.ErrNotExist) {
		return d, nil
	} else if err != nil {
		return d, err
	}
	f, err := os.Open(file)
	if err != nil {
		return d, err
	}
	defer f.Close()
	if system.ReadJSON(f, &d) != nil || !d.Valid() || !system.Digest.MatchString(d.Revision) || d.Changed.IsZero() {
		return Delivery{}, refuse.Invalid
	}
	return d, nil
}

func ImportMonitorDelivery(src, dst string) error {
	d, err := LoadMonitorDelivery(src)
	if err != nil || d.Revision == "" {
		return err
	}
	// A replacement host must not start sending mail to an old destination.
	d.Frequency = ""
	d.Revision, d.Changed = system.Token(), time.Now().UTC()
	return system.WriteJSON(filepath.Join(dst, Config), d)
}

type Receipt struct {
	Time             time.Time
	Revision, Status string
	Open, Cleared    int
}

type monitorDay struct {
	Revision string
	Slot     time.Time
	Cleared  int
}
type Journal struct {
	Daily  monitorDay
	Open   map[string]Incident
	Recent []Incident
	Last   Receipt
}

func ReadMonitorJournal(file string) (Journal, error) {
	var j Journal
	if err := system.Private(file, false); errors.Is(err, os.ErrNotExist) {
		return j, nil
	} else if err != nil {
		return j, err
	}
	f, err := os.Open(file)
	if err != nil {
		return j, err
	}
	defer f.Close()
	if system.ReadJSON(f, &j) != nil || len(j.Recent) > monitorHistoryLimit {
		return Journal{}, refuse.Invalid
	}
	return j, nil
}

// Preserve the first breach across restarts. Closing a rule records its
// history whether the job recovered, was paused, or stopped matching.
func (j Journal) Reconcile(v View) (Journal, bool) {
	var cleared []Incident
	for key, issue := range j.Open {
		if current, ok := v.Active[key]; ok {
			current.Notified = issue.Notified
			v.Active[key] = current
		} else {
			issue.Closed = v.Checked
			cleared = append(cleared, issue)
		}
	}
	if maps.Equal(j.Open, v.Active) {
		return j, false
	}
	if len(cleared) > 0 {
		if j.Daily.Revision != "" {
			j.Daily.Cleared += len(cleared)
		}
		slices.SortFunc(cleared, func(a, b Incident) int { return b.Since.Compare(a.Since) })
		j.Recent = slices.Concat(cleared, j.Recent)
		j.Recent = j.Recent[:min(len(j.Recent), monitorHistoryLimit)]
	}
	j.Open = v.Active
	return j, true
}

type Notice struct{ Missing, MissingClones, Running, Waiting, Cleared int }

func (n Notice) Count() int { return n.Missing + n.MissingClones + n.Running + n.Waiting }

// Reserve an alert durably before invoking sendmail. A crash during handoff
// leaves an unconfirmed receipt, never an automatic duplicate submission.
func (j Journal) Reserve(d Delivery, now time.Time) (Journal, Notice) {
	var n Notice
	if d.Frequency == "" || d.Revision == "" || !d.Valid() {
		return j, n
	}
	last := j.Last
	failed := last.Revision == d.Revision && last.Status == "Failed"
	if wait := now.Sub(last.Time); failed && wait >= 0 && wait < 5*time.Minute {
		return j, n
	}
	if d.Frequency == "daily" {
		// A clock that was wrong leaves dates ahead of now. Rather send one
		// message too many than none until that day.
		ahead := now.Add(time.Hour)
		if j.Daily.Revision != d.Revision {
			j.Daily = monitorDay{Revision: d.Revision}
		} else if j.Daily.Slot.After(ahead) {
			j.Daily.Slot = time.Time{}
		}
		if d.Changed.After(ahead) {
			d.Changed = time.Time{}
		}
		slot := now.UTC().Truncate(24 * time.Hour).Add(time.Duration(d.HourUTC) * time.Hour)
		if now.Before(slot) {
			slot = slot.Add(-24 * time.Hour)
		}
		if slot.Before(d.Changed) || !slot.After(j.Daily.Slot) {
			return j, n
		}
		// Record even a quiet slot. Later alerts belong to the next day.
		j.Daily.Slot = slot
		n.Cleared, j.Daily.Cleared = j.Daily.Cleared, 0
	} else {
		j.Daily = monitorDay{}
	}
	for _, issue := range j.Open {
		if d.Frequency == "immediate" && issue.Notified == d.Revision {
			continue
		}
		switch issue.Reason {
		case "missing":
			n.Missing++
		case "missingClone":
			n.MissingClones++
		case "running":
			n.Running++
		case "waiting":
			n.Waiting++
		}
	}
	if n.Count()+n.Cleared == 0 {
		return j, n
	}
	j.Last = Receipt{now.UTC(), d.Revision, "Unconfirmed", n.Count(), n.Cleared}
	j.Open = maps.Clone(j.Open)
	for k, issue := range j.Open {
		issue.Notified = d.Revision
		j.Open[k] = issue
	}
	return j, n
}

func NotifyMonitor(ctx context.Context, to string, n Notice) error {
	if to == "" || !plan.ValidRecipient(to) {
		return refuse.Invalid
	}
	// Only fixed text and counts leave WHM. User names, plan labels, paths,
	// destinations and command output are never part of a notice.
	return SendNotice(ctx, ComposeNotice(to, "mail_monitor", "{missing}", strconv.Itoa(n.Missing), "{clones}", strconv.Itoa(n.MissingClones), "{running}", strconv.Itoa(n.Running), "{waiting}", strconv.Itoa(n.Waiting), "{cleared}", strconv.Itoa(n.Cleared)))
}

type Report struct {
	View
	Delivery                 Delivery
	Recent                   []Incident
	Last                     Receipt
	Sending                  bool
	Unavailable, WriteFailed bool
}
