package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OIDC is an OpenID Connect server that people can sign in with.
type OIDC struct {
	OAuthApp
	// Issuer is the address of the server exactly as it calls itself.
	Issuer string
	// Name stands on the button. It can be empty, see Title.
	Name string
	// TrustEmail counts every address from there as verified.
	TrustEmail bool
}

func (o OIDC) Enabled() bool { return o.Issuer != "" && o.OAuthApp.Enabled() }

// Title names the server in the log and in messages.
func (o OIDC) Title() string {
	if o.Name == "" {
		return "Single sign-on"
	}
	return o.Name
}

func loadOIDC() (OIDC, error) {
	o := OIDC{
		OAuthApp: OAuthApp{env("KURA_OIDC_CLIENT_ID", ""), env("KURA_OIDC_CLIENT_SECRET", "")},
		Issuer:   env("KURA_OIDC_ISSUER", ""),
		Name:     env("KURA_OIDC_NAME", ""),
	}
	var err error
	if o.TrustEmail, err = flag("KURA_OIDC_TRUST_EMAIL"); err != nil {
		return o, err
	}
	if utf8.RuneCountInString(o.Name) > 40 || strings.ContainsFunc(o.Name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return o, errors.New("KURA_OIDC_NAME must be a name of at most 40 characters")
	}
	var missing []string
	for _, x := range []struct{ name, value string }{
		{"KURA_OIDC_ISSUER", o.Issuer}, {"KURA_OIDC_CLIENT_ID", o.ClientID}, {"KURA_OIDC_CLIENT_SECRET", o.ClientSecret},
	} {
		if x.value == "" {
			missing = append(missing, x.name)
		}
	}
	if len(missing) == 3 {
		return o, nil
	}
	if missing != nil {
		return o, fmt.Errorf("the KURA_OIDC_ settings are incomplete, set %s, or remove all KURA_OIDC_ settings to have no such sign-in", strings.Join(missing, ", "))
	}
	// The value is not repeated, because it could contain a password.
	u, err := url.Parse(o.Issuer)
	if err != nil || !SafeAddress(u) || strings.ContainsAny(o.Issuer, "?#") {
		return o, errors.New("KURA_OIDC_ISSUER must look like https://id.example.com/realms/team, without a password. Plain http works only for localhost")
	}
	return o, nil
}

// SafeAddress tells whether secrets may be sent to u: by https, or without
// leaving this machine.
func SafeAddress(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		ip, err := netip.ParseAddr(u.Hostname())
		return strings.EqualFold(u.Hostname(), "localhost") || err == nil && ip.Unmap().IsLoopback()
	}
	return false
}
