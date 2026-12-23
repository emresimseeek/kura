package config

import (
	"cmp"
	"strings"
	"testing"
)

func TestOIDC(t *testing.T) {
	const issuer, id, secret, name = "KURA_OIDC_ISSUER", "KURA_OIDC_CLIENT_ID", "KURA_OIDC_CLIENT_SECRET", "KURA_OIDC_NAME"
	all := func(issuerURL string) map[string]string {
		return map[string]string{issuer: issuerURL, id: "kura", secret: "made-up"}
	}
	for _, tc := range []struct {
		title string
		set   map[string]string
		on    bool
		// says is what the refusal must name.
		says []string
	}{
		{"nothing", nil, false, nil},
		{"only a name", map[string]string{name: "Team"}, false, nil},
		{"all", all("https://id.example.com/realms/team"), true, nil},
		{"with a slash", all("https://id.example.com/"), true, nil},
		{"this machine", all("http://localhost:9000"), true, nil},
		{"loopback", all("http://[::1]:9000/x"), true, nil},
		{"no issuer", map[string]string{id: "kura", secret: "made-up"}, false, []string{issuer}},
		{"only the issuer", map[string]string{issuer: "https://id.example.com"}, false, []string{id, secret}},
		{"plain http", all("http://id.example.com"), false, []string{issuer}},
		{"looks like this machine", all("http://localhost.example.com"), false, []string{issuer}},
		{"a password", all("https://user:made-up@id.example.com"), false, []string{issuer}},
		{"a question", all("https://id.example.com?x=1"), false, []string{issuer}},
		{"no address", all("id.example.com"), false, []string{issuer}},
		{"long name", map[string]string{name: strings.Repeat("a", 41)}, false, []string{name}},
		{"trust", map[string]string{"KURA_OIDC_TRUST_EMAIL": "maybe"}, false, []string{"KURA_OIDC_TRUST_EMAIL"}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			for _, key := range []string{issuer, id, secret, name, "KURA_OIDC_TRUST_EMAIL"} {
				t.Setenv(key, tc.set[key])
			}
			got, err := loadOIDC()
			if (err != nil) != (tc.says != nil) || err == nil && got.Enabled() != tc.on {
				t.Fatalf("got %+v, %v", got, err)
			}
			if err == nil {
				// Whoever shows it has to know that nobody chose a name.
				if got.Name != tc.set[name] || got.Title() != cmp.Or(tc.set[name], "Single sign-on") || got.Issuer != tc.set[issuer] {
					t.Errorf("got %+v", got)
				}
				return
			}
			for _, word := range tc.says {
				if !strings.Contains(err.Error(), word) {
					t.Errorf("%q does not name %s", err, word)
				}
			}
			if strings.Contains(err.Error(), "made-up") {
				t.Errorf("%q repeats a secret", err)
			}
		})
	}
}
