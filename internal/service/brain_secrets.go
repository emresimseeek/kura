package service

import (
	"strings"

	"github.com/emresimseeek/kura/internal/leak"
)

var errBrainSecret = invalid("Brain text must not contain secrets, tokens or private keys")

// checkNoSecrets rejects well-known token formats, private key blocks, URL credentials,
// and literal credential assignments without echoing the matched value.
func checkNoSecrets(texts ...string) error {
	for _, v := range texts {
		if v == "" {
			continue
		}
		if leak.ScanText(v) != "" || leak.URLCredsPattern.MatchString(v) {
			return errBrainSecret
		}
		for _, m := range leak.AssignPattern.FindAllStringSubmatch(v, -1) {
			val := strings.TrimSpace(m[1])
			if leak.LooksLikePlaceholder(val) {
				continue
			}
			return errBrainSecret
		}
	}
	return nil
}
