package storage

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Separate each private metadata key from the repository credential.
// Bind ciphertext to this account and restore job to prevent substitution.
func (r Repository) privateCipher(purpose string) (cipher.AEAD, error) {
	master, err := os.ReadFile(r.Key)
	if err != nil {
		return nil, err
	}
	defer clear(master)
	if !system.Digest.Match(bytes.TrimSpace(master)) {
		return nil, refuse.Invalid
	}
	key, err := hkdf.Key(sha256.New, master, nil, "TheBackup/"+purpose+"/v1/"+r.ID, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (r Repository) SaveUndo(purpose, id string, value any) error {
	gcm, err := r.privateCipher(purpose + "-undo")
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	defer clear(raw)
	return system.WriteJSON(filepath.Join(r.Work, purpose+"undo-"+id), gcm.Seal(nil, nil, raw, []byte(id)))
}

func (r Repository) LoadUndo(purpose, id string, out any) error {
	gcm, err := r.privateCipher(purpose + "-undo")
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(r.Work, purpose+"undo-"+id))
	if err != nil {
		return refuse.Missing
	}
	defer f.Close()
	var sealed []byte
	if system.ReadJSON(f, &sealed) != nil {
		return refuse.Invalid
	}
	raw, err := gcm.Open(nil, nil, sealed, []byte(id))
	if err != nil {
		return refuse.Invalid
	}
	defer clear(raw)
	if system.ReadJSON(bytes.NewReader(raw), out) != nil {
		return refuse.Invalid
	}
	return nil
}
