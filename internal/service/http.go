package service

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type peerKey struct{}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	uid, ok := r.Context().Value(peerKey{}).(uint32)
	if !ok || r.Method != "POST" || r.URL.Path != "/" {
		http.Error(w, "Access denied", 403)
		return
	}
	var q Request
	if err := system.ReadJSON(http.MaxBytesReader(w, r.Body, 16384), &q); err != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	if s.pilot != nil && !s.pilot.permits(uid, q) {
		http.Error(w, "This pilot covers only its own accounts and a shorter list of actions.", 403)
		return
	}
	// Authentication covers both transports, notices and download forms.
	client := "cli"
	if id := r.Header.Get("X-TheBackup-Panel"); id != "" {
		if !system.Digest.MatchString(id) {
			http.Error(w, "Invalid client", 400)
			return
		}
		client = id
	}
	auth, lease, err := s.factorAccess(q, uid, client, time.Now())
	if auth == nil && lease != nil && q.Auth != nil {
		defer s.factors.end(lease)
	}
	q.Auth, q.Session, q.lease = nil, "", lease
	if err == nil && auth != nil {
		w.Header().Set("Content-Type", "application/json")
		if auth.Challenge {
			w.WriteHeader(http.StatusPreconditionRequired)
		}
		json.NewEncoder(w).Encode(struct{ Security *mfa.View }{auth})
		return
	}
	var res Result
	if err == nil {
		res, err = s.privacyAccess(q, uid)
	}
	if err == nil && res.Privacy == nil && (q.Action == "fetch" || q.Action == "historyDownload") {
		t := s.registry()[q.Account]
		if t == nil || t.storageRepo().Role(uid) == "" {
			http.Error(w, "Access denied", 403)
			return
		}
		grant := t.grantStamp(uid)
		var file *os.File
		var name string
		if q.Action == "historyDownload" {
			if uid != 0 {
				http.Error(w, "Access denied", 403)
				return
			}
			_, file, name, err = s.historyRead(r.Context(), t, q, uid)
		} else {
			file, name, err = t.download(q.ID, uid, time.Now())
		}
		if err != nil {
			http.Error(w, "Download unavailable", 404)
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		if info, err := file.Stat(); err == nil {
			w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
		}
		var payload io.Reader = file
		if uid != 0 {
			payload = &accountReader{source: file, tenant: t, uid: uid, stamp: grant}
		}
		if lease != nil {
			payload = mfa.ProtectedStream{Source: payload, Lease: lease}
		}
		if _, err := io.Copy(w, payload); err != nil {
			log.Print("download interrupted")
		}
		return
	}
	if err == nil && res.Privacy == nil {
		res, err = s.dispatch(r.Context(), q, uid)
	}
	if lease != nil && !lease.Live(time.Now()) {
		http.Error(w, "Session ended. Refresh to continue.", 403)
		return
	}
	if err != nil {
		if review, ok := err.(*access.ConditionReview); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			json.NewEncoder(w).Encode(review)
			return
		}
		if failure, ok := err.(*storage.LocationFailure); ok {
			http.Error(w, failure.Error(), 400)
			return
		}
		if known, ok := err.(*refuse.Refusal); ok {
			http.Error(w, known.Text, known.Status)
			return
		}
		http.Error(w, "Operation unavailable. Check the service log.", 500)
		log.Printf("%s for %s: %v", q.Action, cmp.Or(q.Account, "the server"), err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if lease != nil {
		res.SessionExpires = &lease.Expires
	}
	if q.Action == "list" && s.factors != nil {
		s.factors.mu.Lock()
		res.SecurityEnabled = s.factors.policy.Mode != "off"
		s.factors.mu.Unlock()
	}
	if res.Privacy != nil && q.Action != "acceptPrivacy" && q.Action != "privacy" && q.Action != "savePrivacy" {
		w.WriteHeader(http.StatusPreconditionRequired)
	}
	json.NewEncoder(w).Encode(res)
}
