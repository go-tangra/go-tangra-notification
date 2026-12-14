package notify

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"testing"

	"github.com/go-tangra/go-tangra-notification/v4/internal/render"
	"github.com/go-tangra/go-tangra-notification/v4/internal/store"
)

// TestBuiltinTemplates: the system templates (research D3; lcm's expiry
// digest from feature 026) parse as email templates, declare what they
// reference, reference every required variable, and mark the links (and
// the legacy text) secret.
func TestBuiltinTemplates(t *testing.T) {
	want := map[string]struct{ vars, required, secret string }{
		"auth.invite":                  {"link,tenant,valid_for", "link,valid_for", "link"},
		"auth.account_reset":           {"link,valid_for", "link,valid_for", "link"},
		"auth.recovery":                {"link,valid_for", "link,valid_for", "link"},
		"auth.message":                 {"subject,text", "subject,text", "text"},
		"warden.share":                 {"expires,link,message,openings,secret_name", "expires,link,openings,secret_name", "link"},
		"lcm.certificates_expiring":    {"certificates,count,days,link,tenant", "certificates,count,days", ""},
		"signing.invitation":           {"document,link,sender,signer", "document,link,signer", ""},
		"signing.next_signer":          {"document,link,sender,signer", "document,link,signer", ""},
		"signing.certificate_setup":    {"link,signer", "link,signer", ""},
		"signing.reminder":             {"document,link,reminder_no,sender,signer", "document,link,reminder_no,signer", ""},
		"signing.completed":            {"document,link,recipient", "document,link", ""},
		"signing.declined":             {"document,link,reason,recipient,signer", "document,link,reason,signer", ""},
		"signing.cancelled":            {"document,link,reason,recipient", "document,link,reason", ""},
		"signing.expired":              {"document,link,recipient", "document,link", ""},
		"signing.certificate_locked":   {"link,locked_until,signer", "link,locked_until,signer", ""},
		"hr.request_submitted":         {"AbsenceType,ApproverName,Days,EmployeeName,EndDate,Reason,ReviewURL,StartDate", "AbsenceType,Days,EmployeeName,EndDate,ReviewURL,StartDate", ""},
		"hr.request_approved":          {"AbsenceType,Days,EmployeeName,EndDate,RequestURL,ReviewerName,StartDate", "AbsenceType,Days,EndDate,RequestURL,StartDate", ""},
		"hr.request_rejected":          {"AbsenceType,Days,EmployeeName,EndDate,RequestURL,ReviewNotes,ReviewerName,StartDate", "AbsenceType,Days,EndDate,RequestURL,StartDate", ""},
		"hr.request_revoked":           {"AbsenceType,Days,EmployeeName,EndDate,Reason,RequestURL,ReviewerName,StartDate", "AbsenceType,Days,EndDate,RequestURL,StartDate", ""},
		"hr.signing_failed":            {"AbsenceType,EmployeeName,EndDate,Outcome,RecipientName,RequestURL,StartDate", "AbsenceType,EmployeeName,EndDate,Outcome,RequestURL,StartDate", ""},
		"hr.allowance_overdrawn":       {"AbsenceType,EmployeeName,Remaining,RequestURL,Year", "AbsenceType,EmployeeName,Remaining,RequestURL,Year", ""},
		"deployer.deployment_finished": {"certificate,duration,failed,finished_at,job_id,link,results,status,succeeded,target,total,triggered_by", "status,succeeded,target,total,triggered_by", ""},
		"teleport.invite":              {"cluster_id,cluster_name,display_name,expires_at,invite_url,teleport_username", "cluster_name,display_name,expires_at,invite_url,teleport_username", "invite_url"},
		"teleport.alert": {"cluster_id,cluster_name,condition,count,display_name,event_code,event_id,event_type,hostname,kind,offline_since,resource,resource_id,rule_id,rule_name,summary,time,user,window_minutes",
			"cluster_name,condition,display_name,time", ""},
		"teleport.cluster_unreachable": {"cluster_id,cluster_name,display_name,expires_at,last_contact_at,status,status_reason", "cluster_name,display_name,status,status_reason", ""},
		"teleport.credential_expiring": {"cluster_id,cluster_name,credential,display_name,expires_at,last_contact_at,status,status_reason", "cluster_name,display_name,status,status_reason", ""},
	}
	if len(SystemTemplates) != len(want) {
		t.Fatalf("%d system templates", len(SystemTemplates))
	}
	for _, st := range SystemTemplates {
		w, ok := want[st.Key]
		if !ok || !ValidKey(st.Key) {
			t.Fatalf("unexpected key %q", st.Key)
		}
		if joined(st.Variables) != w.vars || joined(st.Required) != w.required || joined(st.Secret) != w.secret {
			t.Errorf("%s: vars %v required %v secret %v", st.Key, st.Variables, st.Required, st.Secret)
		}
		c, err := render.Parse(st.Subject, st.Body, render.KindHTML)
		if err != nil {
			t.Fatalf("%s: %v", st.Key, err)
		}
		if err := c.Validate(st.Variables); err != nil {
			t.Fatalf("%s: %v", st.Key, err)
		}
		for _, r := range st.Required {
			if !contains(c.Refs, r) {
				t.Errorf("%s: required %s not referenced", st.Key, r)
			}
		}
		if strings.Contains(st.Subject, ".link") {
			t.Errorf("%s: link in the subject", st.Key)
		}
	}
}

func joined(s []string) string {
	c := append([]string(nil), s...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

// TestEnsureSystemTemplates (T021): all keys seeded in the platform tenant
// on the first start; later starts insert nothing, keep operator edits and
// refresh only the built-in wording and variable sets.
func TestEnsureSystemTemplates(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	res, err := f.tp.EnsureSystemTemplates(ctx, tP)
	if err != nil || res.Created != len(SystemTemplates) || res.Refreshed != 0 {
		t.Fatalf("first %+v %v", res, err)
	}
	for _, st := range SystemTemplates {
		row, err := f.ms.TemplateByKey(ctx, tP, st.Key)
		if err != nil || row.Name != st.Key || row.ChannelID != nil || row.ChannelType != "email" || row.IsDefault ||
			row.Subject != st.Subject || row.Body != st.Body || row.BuiltinSubject != st.Subject || row.BuiltinBody != st.Body ||
			joined(row.SecretVariables) != joined(st.Secret) || joined(row.RequiredVariables) != joined(st.Required) {
			t.Fatalf("%s: %v %+v", st.Key, err, row)
		}
	}
	// Nothing in other tenants.
	if _, err := f.ms.TemplateByKey(ctx, tA, "auth.invite"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("tenant A: %v", err)
	}
	// Second start: unchanged.
	if res, err := f.tp.EnsureSystemTemplates(ctx, tP); err != nil || res.Created != 0 || res.Refreshed != 0 {
		t.Fatalf("second %+v %v", res, err)
	}
	// An operator edit survives; an older built-in wording is refreshed without touching the edit.
	row, _ := f.ms.TemplateByKey(ctx, tP, "auth.invite")
	op := "user-1"
	row.Subject, row.Body, row.UpdatedBy = "Welcome to Tangra", "<p>Join: {{.link}} ({{.valid_for}})</p>", &op
	row.BuiltinSubject, row.SecretVariables = "old wording", []string{}
	f.ms.Templates[row.ID] = row
	if res, err := f.tp.EnsureSystemTemplates(ctx, tP); err != nil || res.Created != 0 || res.Refreshed != 1 {
		t.Fatalf("refresh %+v %v", res, err)
	}
	got, _ := f.ms.TemplateByKey(ctx, tP, "auth.invite")
	if got.Subject != "Welcome to Tangra" || !strings.Contains(got.Body, "Join:") || got.BuiltinSubject != SystemTemplates[0].Subject || joined(got.SecretVariables) != "link" {
		t.Fatalf("after refresh %+v", got)
	}
	f.aw.Flush()
	if n := len(f.ms.AuditEvents(tP, "template_created")); n != len(SystemTemplates) {
		t.Fatalf("audit %d", n)
	}
}

// A system template nobody edited follows a new built-in wording: never
// saved by a user, or saved back to the built-in (restored). An edited one
// keeps its wording.
func TestEnsureSystemTemplatesFollowBuiltin(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	if _, err := f.tp.EnsureSystemTemplates(ctx, tP); err != nil {
		t.Fatal(err)
	}
	op := "user-1"
	set := func(key, subject, body string, by *string) {
		row, _ := f.ms.TemplateByKey(ctx, tP, key)
		row.Subject, row.Body, row.BuiltinSubject, row.BuiltinBody, row.UpdatedBy = subject, body, subject, body, by
		f.ms.Templates[row.ID] = row
	}
	// Older wording, never saved by a user.
	set("auth.invite", "old subject", "old {{.link}} {{.valid_for}}", nil)
	// Restored by a user: still the built-in wording.
	set("auth.recovery", "old subject", "old {{.link}} {{.valid_for}}", &op)
	// Edited by a user: different from the built-in.
	row, _ := f.ms.TemplateByKey(ctx, tP, "auth.account_reset")
	row.Subject, row.BuiltinSubject, row.UpdatedBy = "mine", "old subject", &op
	f.ms.Templates[row.ID] = row
	// Stale wording whose built-in was already refreshed (seeded before
	// unedited templates followed the built-in), never saved by a user.
	row, _ = f.ms.TemplateByKey(ctx, tP, "auth.message")
	row.Body = "<p>{{.subject}} {{.text}}</p>"
	f.ms.Templates[row.ID] = row

	res, err := f.tp.EnsureSystemTemplates(ctx, tP)
	if err != nil || res.Refreshed != 3 || res.Updated != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	for _, key := range []string{"auth.invite", "auth.recovery", "auth.message"} {
		got, _ := f.ms.TemplateByKey(ctx, tP, key)
		st := builtinTemplate(t, key)
		if got.Subject != st.Subject || got.Body != st.Body || got.BuiltinBody != st.Body {
			t.Errorf("%s did not follow the built-in: %+v", key, got)
		}
	}
	if got, _ := f.ms.TemplateByKey(ctx, tP, "auth.account_reset"); got.Subject != "mine" {
		t.Fatalf("edit overwritten: %+v", got)
	}
	f.aw.Flush()
	if n := len(f.ms.AuditEvents(tP, "template_updated")); n != 3 {
		t.Fatalf("template_updated audit %d", n)
	}
	if res, err := f.tp.EnsureSystemTemplates(ctx, tP); err != nil || res.Refreshed != 0 || res.Updated != 0 {
		t.Fatalf("second %+v %v", res, err)
	}
}

func builtinTemplate(t *testing.T, key string) SystemTemplate {
	t.Helper()
	for _, st := range SystemTemplates {
		if st.Key == key {
			return st
		}
	}
	t.Fatalf("no system template %s", key)
	return SystemTemplate{}
}

func TestEnsureSystemTemplatesFailures(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	// An ordinary template already named like a key blocks that key only.
	if err := f.ms.InsertTemplate(ctx, store.Template{ID: store.NewID(), TenantID: tP, Name: "auth.recovery", ChannelType: "email"}); err != nil {
		t.Fatal(err)
	}
	res, err := f.tp.EnsureSystemTemplates(ctx, tP)
	if err == nil || !strings.Contains(err.Error(), "auth.recovery") || res.Created != len(SystemTemplates)-1 {
		t.Fatalf("name clash %+v %v", res, err)
	}
	for _, op := range []string{"TemplateByKey", "SetTemplateBuiltin"} {
		f := newFx(t)
		if _, err := f.tp.EnsureSystemTemplates(ctx, tP); err != nil {
			t.Fatal(err)
		}
		for id, row := range f.ms.Templates {
			row.BuiltinBody = "old"
			f.ms.Templates[id] = row
		}
		f.ms.FailOn(op, errors.New("db"))
		if _, err := f.tp.EnsureSystemTemplates(ctx, tP); err == nil {
			t.Fatalf("%s error swallowed", op)
		}
	}
}

// TestCertificatesExpiringTemplate (feature 026): lcm's digest renders the
// pre-rendered list preformatted and escaped, with the counts in the subject.
func TestCertificatesExpiringTemplate(t *testing.T) {
	var st SystemTemplate
	for _, s := range SystemTemplates {
		if s.Key == "lcm.certificates_expiring" {
			st = s
		}
	}
	c, err := render.Parse(st.Subject, st.Body, render.KindHTML)
	if err != nil {
		t.Fatal(err)
	}
	sent, _, err := c.RenderRedacted(context.Background(), map[string]string{"days": "7", "count": "2", "certificates": "a.example.org — 2026-10-01\n<b>b</b>", "tenant": "Acme", "link": ""}, st.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Subject != "⚠ 2 certificate(s) expire within 7 days" ||
		!strings.Contains(sent.Body, "&lt;b&gt;b&lt;/b&gt;") || !strings.Contains(sent.Body, "a.example.org") || !strings.Contains(sent.Body, "Acme") {
		t.Fatalf("rendered %+v", sent)
	}
	if strings.Contains(sent.Body, "Open the certificates") {
		t.Fatalf("link rendered without a link:\n%s", sent.Body)
	}
}

// TestCertificatesExpiringReminder: lcm's daily reminder renders the
// per-certificate lines (portal addresses included) escaped and the list
// link when given.
func TestCertificatesExpiringReminder(t *testing.T) {
	vars := map[string]string{"days": "15", "count": "2",
		"certificates": "- www.example.org — serial 0a1b — expires 2026-12-10T08:00:00Z (9 day(s) left) — https://portal.test/lcm/certificates?id=c1\n- <i>x</i> — id c2 — expires 2026-12-12T08:00:00Z (11 day(s) left)",
		"link":         "https://portal.test/lcm/certificates"}
	sent, _ := teleportRender(t, "lcm.certificates_expiring", vars)
	if sent.Subject != "⚠ 2 certificate(s) expire within 15 days" {
		t.Fatalf("subject %q", sent.Subject)
	}
	for _, want := range []string{"<strong>www.example.org</strong>", "serial 0a1b", "(9 day(s) left)", `<a href="https://portal.test/lcm/certificates?id=c1">Open</a>`, "&lt;i&gt;x&lt;/i&gt;", "⚠ Certificates expire soon",
		`href="https://portal.test/lcm/certificates"`, "Open the certificates"} {
		if !strings.Contains(sent.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, sent.Body)
		}
	}
}

// TestCertificatesExpiringUrgency: rows are red at <= 3 days left and
// amber at <= 7; any red row turns the banner and subject red. "(13 day"
// is not mistaken for "(3 day".
func TestCertificatesExpiringUrgency(t *testing.T) {
	line := func(name string, left int) string {
		return fmt.Sprintf("- %s — serial 0a — expires 2026-12-10T08:00:00Z (%d day(s) left)", name, left)
	}
	vars := map[string]string{"days": "15", "count": "3",
		"certificates": strings.Join([]string{line("red.example.org", 2), line("amber.example.org", 6), line("calm.example.org", 13)}, "\n")}
	sent, _ := teleportRender(t, "lcm.certificates_expiring", vars)
	if !strings.HasPrefix(sent.Subject, "✖ 3 certificate(s)") || !strings.Contains(sent.Body, "✖ Certificates expire within 3 days") {
		t.Fatalf("urgent digest: %q\n%s", sent.Subject, sent.Body)
	}
	row := func(name string) string {
		i := strings.Index(sent.Body, "<strong>"+name+"</strong>")
		if i < 0 {
			t.Fatalf("no row for %s:\n%s", name, sent.Body)
		}
		return sent.Body[strings.LastIndex(sent.Body[:i], "<tr>"):i]
	}
	if !strings.Contains(row("red.example.org"), "#ffebe9") || !strings.Contains(row("amber.example.org"), "#fff8c5") ||
		strings.Contains(row("calm.example.org"), "#ffebe9") || strings.Contains(row("calm.example.org"), "#fff8c5") {
		t.Fatalf("row colours wrong:\n%s", sent.Body)
	}
	vars["certificates"] = line("calm.example.org", 13)
	if sent, _ = teleportRender(t, "lcm.certificates_expiring", vars); !strings.HasPrefix(sent.Subject, "⚠") || strings.Contains(sent.Body, "#ffebe9") {
		t.Fatalf("13 days read as 3: %q\n%s", sent.Subject, sent.Body)
	}
}

// TestHRTemplates (feature 028): the leave e-mails render with the variables
// hr sends, escape what people typed, keep reasons and notes out of the
// subjects and render optional parts only when given.
func TestHRTemplates(t *testing.T) {
	base := map[string]string{"EmployeeName": "Maria <i>", "AbsenceType": "Paid leave", "StartDate": "06.07.2026", "EndDate": "10.07.2026",
		"Days": "5", "RequestURL": "https://portal.example.org/hr/requests/r1", "ReviewURL": "https://portal.example.org/hr/review",
		"ApproverName": "Petar", "ReviewerName": "Petar", "Reason": "<script>x</script>", "ReviewNotes": "team offsite", "RecipientName": "Petar",
		"Outcome": "declined", "Year": "2026", "Remaining": "-2"}
	for _, st := range SystemTemplates {
		if !strings.HasPrefix(st.Key, "hr.") {
			continue
		}
		for _, v := range []string{".Reason", ".ReviewNotes", "URL"} {
			if strings.Contains(st.Subject, v) {
				t.Errorf("%s: %s in the subject", st.Key, v)
			}
		}
		c, err := render.Parse(st.Subject, st.Body, render.KindHTML)
		if err != nil {
			t.Fatal(err)
		}
		sent, _, err := c.RenderRedacted(context.Background(), base, st.Secret)
		if err != nil {
			t.Fatalf("%s: %v", st.Key, err)
		}
		if strings.Contains(sent.Body, "<script>") || strings.Contains(sent.Body, "<i>") || !strings.Contains(sent.Body, "Paid leave") || !strings.Contains(sent.Body, `lang="bg"`) {
			t.Errorf("%s rendered %q", st.Key, sent.Body)
		}
	}
	var sub SystemTemplate
	for _, st := range SystemTemplates {
		if st.Key == "hr.request_submitted" {
			sub = st
		}
	}
	c, _ := render.Parse(sub.Subject, sub.Body, render.KindHTML)
	vars := map[string]string{}
	for _, v := range sub.Variables {
		vars[v] = base[v]
	}
	vars["Reason"] = ""
	sent, _, err := c.RenderRedacted(context.Background(), vars, nil)
	if err != nil || strings.Contains(sent.Body, "Reason given") || !strings.HasPrefix(sent.Subject, "Leave request: Maria") {
		t.Fatalf("no reason: %v %+v", err, sent)
	}
}

// teleportRender renders a teleport template as SendKey does: every declared
// variable defaults to empty, then the caller's values apply.
func teleportRender(t *testing.T, key string, vars map[string]string) (sent, stored render.Output) {
	t.Helper()
	var st SystemTemplate
	for _, s := range SystemTemplates {
		if s.Key == key {
			st = s
		}
	}
	if st.Key == "" {
		t.Fatalf("no template %s", key)
	}
	for _, r := range st.Required {
		if _, ok := vars[r]; !ok {
			t.Fatalf("%s: sample lacks required %s", key, r)
		}
	}
	c, err := render.Parse(st.Subject, st.Body, render.KindHTML)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, v := range st.Variables {
		values[v] = ""
	}
	for k, v := range vars {
		values[k] = v
	}
	sent, stored, err = c.RenderRedacted(context.Background(), values, st.Secret)
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	return sent, stored
}

// TestTeleportTemplates: the four teleport keys render with exactly the
// variables go-tangra-teleport sends (provisioning invite, alert engine for
// audit events and resource_offline, cluster status and credential expiry),
// escape what Teleport reports, and keep the one-time invite link out of the
// stored copy.
func TestTeleportTemplates(t *testing.T) {
	cluster := map[string]string{"cluster_id": "c1", "display_name": "Prod <eu>", "cluster_name": "teleport.example.org"}
	with := func(extra map[string]string) map[string]string {
		m := maps.Clone(cluster)
		maps.Copy(m, extra)
		return m
	}

	invite := "https://teleport.example.org/web/invite/0123456789abcdef"
	sent, stored := teleportRender(t, "teleport.invite", with(map[string]string{"invite_url": invite, "expires_at": "2026-11-25T10:00:00Z", "teleport_username": "maria"}))
	if sent.Subject != "Your Teleport account on Prod <eu>" || !strings.Contains(sent.Body, `href="`+invite+`"`) || !strings.Contains(sent.Body, "<strong>maria</strong>") ||
		!strings.Contains(sent.Body, "Prod &lt;eu&gt;") || !strings.Contains(sent.Body, "2026-11-25T10:00:00Z") || !strings.Contains(sent.Body, "through the portal") {
		t.Fatalf("invite sent %+v", sent)
	}
	if strings.Contains(stored.Body, invite) || strings.Contains(stored.Body, "0123456789abcdef") || !strings.Contains(stored.Body, render.Redacted) || !strings.Contains(stored.Body, "maria") {
		t.Fatalf("invite stored %+v", stored)
	}

	event := with(map[string]string{"condition": "teleport_event", "rule_id": "r1", "rule_name": "Root logins", "event_id": "e1", "event_type": "user.login",
		"event_code": "T1000I", "user": "root", "resource": "", "summary": "<b>root</b> logged in", "time": "2026-11-24T09:00:00Z", "count": "1", "window_minutes": "0"})
	sent, _ = teleportRender(t, "teleport.alert", event)
	if sent.Subject != "Teleport alert Root logins: Prod <eu>" || !strings.Contains(sent.Body, "user.login (T1000I)") || !strings.Contains(sent.Body, "User: root") ||
		!strings.Contains(sent.Body, "&lt;b&gt;root&lt;/b&gt;") || strings.Contains(sent.Body, "events within") || strings.Contains(sent.Body, "Resource:") {
		t.Fatalf("event alert %+v", sent)
	}
	event["count"], event["window_minutes"] = "5", "10"
	if sent, _ = teleportRender(t, "teleport.alert", event); !strings.Contains(sent.Body, "5 events within 10 minutes") {
		t.Fatalf("burst alert %+v", sent)
	}
	offline := with(map[string]string{"condition": "resource_offline", "rule_id": "r2", "rule_name": "Nodes", "resource_id": "s1", "resource": "db-1", "kind": "node",
		"hostname": "db-1.lan", "offline_since": "2026-11-24T08:00:00Z", "time": "2026-11-24T08:15:00Z"})
	sent, _ = teleportRender(t, "teleport.alert", offline)
	if !strings.Contains(sent.Body, "Resource: db-1 (node) on db-1.lan") || !strings.Contains(sent.Body, "Offline since: 2026-11-24T08:00:00Z") || strings.Contains(sent.Body, "Event:") {
		t.Fatalf("offline alert %+v", sent)
	}
	delete(offline, "rule_id")
	delete(offline, "rule_name") // resources.NotifyAlerter sends no rule
	if sent, _ = teleportRender(t, "teleport.alert", offline); sent.Subject != "Teleport alert: Prod <eu>" || !strings.Contains(sent.Body, "An alert was raised") {
		t.Fatalf("ruleless alert %+v", sent)
	}

	status := with(map[string]string{"status": "unreachable", "status_reason": "No contact since 08:00."})
	sent, _ = teleportRender(t, "teleport.cluster_unreachable", with(map[string]string{"status": "unreachable", "status_reason": "No contact since 08:00.",
		"last_contact_at": "2026-11-24T08:00:00Z", "expires_at": "2027-01-01T00:00:00Z"}))
	if sent.Subject != "Teleport cluster unreachable: Prod <eu>" || !strings.Contains(sent.Body, "Last contact: 2026-11-24T08:00:00Z") || !strings.Contains(sent.Body, "No contact since 08:00.") {
		t.Fatalf("unreachable %+v", sent)
	}
	if sent, _ = teleportRender(t, "teleport.cluster_unreachable", status); strings.Contains(sent.Body, "Last contact") {
		t.Fatalf("unreachable without contact %+v", sent)
	}

	sent, _ = teleportRender(t, "teleport.credential_expiring", with(map[string]string{"status": "credential_expiring", "status_reason": "Rotate the credential.", "expires_at": "2026-12-01T00:00:00Z"}))
	if sent.Subject != "Teleport credential expiring: Prod <eu>" || !strings.Contains(sent.Body, "management credential") || !strings.Contains(sent.Body, "expiry: 2026-12-01T00:00:00Z") ||
		!strings.Contains(sent.Body, "cannot manage the cluster") {
		t.Fatalf("management credential %+v", sent)
	}
	sent, _ = teleportRender(t, "teleport.credential_expiring", with(map[string]string{"status": "healthy", "status_reason": "Sign in again.", "expires_at": "2026-12-01T00:00:00Z", "credential": "access_identity"}))
	if !strings.Contains(sent.Body, "access identity for portal terminals") || !strings.Contains(sent.Body, "portal terminals stop working") || strings.Contains(sent.Body, "management credential") {
		t.Fatalf("access identity %+v", sent)
	}
}

func TestDeployerDeploymentFinishedRenders(t *testing.T) {
	vars := map[string]string{"target": "edge <lb>", "status": "partial", "triggered_by": "auto_renewal", "total": "3", "succeeded": "2", "failed": "1",
		"certificate": "www.example.com", "results": "nginx-1 — completed\nf5-prod — failed: connection refused\n\nold-lb — cancelled", "link": "https://portal.test/deployer/jobs/j1"}
	sent, _ := teleportRender(t, "deployer.deployment_finished", vars)
	if sent.Subject != "⚠ Deployment partially failed: edge <lb>" {
		t.Fatalf("subject %q", sent.Subject)
	}
	for _, want := range []string{
		"edge &lt;lb&gt;", "1 of 3 configurations of <strong>edge &lt;lb&gt;</strong> failed", "border-left:6px solid #bf8700",
		`<strong style="color:#cf222e">1 failed</strong> of 3`, ">www.example.com<",
		`<td style="background:#ffebe9;color:#82071e;padding:8px 12px;border-bottom:1px solid #d1d9e0"><strong>f5-prod — failed: connection refused</strong>`,
		`<td style="padding:8px 12px;border-bottom:1px solid #d1d9e0">nginx-1 — completed</td>`,
		`border-bottom:1px solid #d1d9e0">old-lb — cancelled</td>`,
		`href="https://portal.test/deployer/jobs/j1"`,
	} {
		if !strings.Contains(sent.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, sent.Body)
		}
	}
	vars["failed"], vars["status"], vars["certificate"], vars["link"], vars["results"] = "0", "completed", "", "", "nginx-1 — completed"
	sent, _ = teleportRender(t, "deployer.deployment_finished", vars)
	if sent.Subject != "✔ Deployment completed: edge <lb>" || !strings.Contains(sent.Body, "border-left:6px solid #1a7f37") ||
		strings.Contains(sent.Body, " failed</strong>") || strings.Contains(sent.Body, "Certificate") || strings.Contains(sent.Body, "Open the deployment") || strings.Contains(sent.Body, "#ffebe9") {
		t.Fatalf("completed:\n%s\n%s", sent.Subject, sent.Body)
	}
	vars["failed"], vars["status"], vars["succeeded"], vars["results"] = "3", "failed", "0", "a — failed: x"
	sent, _ = teleportRender(t, "deployer.deployment_finished", vars)
	if sent.Subject != "✖ Deployment failed: edge <lb>" || !strings.Contains(sent.Body, "border-left:6px solid #cf222e") || !strings.Contains(sent.Body, "3 of 3 configurations") {
		t.Fatalf("failed:\n%s\n%s", sent.Subject, sent.Body)
	}
}

// TestSystemTemplatesStyled: every built-in e-mail uses the shared look:
// the common frame, a coloured banner (auth.message aside: its text is
// pre-rendered) and buttons instead of bare link paragraphs.
func TestSystemTemplatesStyled(t *testing.T) {
	for _, st := range SystemTemplates {
		if !strings.HasPrefix(st.Body, frameStart) || !strings.HasSuffix(st.Body, "</div>") {
			t.Errorf("%s: not in the common frame", st.Key)
		}
		if st.Key != "auth.message" && !strings.Contains(st.Body, "border-left:6px solid") {
			t.Errorf("%s: no banner", st.Key)
		}
		if primaryLink.MatchString(st.Body) || strings.Contains(st.Body, "<blockquote>") {
			t.Errorf("%s: unstyled link or quote left", st.Key)
		}
	}
}
