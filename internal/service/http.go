package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"

	"go.laravel.com/web"
)

const maxRequest = 16 << 10

// Call puts what a page or the command line says about itself into these.
const (
	panelHeader   = "X-TheBackup-Panel"
	sessionHeader = "X-TheBackup-Session"
)

var (
	noEntry     = refuse.New(http.StatusForbidden, "Access denied")
	unreadable  = refuse.New(http.StatusBadRequest, "Invalid request")
	wrongClient = refuse.New(http.StatusBadRequest, "Invalid client")
	noDownload  = refuse.New(http.StatusNotFound, "This download is no longer available. Refresh the page and start it again.")
	hidden      = refuse.New(http.StatusInternalServerError, "Operation unavailable. Check the service log.")
)

type peerKey struct{}
type callKey struct{}

// call is one request on its way to its handler. The entrance knows the Linux
// user and the headers. The middleware adds what it finds out.
type call struct {
	uid             uint32
	panel, session  string
	body            []byte
	unread          error // The body did not arrive or is too large.
	action, account string
	common          common
	client          string       // The panel, or "cli".
	lease           *mfa.Session // The two-step session that covers this request.
	tenant          *Tenant
	role, grant     string
	at              time.Time // The time of the request. Zero means now.
	unnamed         bool      // The answer does not repeat the account.
}

// common are the fields that belong to no single action.
type common struct {
	Auth       *mfa.Input                  // A code of the two-step verification.
	Enqueue    bool                        // Also wait behind other work.
	Acceptance *access.ConditionAcceptance // The accepted restore conditions.
	LockSet    string                      // A protected version of the backups.
}

// ended means that the two-step session ran out or was closed during the work.
func (c *call) ended() bool { return c.lease != nil && !c.lease.Live(time.Now()) }

func callOf(r *web.Request) *call { return r.Value(callKey{}).(*call) }

// handler answers every request on the socket. The framework finds the route
// and runs the middleware. It writes no log and no page of its own.
func (s *Service) handler() (http.Handler, error) {
	routes, err := s.routes().router.Handler()
	if err != nil {
		return nil, err
	}
	return entrance(&web.Kernel{Handler: routes, Errors: web.Errors{Render: lastResort}, Logger: slog.New(slog.DiscardHandler)}), nil
}

// entrance passes on the path, the Linux user, the headers of Call and a
// limited body, and nothing else of what a local program can send.
func entrance(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		uid, known := r.Context().Value(peerKey{}).(uint32)
		// Every action has one address. The framework would forgive a slash too many.
		if address := r.URL.EscapedPath(); !known || r.Method != http.MethodPost || path.Clean(address) != address {
			http.Error(w, "Access denied", http.StatusForbidden)
			return
		}
		c := &call{uid: uid, panel: r.Header.Get(panelHeader), session: r.Header.Get(sessionHeader)}
		c.body, c.unread = io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
		r = r.WithContext(context.WithValue(r.Context(), callKey{}, c))
		r.Header, r.Body, r.ContentLength = http.Header{}, http.NoBody, 0
		next.ServeHTTP(unnumbered{w}, r)
	})
}

// unnumbered leaves out the number that the framework gives to every request.
type unnumbered struct{ http.ResponseWriter }

func (w unnumbered) WriteHeader(status int) {
	w.Header().Del(web.RequestIDHeader)
	w.ResponseWriter.WriteHeader(status)
}

func (w unnumbered) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ReadFrom keeps the direct way from a file to the connection.
func (w unnumbered) ReadFrom(src io.Reader) (int64, error) { return io.Copy(w.ResponseWriter, src) }

// lastResort answers what no handler could: a path without a route, or a
// fault in the program.
func lastResort(r *web.Request, err error) *web.Response {
	c := callOf(r)
	if fault, ok := errors.AsType[*web.PanicError](err); ok {
		log.Printf("%s for %s stopped by an internal fault: %v\n%s", c.action, cmp.Or(c.account, "the server"), fault.Value, fault.Stack)
		return c.refused(hidden)
	}
	return c.refused(noEntry)
}

func answer(status int, kind string, body []byte) *web.Response {
	return &web.Response{Status: status, Header: http.Header{"Content-Type": {kind}}, Body: append(body, '\n')}
}

func (c *call) encoded(status int, v any) *web.Response {
	body, err := json.Marshal(v)
	if err != nil {
		return c.refused(err)
	}
	return answer(status, "application/json", body)
}

func (c *call) reply(res Result) *web.Response {
	if c.tenant != nil && !c.unnamed {
		res.Account = c.tenant.repo.Name
	}
	if c.lease != nil {
		res.SessionExpires = &c.lease.Expires
	}
	return c.encoded(http.StatusOK, res)
}

// refused shows the text of an error that a person can act on. Any other
// error is a fault and only goes to the service log.
func (c *call) refused(err error) *web.Response {
	switch known := err.(type) {
	case *access.ConditionReview:
		return c.encoded(http.StatusPreconditionRequired, known)
	case *storage.LocationFailure:
		return answer(http.StatusBadRequest, "text/plain; charset=utf-8", []byte(known.Error()))
	case *refuse.Refusal:
		return answer(known.Status, "text/plain; charset=utf-8", []byte(known.Text))
	}
	log.Printf("%s for %s: %v", c.action, cmp.Or(c.account, "the server"), err)
	return c.refused(hidden)
}

// send streams a file. It stops when the right to the file or the two-step
// session ends.
func (c *call) send(r *web.Request, file *os.File, name string) *web.Response {
	r.AfterResponse(func() { file.Close() })
	var payload io.Reader = file
	if c.uid != 0 {
		payload = &accountReader{source: file, tenant: c.tenant, uid: c.uid, stamp: c.grant}
	}
	if c.lease != nil {
		payload = mfa.ProtectedStream{Source: payload, Lease: c.lease}
	}
	res := web.WrapHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := io.Copy(w, payload); err != nil {
			log.Print("download interrupted")
		}
	}))(r)
	res.WithHeader("Content-Type", "application/octet-stream")
	res.WithHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	res.WithHeader("Content-Security-Policy", "sandbox; default-src 'none'")
	if info, err := file.Stat(); err == nil {
		res.WithHeader("Content-Length", fmt.Sprint(info.Size()))
	}
	return res
}
