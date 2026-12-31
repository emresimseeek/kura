package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type handedLink struct {
	URL string `json:"url" doc:"Shown only once"`
}

func registerAdmin(r *router) {
	route(r, "GET", "/admin/overview", "Get the overview", func(ctx context.Context, a service.Actor, _ *struct{}) (service.Overview, error) {
		return r.s.Overview(ctx, a)
	})
	route(r, "GET", "/admin/system", "Get the system state", func(ctx context.Context, a service.Actor, _ *struct{}) (service.System, error) {
		return r.s.System(ctx, a)
	})
	route(r, "GET", "/admin/settings", "Get the settings", func(ctx context.Context, a service.Actor, _ *struct{}) (service.Settings, error) {
		return r.s.AdminSettings(ctx, a)
	})
	route(r, "PATCH", "/admin/settings", "Update the settings", func(ctx context.Context, a service.Actor, in *struct{ Body service.SettingsInput }) (service.Settings, error) {
		return r.s.SetSettings(ctx, a, in.Body)
	})
	route(r, "GET", "/admin/settings/providers", "List sign-in providers", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.AuthProvider, error) {
		return r.s.AuthProviders(ctx, a)
	})
	route(r, "PUT", "/admin/settings/providers/{provider}", "Save a sign-in provider", func(ctx context.Context, a service.Actor, in *struct {
		Provider string `path:"provider"`
		Body     service.AuthProviderInput
	}) (service.AuthProvider, error) {
		return r.s.SaveAuthProvider(ctx, a, in.Provider, in.Body)
	})
	action(r, "DELETE", "/admin/settings/providers/{provider}", "Remove a sign-in provider", func(ctx context.Context, a service.Actor, in *struct {
		Provider string `path:"provider"`
	}) error {
		return r.s.DeleteAuthProvider(ctx, a, in.Provider)
	})
	route(r, "POST", "/admin/autoupdate/allow", "Allow an update version", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			Version string `json:"version"`
		}
	}) (service.AutoUpdateStatus, error) {
		return r.s.AllowAutoUpdateVersion(ctx, a, in.Body.Version)
	})
	route(r, "POST", "/admin/autoupdate/install-now", "Install an update version now", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			Version string `json:"version,omitempty"`
		}
	}) (service.AutoUpdateStatus, error) {
		return r.s.RequestAutoUpdateInstallNow(ctx, a, in.Body.Version)
	})
	action(r, "POST", "/admin/test-email", "Send a test email", func(ctx context.Context, a service.Actor, _ *struct{}) error {
		return r.s.SendTestEmail(ctx, a)
	})
	route(r, "GET", "/admin/audit", "List the audit log", func(ctx context.Context, a service.Actor, in *struct{ service.AuditQuery }) ([]service.AuditEntry, error) {
		return r.s.AuditLog(ctx, a, in.AuditQuery)
	})
	registerAdminUsers(r)
	registerAdminWorkspaces(r)
	registerWebhooks(r)
}

func registerAdminUsers(r *router) {
	route(r, "GET", "/admin/users", "List users", func(ctx context.Context, a service.Actor, in *struct {
		Search string `query:"q" doc:"Part of a name or email"`
	}) ([]service.AdminUser, error) {
		return r.s.AdminUsers(ctx, a, in.Search)
	})
	route(r, "POST", "/admin/users", "Create a user", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			Name    string `json:"name"`
			Email   string `json:"email"`
			IsAdmin bool   `json:"is_admin,omitempty"`
		}
	}) (service.NewAdminUser, error) {
		return r.s.AdminCreateUser(ctx, a, in.Body.Name, in.Body.Email, in.Body.IsAdmin)
	})
	route(r, "PATCH", "/admin/users/{id}", "Update a user", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.AdminUserInput
	}) (service.AdminUser, error) {
		return r.s.AdminUpdateUser(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/admin/users/{id}", "Delete a user", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.AdminDeleteUser(ctx, a, in.ID)
	})
	route(r, "POST", "/admin/users/{id}/reset-password", "Create a password link", func(ctx context.Context, a service.Actor, in *IDPath) (handedLink, error) {
		url, err := r.s.AdminResetPassword(ctx, a, in.ID)
		return handedLink{url}, err
	})
	route(r, "GET", "/admin/users/{id}/sessions", "List sessions of a user", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Session, error) {
		return r.s.AdminSessions(ctx, a, in.ID)
	})
	action(r, "DELETE", "/admin/users/{id}/sessions", "End all sessions of a user", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.AdminEndSessions(ctx, a, in.ID, "")
	})
	action(r, "DELETE", "/admin/users/{id}/sessions/{session_id}", "End a session of a user", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		SessionID string `path:"session_id"`
	}) error {
		return r.s.AdminEndSessions(ctx, a, in.ID, in.SessionID)
	})
	route(r, "GET", "/admin/users/{id}/api-keys", "List API keys of a user", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.APIKey, error) {
		return r.s.AdminAPIKeys(ctx, a, in.ID)
	})
	action(r, "DELETE", "/admin/users/{id}/api-keys/{key_id}", "Revoke an API key of a user", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		KeyID string `path:"key_id"`
	}) error {
		return r.s.AdminRevokeAPIKey(ctx, a, in.ID, in.KeyID)
	})
}

func registerAdminWorkspaces(r *router) {
	route(r, "GET", "/admin/workspaces", "List all workspaces", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.AdminWorkspace, error) {
		return r.s.AdminWorkspaces(ctx, a)
	})
	route(r, "GET", "/admin/workspaces/{id}", "Get any workspace", func(ctx context.Context, a service.Actor, in *IDPath) (service.AdminWorkspaceDetail, error) {
		return r.s.AdminWorkspace(ctx, a, in.ID)
	})
	action(r, "DELETE", "/admin/workspaces/{id}", "Delete any workspace", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.AdminDeleteWorkspace(ctx, a, in.ID)
	})
	route(r, "PUT", "/admin/workspaces/{id}/members/{user_id}", "Set a member of any workspace", func(ctx context.Context, a service.Actor, in *struct {
		MemberPath
		Body struct {
			Role string `json:"role" enum:"owner,admin,member,viewer"`
		}
	}) (service.Member, error) {
		return r.s.AdminSetMember(ctx, a, in.ID, in.UserID, in.Body.Role)
	})
	action(r, "DELETE", "/admin/workspaces/{id}/members/{user_id}", "Remove a member of any workspace", func(ctx context.Context, a service.Actor, in *MemberPath) error {
		return r.s.AdminRemoveMember(ctx, a, in.ID, in.UserID)
	})
}

func registerWebhooks(r *router) {
	route(r, "GET", "/admin/webhooks", "List webhooks", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.Webhook, error) {
		return r.s.Webhooks(ctx, a)
	})
	type newWebhook struct {
		service.Webhook
		Secret string `json:"secret" doc:"Shown only once"`
	}
	route(r, "POST", "/admin/webhooks", "Create a webhook", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			WorkspaceID string `json:"workspace_id"`
			service.WebhookInput
		}
	}) (newWebhook, error) {
		w, secret, err := r.s.CreateWebhook(ctx, a, in.Body.WorkspaceID, in.Body.WebhookInput)
		return newWebhook{w, secret}, err
	})
	route(r, "PATCH", "/admin/webhooks/{id}", "Update a webhook", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.WebhookInput
	}) (service.Webhook, error) {
		return r.s.UpdateWebhook(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/admin/webhooks/{id}", "Delete a webhook", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteWebhook(ctx, a, in.ID)
	})
	type webhookSecret struct {
		Secret string `json:"secret" doc:"Shown only once"`
	}
	route(r, "POST", "/admin/webhooks/{id}/rotate-secret", "Rotate a webhook secret", func(ctx context.Context, a service.Actor, in *IDPath) (webhookSecret, error) {
		secret, err := r.s.RotateWebhookSecret(ctx, a, in.ID)
		return webhookSecret{secret}, err
	})
	route(r, "POST", "/admin/webhooks/{id}/test", "Test a webhook", func(ctx context.Context, a service.Actor, in *IDPath) (service.Delivery, error) {
		return r.s.TestWebhook(ctx, a, in.ID)
	})
	route(r, "GET", "/admin/webhooks/{id}/deliveries", "List deliveries", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.DeliveryQuery
	}) ([]service.Delivery, error) {
		return r.s.Deliveries(ctx, a, in.ID, in.DeliveryQuery)
	})
	route(r, "POST", "/admin/deliveries/{id}/retry", "Retry a delivery", func(ctx context.Context, a service.Actor, in *IDPath) (service.Delivery, error) {
		return r.s.RetryDelivery(ctx, a, in.ID)
	})
}
