package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerAccount(r *router) {
	route(r, "GET", "/instance", "Get instance", func(ctx context.Context, _ service.Actor, _ *struct{}) (service.Instance, error) {
		return r.s.Instance(ctx)
	})
	route(r, "POST", "/setup", "Set up", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Name      string `json:"name"`
			Email     string `json:"email"`
			Password  string `json:"password"`
			Workspace string `json:"workspace"`
			Locale    string `json:"locale,omitempty"`
		}
	}) (service.Account, error) {
		x := exchangeOf(ctx)
		u, token, err := r.s.Setup(ctx, service.SetupInput(in.Body), x.ip, x.agent)
		return r.signedIn(ctx, u, token, err)
	})
	route(r, "POST", "/auth/login", "Sign in", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Email    string `json:"email"`
			Password string `json:"password"`
			Code     string `json:"code,omitempty"`
		}
	}) (service.Account, error) {
		x := exchangeOf(ctx)
		u, token, err := r.s.Login(ctx, service.LoginInput(in.Body), x.ip, x.agent)
		return r.signedIn(ctx, u, token, err)
	})
	action(r, "POST", "/auth/logout", "Sign out", func(ctx context.Context, _ service.Actor, in *struct {
		Session string `cookie:"kura_session"`
	}) error {
		r.setSession(ctx, "")
		return r.s.Logout(ctx, in.Session)
	})
	route(r, "GET", "/me", "Get my account", func(ctx context.Context, a service.Actor, _ *struct{}) (service.Account, error) {
		return r.s.Me(ctx, a)
	})
}

// signedIn sets the session cookie and answers with the account.
func (r *router) signedIn(ctx context.Context, u service.User, token string, err error) (service.Account, error) {
	if err != nil {
		return service.Account{}, err
	}
	r.setSession(ctx, token)
	return r.s.Me(ctx, service.Actor{UserID: u.ID, Via: "web"})
}
