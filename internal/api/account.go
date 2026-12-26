package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

type passwordBody struct {
	Body struct {
		Password string `json:"password,omitempty" doc:"Can be left out by accounts without a password"`
	}
}

func registerAccount(r *router) {
	route(r, "GET", "/instance", "Get instance", func(ctx context.Context, _ service.Actor, _ *struct{}) (service.Instance, error) {
		out, err := r.s.Instance(ctx)
		out.Build = r.appBuild
		return out, err
	})
	route(r, "GET", "/ready", "Get readiness", func(_ context.Context, _ service.Actor, _ *struct{}) (service.Readiness, error) {
		return r.s.Readiness()
	})
	registerSignIn(r)

	route(r, "GET", "/me", "Get my account", func(ctx context.Context, a service.Actor, _ *struct{}) (service.Account, error) {
		return r.s.Me(ctx, a)
	})
	route(r, "GET", "/news", "Get release news", func(ctx context.Context, a service.Actor, in *struct {
		Locale string `query:"locale"`
	}) (service.ReleaseNews, error) {
		return r.s.ReleaseNews(ctx, a, in.Locale)
	})
	route(r, "POST", "/me/news/seen", "Mark release news seen", func(ctx context.Context, a service.Actor, _ *struct{}) (service.NewsSeenResult, error) {
		return r.s.MarkNewsSeen(ctx, a)
	})
	route(r, "PATCH", "/me", "Update my account", func(ctx context.Context, a service.Actor, in *struct{ Body service.ProfileInput }) (service.Account, error) {
		return r.s.UpdateMe(ctx, a, in.Body)
	})
	action(r, "POST", "/me/delete", "Delete my account", func(ctx context.Context, a service.Actor, in *passwordBody) error {
		err := r.s.DeleteMe(ctx, a, in.Body.Password)
		if err == nil {
			r.setSession(ctx, "")
		}
		return err
	})
	action(r, "POST", "/me/verify-email", "Send my verification link again", func(ctx context.Context, a service.Actor, _ *struct{}) error {
		return r.s.ResendVerification(ctx, a)
	})

	route(r, "GET", "/me/invitations", "List my invitations", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.OwnInvitation, error) {
		return r.s.OwnInvitations(ctx, a)
	})
	route(r, "POST", "/me/invitations/{id}/accept", "Accept my invitation", func(ctx context.Context, a service.Actor, in *IDPath) (service.Workspace, error) {
		return r.s.AcceptOwnInvitation(ctx, a, in.ID)
	})
	action(r, "POST", "/me/invitations/{id}/decline", "Decline my invitation", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeclineInvitation(ctx, a, in.ID)
	})

	registerSecurity(r)

	route(r, "GET", "/me/notification-settings", "Get my notification settings", func(ctx context.Context, a service.Actor, _ *struct{}) (service.NotificationSettings, error) {
		return r.s.NotificationSettings(ctx, a)
	})
	route(r, "PATCH", "/me/notification-settings", "Update my notification settings", func(ctx context.Context, a service.Actor, in *struct {
		Body service.NotificationSettingsInput
	}) (service.NotificationSettings, error) {
		return r.s.SetNotificationSettings(ctx, a, in.Body)
	})
	route(r, "PUT", "/me/notification-settings/workspaces/{id}", "Set my notification rule", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.NotificationRuleInput
	}) (service.NotificationRule, error) {
		return r.s.SetNotificationRule(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/me/notification-settings/workspaces/{id}", "Delete my notification rule", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteNotificationRule(ctx, a, in.ID)
	})
}

func registerSignIn(r *router) {
	route(r, "POST", "/setup", "Set up", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Name      string `json:"name"`
			Email     string `json:"email"`
			Password  string `json:"password"`
			Workspace string `json:"workspace"`
			Locale    string `json:"locale,omitempty"`
			TimeZone  string `json:"time_zone,omitempty"`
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
	route(r, "POST", "/auth/register", "Register", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Name     string `json:"name"`
			Email    string `json:"email"`
			Password string `json:"password"`
			Invite   string `json:"invite,omitempty" doc:"The token of an invitation link"`
			TimeZone string `json:"time_zone,omitempty"`
		}
	}) (service.Account, error) {
		x := exchangeOf(ctx)
		u, token, err := r.s.Register(ctx, service.RegisterInput(in.Body), x.ip, x.agent)
		return r.signedIn(ctx, u, token, err)
	})
	action(r, "POST", "/auth/logout", "Sign out", func(ctx context.Context, a service.Actor, in *struct {
		Session string `cookie:"kura_session"`
	}) error {
		r.setSession(ctx, "")
		return r.s.Logout(ctx, a, in.Session)
	})
	action(r, "POST", "/auth/forgot-password", "Ask for a password link", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Email string `json:"email"`
		}
	}) error {
		return r.s.RequestPasswordReset(ctx, in.Body.Email, exchangeOf(ctx).ip)
	})
	action(r, "POST", "/auth/reset-password", "Choose a new password", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
	}) error {
		return r.s.ResetPassword(ctx, in.Body.Token, in.Body.Password, exchangeOf(ctx).ip)
	})
	action(r, "POST", "/auth/verify-email", "Verify an email address", func(ctx context.Context, _ service.Actor, in *struct {
		Body struct {
			Token string `json:"token"`
		}
	}) error {
		return r.s.VerifyEmail(ctx, in.Body.Token, exchangeOf(ctx).ip)
	})
	raw(r, "GET", "/auth/oauth/{provider}", "Sign in with a provider", r.startOAuth)
	raw(r, "GET", "/auth/oauth/{provider}/callback", "Return from a provider", r.finishOAuth)
}

func registerSecurity(r *router) {
	action(r, "POST", "/me/password", "Change my password", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			Current string `json:"current,omitempty" doc:"Can be left out by accounts without a password"`
			Next    string `json:"next"`
		}
	}) error {
		return r.s.ChangePassword(ctx, a, in.Body.Current, in.Body.Next)
	})
	route(r, "GET", "/me/sessions", "List my sessions", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.Session, error) {
		return r.s.Sessions(ctx, a)
	})
	action(r, "DELETE", "/me/sessions/{id}", "End a session", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.RevokeSession(ctx, a, in.ID)
	})
	action(r, "DELETE", "/me/sessions", "End my other sessions", func(ctx context.Context, a service.Actor, _ *struct{}) error {
		return r.s.RevokeSession(ctx, a, "")
	})

	route(r, "POST", "/me/two-factor", "Start two-factor sign-in", func(ctx context.Context, a service.Actor, in *passwordBody) (service.TwoFactorSetup, error) {
		return r.s.StartTwoFactor(ctx, a, in.Body.Password)
	})
	type recoveryCodes struct {
		RecoveryCodes []string `json:"recovery_codes" doc:"Shown only once"`
	}
	route(r, "POST", "/me/two-factor/confirm", "Confirm two-factor sign-in", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			Code string `json:"code"`
		}
	}) (recoveryCodes, error) {
		codes, err := r.s.ConfirmTwoFactor(ctx, a, in.Body.Code)
		return recoveryCodes{codes}, err
	})
	action(r, "POST", "/me/two-factor/disable", "Turn off two-factor sign-in", func(ctx context.Context, a service.Actor, in *passwordBody) error {
		return r.s.DisableTwoFactor(ctx, a, in.Body.Password)
	})
	action(r, "DELETE", "/me/providers/{provider}", "Unlink a provider", func(ctx context.Context, a service.Actor, in *struct {
		Provider string `path:"provider"`
	}) error {
		return r.s.UnlinkProvider(ctx, a, in.Provider)
	})

	route(r, "GET", "/me/api-keys", "List API keys", func(ctx context.Context, a service.Actor, in *service.APIKeyQuery) ([]service.APIKey, error) {
		return r.s.APIKeys(ctx, a, *in)
	})
	type newKey struct {
		service.APIKey
		Token string `json:"token" doc:"Shown only once"`
	}
	route(r, "POST", "/me/api-keys", "Create an API key", func(ctx context.Context, a service.Actor, in *struct{ Body service.APIKeyInput }) (newKey, error) {
		key, token, err := r.s.CreateAPIKey(ctx, a, in.Body)
		return newKey{key, token}, err
	})
	route(r, "PATCH", "/me/api-keys/{id}", "Update an API key", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.APIKeyChange
	}) (service.APIKey, error) {
		return r.s.UpdateAPIKey(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/me/api-keys/{id}/calls", "List calls of an API key", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.APIKeyCallQuery
	}) ([]service.APIKeyCall, error) {
		return r.s.APIKeyCalls(ctx, a, in.ID, in.APIKeyCallQuery)
	})
	action(r, "DELETE", "/me/api-keys/{id}", "Revoke an API key", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.RevokeAPIKey(ctx, a, in.ID)
	})

	route(r, "GET", "/me/mcp-servers", "List my MCP servers", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.AgentMCPServer, error) {
		return r.s.MCPServers(ctx, a)
	})
	route(r, "POST", "/me/mcp-servers", "Create an MCP server", func(ctx context.Context, a service.Actor, in *struct{ Body service.AgentMCPServerInput }) (service.AgentMCPServer, error) {
		return r.s.CreateMCPServer(ctx, a, in.Body)
	})
	route(r, "PATCH", "/me/mcp-servers/{id}", "Update an MCP server", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.AgentMCPServerPatch
	}) (service.AgentMCPServer, error) {
		return r.s.UpdateMCPServer(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/me/mcp-servers/{id}", "Delete an MCP server", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteMCPServer(ctx, a, in.ID)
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

// Providers

func (r *router) setOAuth(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: "kura_oauth", Value: value, Path: prefix + "/auth/oauth", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(r.s.Cfg.BaseURL, "https://"), MaxAge: maxAge})
}

func (r *router) startOAuth(w http.ResponseWriter, req *http.Request, a service.Actor) error {
	// A link on another site must not start linking an account.
	if site := req.Header.Get("Sec-Fetch-Site"); a.UserID != "" && (site == "cross-site" || site == "same-site") {
		writeError(w, http.StatusForbidden, "bad_origin", "This request came from another site")
		return nil
	}
	target, state, err := r.s.StartOAuth(req.Context(), a, req.PathValue("provider"), req.URL.Query().Get("invite"))
	if err != nil && a.KeyID != "" {
		return err
	}
	if err != nil {
		target = r.oauthFailed(a, err)
	} else {
		r.setOAuth(w, state, 600)
	}
	http.Redirect(w, req, target, http.StatusFound)
	return nil
}

// oauthFailed is where a person reads why a sign-in or a link did not work. The browser
// shows what these addresses answer as a page, so it must not be JSON.
func (r *router) oauthFailed(a service.Actor, err error) string {
	target := "/sign-in"
	if a.UserID != "" {
		target = "/settings/account/security"
	}
	return target + "?error=" + url.QueryEscape(r.failure(err).(*Problem).Code)
}

// finishOAuth always redirects, because the browser shows its answer as a page.
func (r *router) finishOAuth(w http.ResponseWriter, req *http.Request, a service.Actor) error {
	var state string
	if c, err := req.Cookie("kura_oauth"); err == nil {
		state = c.Value
	}
	r.setOAuth(w, "", -1)
	provider, query := req.PathValue("provider"), req.URL.Query()
	token, err := r.s.FinishOAuth(req.Context(), a, provider, query.Get("state"), query.Get("code"), state, req.UserAgent())
	target := "/"
	switch {
	case err != nil:
		target = r.oauthFailed(a, err)
	case token == "":
		target = "/settings/account/security?linked=" + url.QueryEscape(provider)
	default:
		r.setSession(req.Context(), token)
	}
	http.Redirect(w, req, target, http.StatusFound)
	return nil
}
