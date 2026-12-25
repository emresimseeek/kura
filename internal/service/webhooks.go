package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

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
	Kind          string  `db:"-" json:"kind" doc:"The event it tells about"`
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
	EventKinds *[]string `json:"event_kinds,omitempty" enum:"agent.assigned,agent.approval_needed,agent.stopped,issue.created,issue.assigned,issue.status,issue.updated,issue.deleted,issue.due,issue.overdue,comment.created,mentioned,page.published,page.updated,page.deleted,sprint.started,sprint.closed,release.released" doc:"With an agent only agent.assigned, agent.stopped, comment.created and mentioned"`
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
		if w.Name, err = line("Name", *in.Name, 1, 80); err != nil {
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
		for _, kind := range *in.EventKinds {
			if !slices.Contains(hookKinds, kind) {
				return invalid("Unknown event kind " + QuoteName(kind))
			}
		}
		if len(*in.EventKinds) == 0 {
			return invalid("Choose at least one event")
		}
		w.KindsRaw = toJSON(slices.DeleteFunc(slices.Clone(hookKinds), func(kind string) bool { return !slices.Contains(*in.EventKinds, kind) }))
	}
	if w.AgentID != nil && (in.EventKinds != nil || agent != nil) {
		for _, kind := range fromJSON[[]string](w.KindsRaw) {
			if !slices.Contains(wakeKinds, kind) && kind != "agent.stopped" {
				return invalid("A webhook for an agent can only be about agent.assigned, agent.stopped, comment.created and mentioned")
			}
		}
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
	for i := range out {
		out[i].Kind = fromJSON[webhookPayload](out[i].Payload).Kind
	}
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
	d.Kind = fromJSON[webhookPayload](d.Payload).Kind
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
	payload := webhookPayload{EventID: store.NewID(), Kind: "webhook.test", Actor: &a.UserID, SentAt: now,
		WorkspaceID: w.WorkspaceID, ProjectID: w.ProjectID, Fields: []string{}}
	d = Delivery{ID: store.NewID(), WebhookID: id, Kind: payload.Kind, Payload: toJSON(payload), State: "failed", Attempts: 1, NextAttemptAt: now, CreatedAt: now,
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

const (
	// sendersAtOnce is how many webhooks are served side by side, so that one
	// slow receiver does not hold up the others.
	sendersAtOnce = 4
	// senderTurn is how long one webhook with many deliveries is served before
	// the next ones get their turn.
	senderTurn = 20 * time.Second
	// A failed delivery holds back later ones about the same issue or page for
	// its first tries, about six minutes. After that they no longer wait for it.
	holdingTries = 4
)

func (s *Service) sendDeliveries(ctx context.Context) error {
	q := s.DB.Q()
	// Webhooks that have nothing left, or that failed, are done for this round.
	var done []string
	for ctx.Err() == nil {
		var f filter
		f.add("state = 'pending' AND next_attempt_at <= ?", store.Now())
		if len(done) > 0 {
			var skip filter
			skip.in("webhook_id", done)
			f.add("NOT "+skip.String(), skip.args...)
		}
		var ids []string
		if err := q.Select(ctx, &ids, `SELECT webhook_id FROM webhook_deliveries WHERE `+f.String()+` GROUP BY webhook_id ORDER BY MIN(next_attempt_at)`, f.args...); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		more, failures := make([]bool, len(ids)), make([]error, len(ids))
		slots := make(chan struct{}, sendersAtOnce)
		var running sync.WaitGroup
		for i, id := range ids {
			running.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				more[i], failures[i] = s.sendTurn(ctx, id)
			})
		}
		running.Wait()
		if err := errors.Join(failures...); err != nil {
			return err
		}
		for i, id := range ids {
			if !more[i] {
				done = append(done, id)
			}
		}
	}
	return nil
}

// sendTurn sends what is due for one webhook, oldest first. What is about one
// issue or page arrives in the order in which it happened. more reports that
// the turn ended before the work.
func (s *Service) sendTurn(ctx context.Context, webhookID string) (more bool, err error) {
	var waiting []struct {
		ID            string `db:"id"`
		Attempts      int    `db:"attempts"`
		NextAttemptAt int64  `db:"next_attempt_at"`
		Subject       string `db:"subject"`
	}
	if err := s.DB.Q().Select(ctx, &waiting, `SELECT d.id, d.attempts, d.next_attempt_at, COALESCE(e.issue_id, e.page_id, '') AS subject
		FROM webhook_deliveries d LEFT JOIN events e ON e.id = d.event_id WHERE d.webhook_id = ? AND d.state = 'pending' ORDER BY d.id`, webhookID); err != nil {
		return false, err
	}
	end := time.Now().Add(senderTurn)
	held := map[string]bool{}
	for _, d := range waiting {
		switch {
		case ctx.Err() != nil:
			return false, nil
		case held[d.Subject]:
		case d.NextAttemptAt > store.Now():
			held[d.Subject] = d.Subject != "" && d.Attempts < holdingTries
		case time.Now().After(end):
			return true, nil
		default:
			if ok, err := s.sendDelivery(ctx, d.ID, d.Attempts); err != nil || !ok {
				return false, err
			}
		}
	}
	return false, nil
}

// sendDelivery tries one delivery. ok is false when the webhook should be left
// alone for a while.
func (s *Service) sendDelivery(ctx context.Context, id string, attempts int) (ok bool, err error) {
	q := s.DB.Q()
	saving := context.WithoutCancel(ctx)
	now := store.Now()
	n, err := q.ExecN(ctx, `UPDATE webhook_deliveries SET attempts = attempts + 1, next_attempt_at = ?, last_error = '' WHERE id = ? AND state = 'pending' AND attempts = ?`,
		now+lease.Milliseconds(), id, attempts)
	if err != nil || n == 0 {
		return true, err
	}
	var d Delivery
	if err := q.Get(ctx, &d, `SELECT * FROM webhook_deliveries WHERE id = ?`, id); err != nil {
		return true, ignoreMissing(err)
	}
	var w Webhook
	if err := q.Get(ctx, &w, `SELECT * FROM webhooks WHERE id = ?`, d.WebhookID); err != nil {
		return true, ignoreMissing(err)
	}
	if !w.Enabled {
		d.State, d.LastError = "failed", "The webhook is turned off"
		return true, s.saveDelivery(saving, d)
	}
	status, failure := s.send(ctx, w, d)
	if failure != nil && ctx.Err() != nil {
		return false, q.Exec(saving, `UPDATE webhook_deliveries SET attempts = attempts - 1, next_attempt_at = ? WHERE id = ? AND attempts = ?`, now, d.ID, d.Attempts)
	}
	d.finish(status, failure)
	if failure != nil {
		if delay, again := webhook.RetryDelay(d.Attempts); again {
			d.State, d.NextAttemptAt = "pending", store.Now()+delay.Milliseconds()
		}
		s.Log.Warn("a webhook delivery failed", "webhook", w.ID, "delivery", d.ID, "attempt", d.Attempts, "status", status)
	}
	return failure == nil, s.saveDelivery(saving, d)
}

// ignoreMissing is for rows that were deleted in the meantime.
func ignoreMissing(err error) error {
	if store.NotFound(err) {
		return nil
	}
	return err
}
