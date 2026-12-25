// Package clone copies accounts to a standby server.
package clone

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// One key per receiving account, outside its working directory. Reserve
// enough GCM invocations for an entire transfer before writing any blocks.
// Interrupted jobs consume the reservation too. Rotation simply causes a
// cache miss, never a dependency on an old key for account recovery.
type cloneCacheKey struct {
	Key      []byte
	Reserved int64
}

func (k *cloneCacheKey) reserve(count int64) error {
	const limit = 1 << 31
	if count < 1 || count > limit || k.Reserved < 0 || k.Reserved > limit {
		return refuse.Invalid
	}
	if len(k.Key) == 0 || count > limit-k.Reserved {
		clear(k.Key)
		k.Key = make([]byte, 32)
		if _, err := rand.Read(k.Key); err != nil {
			return err
		}
		k.Reserved = 0
	}
	if len(k.Key) != 32 {
		return refuse.Invalid
	}
	k.Reserved += count
	return nil
}

func cacheCipher(file string, blocks int64) (cipher.AEAD, error) {
	var k cloneCacheKey
	defer func() { clear(k.Key) }()
	if err := system.ReadPrivateJSON(file, &k); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := k.reserve(blocks); err != nil {
		return nil, err
	}
	if err := system.WriteJSON(file, k); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.Key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

type cloneCache struct {
	*os.File
	aead    cipher.AEAD
	scope   string
	scratch []byte
}

func newCloneCache(f *os.File, aead cipher.AEAD, q Request) *cloneCache {
	scope := system.ReviewDigest([]string{"clone-cache-v1", q.Receiver, q.Source, q.Account, q.Domain})
	return &cloneCache{f, aead, scope, make([]byte, cloneBlock+aead.Overhead())}
}

func (c *cloneCache) slot(pos int64) (int64, []byte) {
	index := pos / cloneBlock
	return index * int64(len(c.scratch)), fmt.Appendf(nil, "%s/%d", c.scope, index)
}

// Callers always read or write one complete aligned block (or the final
// short block). Corrupted and out-of-scope ciphertext is never reused.
func (c *cloneCache) ReadAt(buf []byte, pos int64) (int, error) {
	if pos < 0 || pos%cloneBlock != 0 || len(buf) > cloneBlock {
		return 0, refuse.Invalid
	}
	off, aad := c.slot(pos)
	sealed := c.scratch[:len(buf)+c.aead.Overhead()]
	if _, err := c.File.ReadAt(sealed, off); err != nil {
		return 0, err
	}
	data, err := c.aead.Open(buf[:0], nil, sealed, aad)
	if err != nil {
		return 0, io.EOF
	}
	return len(data), nil
}
func (c *cloneCache) WriteAt(buf []byte, pos int64) (int, error) {
	if pos < 0 || pos%cloneBlock != 0 || len(buf) > cloneBlock {
		return 0, refuse.Invalid
	}
	off, aad := c.slot(pos)
	sealed := c.aead.Seal(c.scratch[:0], nil, buf, aad)
	if _, err := c.File.WriteAt(sealed, off); err != nil {
		return 0, err
	}
	return len(buf), nil
}
func (c *cloneCache) Truncate(size int64) error {
	return c.File.Truncate(size + cloneBlocks(size)*int64(c.aead.Overhead()))
}
func cloneBlocks(n int64) int64 { return (n + cloneBlock - 1) / cloneBlock }

func (c *cloneCache) stage(ctx context.Context, file string, m cloneManifest, q Request) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, cloneBlock)
	defer clear(buf)
	for pos := int64(0); pos < m.Bytes; pos += cloneBlock {
		if err = ctx.Err(); err != nil {
			return err
		}
		data := buf[:min(int64(cloneBlock), m.Bytes-pos)]
		if _, err = c.ReadAt(data, pos); err != nil {
			return err
		}
		if _, err = f.Write(data); err != nil {
			return err
		}
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return verifyClonePackage(ctx, f, q, m)
}

func releaseClonePackage(path string) error {
	if err := system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return os.Remove(path)
}
