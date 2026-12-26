package files

import "testing"

func TestServesWeb(t *testing.T) {
	sites := []string{"public_html", "public_html/shop/live", "blog.example.test"}
	for p, want := range map[string]bool{
		"public_html": true, "public_html/shop": true, "public_html/shop/live": true, "blog.example.test": true,
		".htpasswds": true, ".htpasswds/public_html": true,
		"public_html/private": false, "public_html/sho": false, "public_html/shop/live/img": false,
		"blog": false, "mail": false, ".htpasswds-old": false,
	} {
		if got := servesWeb(p, sites); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}
