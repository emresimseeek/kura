package service

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/webhook"
)

// Administration

type Webhook struct {
	ID          string   `db:"id" json:"id"`
	WorkspaceID string   `db:"workspace_id" json:"workspace_id"`
	ProjectID   *string  `db:"project_id" json:"project_id"`
	AgentID     *string  `db:"agent_id" json:"agent_id"`
	Name        string   `db:"name" json:"name"`
	URL         string   `db:"url" json:"url"`
	Secret      string   `db:"secret" json:"-"`
	KindsRaw    string   `db:"event_kinds" json:"-"`
	EventKinds  []string `db:"-" json:"event_kinds"`
	Enabled     bool     `db:"enabled" json:"enabled"`
	CreatedBy   *string  `db:"created_by" json:"-"`
	CreatedAt   int64    `db:"created_at" json:"created_at"`
}

type Delivery struct {
	ID            string  `db:"id" json:"id"`
	WebhookID     string  `db:"webhook_id" json:"webhook_id"`
	EventID       *string `db:"event_id" json:"event_id"`
	Payload       string  `db:"payload" json:"-"`
	State         string  `db:"state" json:"state" enum:"pending,delivered,failed"`
	Attempts      int     `db:"attempts" json:"attempts"`
	NextAttemptAt int64   `db:"next_attempt_at" json:"-"`
	StatusCode    *int    `db:"status_code" json:"status_code"`
	LastError     string  `db:"last_error" json:"last_error"`
	CreatedAt     int64   `db:"created_at" json:"created_at"`
	DeliveredAt   *int64  `db:"delivered_at" json:"delivered_at"`
}

type WebhookInput struct {
	ProjectID  *string   `json:"project_id,omitempty"`
	AgentID    *string   `json:"agent_id,omitempty"`
	Name       *string   `json:"name,omitempty"`
	URL        *string   `json:"url,omitempty"`
	EventKinds *[]string `json:"event_kinds,omitempty" enum:"agent.assigned"`
	Enabled    *bool     `json:"enabled,omitempty"`
}

func (w *Webhook) decode() { w.EventKinds = orEmpty(fromJSON[[]string](w.KindsRaw)) }

func (s *Service) Webhooks(ctx context.Context, a Actor) ([]Webhook, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	var out []Webhook
	err := s.DB.Q().Select(ctx, &out, `SELECT * FROM webhooks ORDER BY id DESC`)
	for i := range out {
		out[i].decode()
	}
	return orEmpty(out), err
}

// applyWebhook checks in and puts it into w.
func (s *Service) applyWebhook(ctx context.Context, q *store.Q, w *Webhook, in WebhookInput) (err error) {
	if in.Name != nil {
		if w.Name, err = text("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.URL != nil {
		if len(*in.URL) > 2000 {
			return invalid("The URL is too long")
		}
		if err := webhook.CheckURL(*in.URL, s.Cfg.AllowPrivateWebhooks); err != nil {
			return invalid("This URL cannot be used: " + err.Error())
		}
		w.URL = *in.URL
	}
	// Only what is new is checked, so that a webhook whose agent has left can
	// still be turned off.
	var project, agent *string
	if in.ProjectID != nil {
		project = optional(*in.ProjectID)
		w.ProjectID = project
	}
	if in.AgentID != nil {
		agent = optional(*in.AgentID)
		w.AgentID = agent
	}
	if in.EventKinds != nil {
		if len(*in.EventKinds) != 1 || (*in.EventKinds)[0] != "agent.assigned" {
			return invalid("A webhook can only be about agent.assigned")
		}
		w.KindsRaw = toJSON(*in.EventKinds)
	}
	if in.Enabled != nil {
		w.Enabled = *in.Enabled
	}
	for _, x := range []struct {
		id             *string
		query, message string
	}{
		{&w.WorkspaceID, `SELECT COUNT(*) FROM workspaces WHERE id = ? AND id = ?`, "There is no such workspace"},
		{project, `SELECT COUNT(*) FROM projects WHERE id = ? AND workspace_id = ?`, "The project is not in this workspace"},
		{agent, `SELECT COUNT(*) FROM users u JOIN workspace_members wm ON wm.user_id = u.id WHERE u.id = ? AND wm.workspace_id = ? AND u.kind = 'agent'`,
			"The agent is not in this workspace"},
	} {
		if x.id == nil {
			continue
		}
		var n int
		if err := q.Get(ctx, &n, x.query, *x.id, w.WorkspaceID); err != nil {
			return err
		}
		if n == 0 {
			return invalid(x.message)
		}
	}
	w.decode()
	return nil
}

// CreateWebhook returns the signing secret once.
func (s *Service) CreateWebhook(ctx context.Context, a Actor, workspaceID string, in WebhookInput) (Webhook, string, error) {
	secret := randomToken("whsec_")
	w := Webhook{ID: store.NewID(), WorkspaceID: workspaceID, KindsRaw: `["agent.assigned"]`, Enabled: true, CreatedAt: store.Now()}
	if err := a.admin(); err != nil {
		return w, "", err
	}
	if in.Name == nil || in.URL == nil {
		return w, "", invalid("A webhook needs a name and a URL")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := s.applyWebhook(ctx, q, &w, in); err != nil {
			return err
		}
		if err := q.Insert(ctx, "webhooks", "id, workspace_id, project_id, agent_id, name, url, secret, event_kinds, enabled, created_by, created_at",
			w.ID, w.WorkspaceID, w.ProjectID, w.AgentID, w.Name, w.URL, s.seal("webhook:"+w.ID, secret), w.KindsRaw, w.Enabled, a.UserID, w.CreatedAt); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "webhook.created", "webhook", w.ID, map[string]any{"workspace_id": w.WorkspaceID})
	})
	return w, secret, err
}

func lockWebhook(ctx context.Context, q *store.Q, id string) (Webhook, error) {
	var w Webhook
	if err := q.Lock(ctx, "webhooks", id); err != nil {
		return w, err
	}
	err := q.Get(ctx, &w, `SELECT * FROM webhooks WHERE id = ?`, id)
	w.decode()
	return w, orNotFound(err)
}

func (s *Service) UpdateWebhook(ctx context.Context, a Actor, id string, in WebhookInput) (Webhook, error) {
	var w Webhook
	if err := a.admin(); err != nil {
		return w, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		if w, err = lockWebhook(ctx, q, id); err != nil {
			return err
		}
		if err := s.applyWebhook(ctx, q, &w, in); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE webhooks SET project_id = ?, agent_id = ?, name = ?, url = ?, event_kinds = ?, enabled = ? WHERE id = ?`,
			w.ProjectID, w.AgentID, w.Name, w.URL, w.KindsRaw, w.Enabled, id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "webhook.updated", "webhook", id, map[string]any{"enabled": w.Enabled, "url_changed": in.URL != nil})
	})
	return w, err
}

func (s *Service) RotateWebhookSecret(ctx context.Context, a Actor, id string) (string, error) {
	secret := randomToken("whsec_")
	if err := a.admin(); err != nil {
		return "", err
	}
	return secret, s.DB.Tx(ctx, func(q *store.Q) error {
		n, err := q.ExecN(ctx, `UPDATE webhooks SET secret = ? WHERE id = ?`, s.seal("webhook:"+id, secret), id)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return s.audit(ctx, q, a, "webhook.secret_rotated", "webhook", id, nil)
	})
}

func (s *Service) DeleteWebhook(ctx context.Context, a Actor, id string) error {
	if err := a.admin(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := lockWebhook(ctx, q, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "webhook.deleted", "webhook", id, nil); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM webhooks WHERE id = ?`, id)
	})
}

type DeliveryQuery struct {
	Before string `query:"before" doc:"The ID of the last item received"`
	Limit  int    `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
}

func (s *Service) Deliveries(ctx context.Context, a Actor, webhookID string, in DeliveryQuery) ([]Delivery, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM webhooks WHERE id = ?`, webhookID); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errNotFound
	}
	var f filter
	f.add("webhook_id = ?", webhookID)
	var out []Delivery
	where := f.page(in.Before, in.Limit)
	err := q.Select(ctx, &out, `SELECT * FROM webhook_deliveries WHERE `+where, f.args...)
	return orEmpty(out), err
}

// page finishes a query for a list that is read newest first. It adds to the
// arguments, so call it before they are used.
func (f *filter) page(before string, limit int) string {
	if before != "" {
		f.add("id < ?", before)
	}
	if limit <= 0 {
		limit = 50
	}
	where := "1 = 1"
	if len(f.parts) > 0 {
		where = f.String()
	}
	f.args = append(f.args, min(limit, 200))
	return where + " ORDER BY id DESC LIMIT ?"
}

// RetryDelivery sends a delivery again, now and with all retries. One that is
// being sent at this moment is left alone.
func (s *Service) RetryDelivery(ctx context.Context, a Actor, id string) (Delivery, error) {
	var d Delivery
	if err := a.admin(); err != nil {
		return d, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Get(ctx, &d, `SELECT * FROM webhook_deliveries WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		w, err := lockWebhook(ctx, q, d.WebhookID)
		if err != nil {
			return err
		}
		if !w.Enabled {
			return fail(409, "wrong_state", "Turn the webhook on first")
		}
		// While a delivery is on its way it has no error, see sendDeliveries.
		if err := q.Exec(ctx, `UPDATE webhook_deliveries SET state = 'pending', attempts = 0, next_attempt_at = ?, delivered_at = NULL
			WHERE id = ? AND (state <> 'pending' OR last_error <> '')`, store.Now(), id); err != nil {
			return err
		}
		q.AfterCommit(s.wakeJobs)
		return q.Get(ctx, &d, `SELECT * FROM webhook_deliveries WHERE id = ?`, id)
	})
	return d, err
}

// TestWebhook sends one request right away, without retries, and returns how
// it went. It works for a webhook that is turned off, too.
func (s *Service) TestWebhook(ctx context.Context, a Actor, id string) (Delivery, error) {
	var d Delivery
	if err := a.admin(); err != nil {
		return d, err
	}
	var w Webhook
	q := s.DB.Q()
	if err := q.Get(ctx, &w, `SELECT * FROM webhooks WHERE id = ?`, id); err != nil {
		return d, orNotFound(err)
	}
	now := store.Now()
	payload := webhookPayload{EventID: store.NewID(), Kind: "webhook.test", Actor: &a.UserID, SentAt: now}
	d = Delivery{ID: store.NewID(), WebhookID: id, Payload: toJSON(payload), State: "failed", Attempts: 1, NextAttemptAt: now, CreatedAt: now,
		LastError: "The test was interrupted"}
	// Stored as failed first, so that a crash does not send it again.
	if err := q.Insert(ctx, "webhook_deliveries", "id, webhook_id, payload, state, attempts, next_attempt_at, last_error, created_at",
		d.ID, d.WebhookID, d.Payload, d.State, d.Attempts, d.NextAttemptAt, d.LastError, d.CreatedAt); err != nil {
		return d, err
	}
	d.finish(s.send(ctx, w, d))
	return d, s.saveDelivery(context.WithoutCancel(ctx), d)
}

// Sending

func (s *Service) send(ctx context.Context, w Webhook, d Delivery) (int, error) {
	secret, err := s.unseal("webhook:"+w.ID, w.Secret)
	if err != nil {
		return 0, err
	}
	return webhook.Send(ctx, s.hooks, w.URL, secret, fromJSON[webhookPayload](d.Payload).EventID, d.ID, []byte(d.Payload))
}

// finish notes the outcome of a try that is not repeated.
func (d *Delivery) finish(status int, err error) {
	d.StatusCode, d.LastError = nil, ""
	if status != 0 {
		d.StatusCode = &status
	}
	if err != nil {
		d.State, d.LastError = "failed", shorten(err.Error())
		return
	}
	now := store.Now()
	d.State, d.DeliveredAt = "delivered", &now
}

// saveDelivery does nothing when the delivery was started again meanwhile.
func (s *Service) saveDelivery(ctx context.Context, d Delivery) error {
	return s.DB.Q().Exec(ctx, `UPDATE webhook_deliveries SET state = ?, next_attempt_at = ?, status_code = ?, last_error = ?, delivered_at = ? WHERE id = ? AND attempts = ?`,
		d.State, d.NextAttemptAt, d.StatusCode, d.LastError, d.DeliveredAt, d.ID, d.Attempts)
}

func (s *Service) sendDeliveries(ctx context.Context) error {
	q := s.DB.Q()
	saving := context.WithoutCancel(ctx)
	// Webhooks that failed in this round do not hold up the others.
	var broken []string
	for ctx.Err() == nil {
		now := store.Now()
		var f filter
		f.add("state = 'pending' AND next_attempt_at <= ?", now)
		if len(broken) > 0 {
			var skip filter
			skip.in("webhook_id", broken)
			f.add("NOT "+skip.String(), skip.args...)
		}
		var d Delivery
		err := q.Get(ctx, &d, `SELECT * FROM webhook_deliveries WHERE `+f.String()+` ORDER BY next_attempt_at, id LIMIT 1`, f.args...)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE webhook_deliveries SET attempts = attempts + 1, next_attempt_at = ?, last_error = '' WHERE id = ? AND state = 'pending' AND attempts = ?`,
			now+lease.Milliseconds(), d.ID, d.Attempts)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		d.Attempts++
		var w Webhook
		if err := q.Get(ctx, &w, `SELECT * FROM webhooks WHERE id = ?`, d.WebhookID); store.NotFound(err) {
			continue
		} else if err != nil {
			return err
		}
		if !w.Enabled {
			d.State, d.LastError = "failed", "The webhook is turned off"
			if err := s.saveDelivery(saving, d); err != nil {
				return err
			}
			continue
		}
		status, failure := s.send(ctx, w, d)
		if failure != nil && ctx.Err() != nil {
			return q.Exec(saving, `UPDATE webhook_deliveries SET attempts = attempts - 1, next_attempt_at = ? WHERE id = ? AND attempts = ?`, now, d.ID, d.Attempts)
		}
		d.finish(status, failure)
		if failure != nil {
			if !slices.Contains(broken, w.ID) {
				broken = append(broken, w.ID)
			}
			if delay, again := webhook.RetryDelay(d.Attempts); again {
				d.State, d.NextAttemptAt = "pending", store.Now()+delay.Milliseconds()
			}
			s.Log.Warn("a webhook delivery failed", "webhook", w.ID, "delivery", d.ID, "attempt", d.Attempts, "status", status)
		}
		if err := s.saveDelivery(saving, d); err != nil {
			return err
		}
	}
	return nil
}
