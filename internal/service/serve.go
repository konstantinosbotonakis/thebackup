package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// destination is where a request goes. The page and the command line write it
// into the same object as the fields of the action.
type destination struct{ Action, Account, Session string }

// address takes the destination out of a request. What cannot be read stays
// as it is, and the service refuses it.
func address(data []byte) (destination, []byte) {
	var to destination
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') || json.Unmarshal(data, &to) != nil {
		return destination{}, data
	}
	rest := []byte{'{'}
	for dec.More() {
		name, err := dec.Token()
		var value json.RawMessage
		if err != nil || dec.Decode(&value) != nil {
			return destination{}, data
		}
		field := name.(string)
		// Names match as in every other JSON object of this program.
		if strings.EqualFold(field, "Action") || strings.EqualFold(field, "Account") || strings.EqualFold(field, "Session") {
			continue
		}
		if len(rest) > 1 {
			rest = append(rest, ',')
		}
		key, err := json.Marshal(field)
		if err != nil {
			return destination{}, data
		}
		rest = append(append(append(rest, key...), ':'), value...)
	}
	return to, append(rest, '}')
}

// path is one address per action and account. No name is as long as the limit,
// so a cut one gets the same answer.
func (to destination) path() string {
	part := func(name string) string {
		return strings.ReplaceAll(url.PathEscape(name[:min(len(name), 500)]), ".", "%2E")
	}
	switch {
	case to.Action == "":
		return "/"
	case to.Account == "":
		return "/" + part(to.Action)
	}
	return "/accounts/" + part(to.Account) + "/" + part(to.Action)
}

// message is the request on the socket for what a page or the command line sent.
func message(ctx context.Context, data []byte, panelID string) (*http.Request, error) {
	to, rest := address(data)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+to.path(), bytes.NewReader(rest))
	if err != nil {
		return nil, err
	}
	if panelID != "" {
		req.Header.Set(panelHeader, panelID)
	}
	if to.Session != "" {
		// A key of another form opens nothing, but it was sent.
		if !system.Digest.MatchString(to.Session) {
			to.Session = "invalid"
		}
		req.Header.Set(sessionHeader, to.Session)
	}
	return req, nil
}

var tooLong = refuse.New(http.StatusRequestEntityTooLarge, "This is too long to send at once. Shorten the text or the lists and try again.")

func Call(ctx context.Context, body io.Reader, panelID string) (*http.Response, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxRequest+1))
	var more *http.MaxBytesError
	if errors.As(err, &more) || len(data) > maxRequest {
		return nil, tooLong
	}
	if err != nil {
		return nil, refuse.Invalid
	}
	req, err := message(ctx, data, panelID)
	if err != nil {
		return nil, err
	}
	tr := http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for {
			c, err := new(net.Dialer).DialContext(ctx, "unix", system.Socket)
			// The waiting line is full. Somebody else may be flooding it.
			if !errors.Is(err, syscall.EAGAIN) || !system.PauseFor(ctx, 5*time.Millisecond) {
				return c, err
			}
		}
	}}
	return tr.RoundTrip(req)
}
