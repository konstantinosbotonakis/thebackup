package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"thebackup/internal/system"
	"thebackup/panel"
)

func ServePanel(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	nonce := system.Token()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; img-src data:; connect-src 'self'; frame-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'self'")
	if r.Method == "GET" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, panel.Page(nonce, r.URL.Query().Get("lang")))
		return
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if r.Method != "POST" || err != nil || origin.Scheme != "https" || origin.Host == "" || origin.Host != r.Host || origin.User != nil || origin.Path != "" {
		http.Error(w, "Invalid origin", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	var body io.Reader = r.Body
	switch r.Header.Get("Content-Type") {
	case "application/json":
		if r.Header.Get("X-TheBackup") != "1" {
			http.Error(w, "Missing request header", 403)
			return
		}
	case "application/x-www-form-urlencoded":
		if err = r.ParseForm(); err != nil {
			http.Error(w, "Invalid form", 400)
			return
		}
		field := r.PostForm.Get
		q := map[string]string{"Action": "fetch", "Account": field("account"), "ID": field("id"), "Session": field("session")}
		if h := field("history"); h != "" {
			q["Action"], q["HistoryID"], q["Target"], q["Approval"], q["Path"] = "historyDownload", h, field("copy"), field("approval"), field("path")
		}
		b, _ := json.Marshal(q)
		body = bytes.NewReader(b)
	default:
		http.Error(w, "Invalid content type", 415)
		return
	}
	// Only a digest of the CGI host and authenticated path reaches the
	// daemon. Never forward a browser-supplied transport identifier.
	panelID := system.ReviewDigest([]string{r.Host, r.URL.Path})
	resp, err := Call(r.Context(), body, panelID)
	if err == tooLong {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "The backup service is unavailable.", 503)
		return
	}
	defer resp.Body.Close()
	// The answer to a form opens in a hidden frame of the page, which shows it
	// as text and asks for the open question again.
	if resp.StatusCode == http.StatusPreconditionRequired && r.Header.Get("Content-Type") == "application/x-www-form-urlencoded" {
		http.Error(w, "Refresh to continue.", resp.StatusCode)
		return
	}
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Disposition", "Content-Security-Policy"} {
		if v := resp.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
