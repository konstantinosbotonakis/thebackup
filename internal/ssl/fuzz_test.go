package ssl

import (
	"testing"
	"time"

	"thebackup/internal/system"
)

func FuzzCertificateFiles(f *testing.F) {
	leaf, key := testPair(f, time.Now(), "shop.test", "www.shop.test")
	f.Add(append(PublicPEM(nil), key...))
	f.Add([]byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"))
	f.Add(append([]byte("text\n-----BEGIN X-----\n"), key...))
	f.Fuzz(func(t *testing.T, data []byte) {
		store := NewSSLArchive()
		defer store.Clear()
		store.Leaves[ID(leaf.Raw)] = leaf
		if store.AddPEM(data) != nil {
			return
		}
		for id := range store.Keys {
			if len(id) != 64 {
				t.Fatal(id)
			}
		}
		if _, available := store.Options(t.Context(), testSite(), time.Now()); len(available) != 0 {
			t.Fatal("a certificate without a trusted chain became available")
		}
		var archive system.Bounded
		archive.Write(data)
		store.readDir("ssl", &archive)
	})
}
