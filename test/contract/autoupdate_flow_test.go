package contract

import "testing"

func TestAutoupdateEndpoints(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	defer w.admin.must(t, "PATCH", "/admin/settings", obj{
		"auto_update_mode":        "off",
		"auto_update_wait_hours":  24,
		"auto_update_quiet_start": "",
		"auto_update_quiet_end":   "",
		"auto_update_quiet_tz":    "UTC",
		"auto_update_paused":      false,
	})

	sys := w.admin.object(t, "GET", "/admin/system", nil, "System")
	auto := sys["auto_update"].(obj)
	same(t, "default auto_update mode", str(auto, "mode"), "off")
	same(t, "default wait hours", num(auto, "wait_hours"), int64(24))

	updated := w.admin.object(t, "PATCH", "/admin/settings", obj{
		"auto_update_mode":        "minor",
		"auto_update_wait_hours":  12,
		"auto_update_quiet_start": "09:00",
		"auto_update_quiet_end":   "17:00",
		"auto_update_quiet_tz":    "UTC",
		"auto_update_paused":      true,
	}, settings)
	same(t, "updated auto_update_mode", str(updated, "auto_update_mode"), "minor")
	same(t, "updated wait_hours", num(updated, "auto_update_wait_hours"), int64(12))

	w.admin.send(t, "PATCH", "/admin/settings", obj{"auto_update_mode": "bad"}).refused(t, 422, "invalid")
	w.admin.send(t, "PATCH", "/admin/settings", obj{"auto_update_quiet_end": "09:00"}).refused(t, 422, "invalid")

	member := w.register(t, w.ws, "autoupdate-member", "member")

	allowed := w.admin.object(t, "POST", "/admin/autoupdate/allow", obj{"version": "9.9.9"}, "AutoUpdateStatus")
	same(t, "approved_version", str(allowed, "approved_version"), "9.9.9")

	w.admin.send(t, "POST", "/admin/autoupdate/allow", obj{"version": "invalid"}).refused(t, 422, "invalid")
	member.send(t, "POST", "/admin/autoupdate/allow", obj{"version": "9.9.9"}).refused(t, 403, "forbidden")

	// The contract binary has no release version, so install-now refuses 422 invalid;
	// release-version install-now behavior is covered in internal/service tests.
	w.admin.send(t, "POST", "/admin/autoupdate/install-now", obj{"version": "9.9.9"}).refused(t, 422, "invalid")
	member.send(t, "POST", "/admin/autoupdate/install-now", obj{"version": "9.9.9"}).refused(t, 403, "forbidden")
}
