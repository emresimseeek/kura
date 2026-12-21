package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

type Instance struct {
	NeedsSetup   bool     `json:"needs_setup"`
	Registration string   `json:"registration" enum:"closed,open"`
	Providers    []string `json:"providers"`
	Email        bool     `json:"email"`
	Version      string   `json:"version"`
}

// Instance tells the sign-in page what is possible. It needs no account.
func (s *Service) Instance(ctx context.Context) (Instance, error) {
	out := Instance{Providers: s.Providers(), Email: s.Cfg.SMTPURL != "", Version: s.Version}
	var err error
	if out.NeedsSetup, err = s.NeedsSetup(ctx); err != nil {
		return out, err
	}
	out.Registration, err = setting(ctx, s.DB.Q(), "registration", "closed")
	return out, err
}

// setting reads a value that administrators change at runtime.
func setting(ctx context.Context, q *store.Q, key, fallback string) (string, error) {
	var v string
	err := q.Get(ctx, &v, `SELECT value FROM settings WHERE key = ?`, key)
	if store.NotFound(err) {
		return fallback, nil
	}
	return v, err
}
