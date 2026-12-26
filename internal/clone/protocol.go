package clone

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

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Both endpoints run this fixed protocol over an authenticated SSH stream.
// Frame sizes and raw block lengths are validated independently. No archive
// paths or credentials are passed as shell arguments.
const cloneCommand = "thebackup-clone-v2"

// Version 0.1.0 knows only this one. The messages are the same, but it accepts
// fewer file names and links in a package.
const cloneCommandOld = "thebackup-clone-v1"
const cloneBlock = 1 << 20
const cloneBatch = 32
const cloneMaxBytes = 1 << 50

var (
	Unavailable = refuse.New(http.StatusConflict, "Check the SSH alias, pinned host key and receiver permissions on both servers.")
	Conflict    = errors.New("The destination refused this account. Check its allowlist, ownership and any unresolved transfer.")
	NoRoom      = errors.New("The receiving server has too little free space for this account. Free some space there and run the job again.")
	Unconfirmed = errors.New("Check the receiving server’s clone receipt and cPanel transfer report. Do not retry until you confirm the result.")
)

type Wire struct {
	in  io.Reader
	out io.Writer
}

func (w Wire) Send(v any) error {
	data, err := json.Marshal(v)
	if err != nil || len(data) > 65536 {
		return refuse.Invalid
	}
	if err = wirebin.Write(w.out, wirebin.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.out.Write(data)
	return err
}
func (w Wire) Receive(v any) error {
	var n uint32
	if err := wirebin.Read(w.in, wirebin.BigEndian, &n); err != nil {
		return err
	}
	if n == 0 || n > 65536 {
		return refuse.Invalid
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(w.in, data); err != nil {
		return err
	}
	return system.ReadJSON(bytes.NewReader(data), v)
}

type Hello struct {
	Protocol, Receiver string
	Refresh            bool
}
type Request struct {
	Account, Source, Run, Receiver, Domain string
	Refresh, Suspend                       bool
	Owner, Package                         string
}
type cloneManifest struct {
	Bytes  int64
	Digest string
}
type Reply struct {
	State, Run string
}

func cloneHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (w Wire) Expect(run, state string) error {
	var ack Reply
	if w.Receive(&ack) != nil || ack.Run != run {
		return Unavailable
	}
	if ack.State == state {
		return nil
	}
	switch ack.State {
	case "refused":
		return Conflict
	case "space":
		return NoRoom
	case "invalid":
		return refuse.AccountPackageInvalid
	case "pending":
		return Unconfirmed
	}
	return Unavailable
}

func (m cloneManifest) valid() bool {
	return m.Bytes >= 1024 && m.Bytes <= cloneMaxBytes && m.Bytes%512 == 0 && system.Digest.MatchString(m.Digest)
}

// Hash a window at a time, keeping memory and round trips bounded. A fresh
// job can reuse matching blocks left on the receiver by a disconnected run.
func (w Wire) SendBlocks(ctx context.Context, src io.ReaderAt, stats *job.CloneStats) error {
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
		if err := w.Send(hashes); err != nil {
			return err
		}
		var need []bool
		if w.Receive(&need) != nil || len(need) != len(hashes) {
			return Unavailable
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

func (w Wire) receiveBlocks(ctx context.Context, dst cloneBlocksFile, m cloneManifest) error {
	if !m.valid() {
		return refuse.Invalid
	}
	var err error
	buf := make([]byte, cloneBlock)
	for at := int64(0); at < m.Bytes; {
		var hashes []string
		if w.Receive(&hashes) != nil || int64(len(hashes)) != min(int64(cloneBatch), (m.Bytes-at+cloneBlock-1)/cloneBlock) {
			return refuse.Invalid
		}
		need := make([]bool, len(hashes))
		for i, d := range hashes {
			if !system.Digest.MatchString(d) {
				return refuse.Invalid
			}
			pos := at + int64(i)*cloneBlock
			b := buf[:min(int64(cloneBlock), m.Bytes-pos)]
			n, err := dst.ReadAt(b, pos)
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			need[i] = n != len(b) || cloneHash(b) != d
		}
		if err = w.Send(need); err != nil {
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
					return refuse.Invalid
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
