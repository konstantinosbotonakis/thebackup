package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func Call(ctx context.Context, body io.Reader, panelID string) (*http.Response, error) {
	data, err := io.ReadAll(io.LimitReader(body, 16385))
	if err != nil || len(data) > 16384 {
		return nil, refuse.Invalid
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if panelID != "" {
		req.Header.Set("X-TheBackup-Panel", panelID)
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
