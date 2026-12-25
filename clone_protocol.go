package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	wirebin "encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Both endpoints run this fixed protocol over an authenticated SSH stream.
// Frame sizes and raw block lengths are validated independently. No archive
// paths or credentials are passed as shell arguments.
const cloneCommand = "thebackup-clone-v1"
const cloneBlock = 1 << 20
const cloneBatch = 32
const cloneMaxBytes = 1 << 50

var (
	cloneUnavailable = refuse(http.StatusConflict, "Check the SSH alias, pinned host key and receiver permissions on both servers.")
	cloneChanged     = refuse(http.StatusConflict, "The clone destination or account identity changed. Review the pairing and account selection.")
	cloneConflict    = errors.New("The destination refused this account. Check its allowlist, ownership and any unresolved transfer.")
	cloneUnconfirmed = errors.New("Check the receiving server’s clone receipt and cPanel transfer report. Do not retry until you confirm the result.")
	cloneInvalid     = refuse(http.StatusBadRequest, "Select a paired server and check the clone contents, account filters and destination options.")
)

type cloneWire struct {
	in  io.Reader
	out io.Writer
}

func (w cloneWire) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil || len(data) > 65536 {
		return invalid
	}
	if err = wirebin.Write(w.out, wirebin.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.out.Write(data)
	return err
}
func (w cloneWire) read(v any) error {
	var n uint32
	if err := wirebin.Read(w.in, wirebin.BigEndian, &n); err != nil {
		return err
	}
	if n == 0 || n > 65536 {
		return invalid
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(w.in, data); err != nil {
		return err
	}
	return readJSON(bytes.NewReader(data), v)
}

type cloneHello struct {
	Protocol, Receiver string
	Refresh            bool
}
type cloneRequest struct {
	Account, Source, Run, Receiver, Domain string
	Refresh, Suspend                       bool
	Owner, Package                         string
}
type cloneManifest struct {
	Bytes  int64
	Digest string
}
type cloneStats struct {
	Bytes, Sent, Skipped int64
	Refresh              bool
}
type cloneReply struct {
	State, Run string
}

func cloneHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (w cloneWire) expect(run, state string) error {
	var ack cloneReply
	if w.read(&ack) != nil || ack.Run != run {
		return cloneUnavailable
	}
	if ack.State == state {
		return nil
	}
	switch ack.State {
	case "refused":
		return cloneConflict
	case "space":
		return lowSpace
	case "invalid":
		return accountPackageInvalid
	case "pending":
		return cloneUnconfirmed
	}
	return cloneUnavailable
}

func (m cloneManifest) valid() bool {
	return m.Bytes >= 1024 && m.Bytes <= cloneMaxBytes && m.Bytes%512 == 0 && digest.MatchString(m.Digest)
}

// Hash a window at a time, keeping memory and round trips bounded. A fresh
// job can reuse matching blocks left on the receiver by a disconnected run.
func (w cloneWire) sendBlocks(ctx context.Context, src io.ReaderAt, stats *cloneStats) error {
	buf := make([]byte, cloneBlock)
	for at := int64(0); at < stats.Bytes; {
		var hashes []string
		for i := at; i < stats.Bytes && len(hashes) < cloneBatch; i += cloneBlock {
			if err := ctx.Err(); err != nil {
				return err
			}
			data := buf[:min(int64(cloneBlock), stats.Bytes-i)]
			if _, err := src.ReadAt(data, i); err != nil {
				return err
			}
			hashes = append(hashes, cloneHash(data))
		}
		if err := w.send(hashes); err != nil {
			return err
		}
		var need []bool
		if w.read(&need) != nil || len(need) != len(hashes) {
			return cloneUnavailable
		}
		for _, send := range need {
			n := min(int64(cloneBlock), stats.Bytes-at)
			if send {
				if _, err := io.CopyN(w.out, io.NewSectionReader(src, at, n), n); err != nil {
					return err
				}
				stats.Sent += n
			}
			at += n
		}
	}
	return nil
}

type cloneBlocksFile interface {
	io.ReaderAt
	io.WriterAt
	Truncate(int64) error
	Sync() error
}

func (w cloneWire) receiveBlocks(ctx context.Context, dst cloneBlocksFile, m cloneManifest) error {
	if !m.valid() {
		return invalid
	}
	var err error
	buf := make([]byte, cloneBlock)
	for at := int64(0); at < m.Bytes; {
		var hashes []string
		if w.read(&hashes) != nil || int64(len(hashes)) != min(int64(cloneBatch), (m.Bytes-at+cloneBlock-1)/cloneBlock) {
			return invalid
		}
		need := make([]bool, len(hashes))
		for i, d := range hashes {
			if !digest.MatchString(d) {
				return invalid
			}
			pos := at + int64(i)*cloneBlock
			b := buf[:min(int64(cloneBlock), m.Bytes-pos)]
			n, err := dst.ReadAt(b, pos)
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			need[i] = n != len(b) || cloneHash(b) != d
		}
		if err = w.send(need); err != nil {
			return err
		}
		for i, send := range need {
			if err = ctx.Err(); err != nil {
				return err
			}
			b := buf[:min(int64(cloneBlock), m.Bytes-at)]
			if send {
				if _, err = io.ReadFull(w.in, b); err != nil {
					return err
				}
				if cloneHash(b) != hashes[i] {
					return invalid
				}
				if _, err = dst.WriteAt(b, at); err != nil {
					return err
				}
			}
			at += int64(len(b))
		}
	}
	if err = dst.Truncate(m.Bytes); err != nil {
		return err
	}
	return dst.Sync()
}
