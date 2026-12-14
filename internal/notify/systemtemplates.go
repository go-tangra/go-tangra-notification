package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/go-tangra/go-tangra-notification/v4/internal/audit"
	"github.com/go-tangra/go-tangra-notification/v4/internal/channel"
	"github.com/go-tangra/go-tangra-notification/v4/internal/store"
)

// SystemTemplate is a built-in email template addressed by key (research
// D3). Variables are what the owning service supplies; Required must stay
// referenced when an operator edits the wording; Secret values (one-time
// links) are redacted in the stored log.
type SystemTemplate struct {
	Key       string
	Subject   string
	Body      string // HTML (email bodies render with html/template)
	Variables []string
	Required  []string
	Secret    []string
}

// linkHint repeats a link as text for mail clients that do not open anchors.
const linkHint = `<p>If the link does not open, copy this address into your browser:<br>{{.link}}</p>`

// SystemTemplates is the built-in set; operators may edit subject and body.
var SystemTemplates = []SystemTemplate{
	{
		Key:     "auth.invite",
		Subject: `You are invited{{if .tenant}} to {{.tenant}}{{end}}`,
		Body: styled(toneInfo, `You are invited{{if .tenant}} to {{.tenant}}{{end}}`, `<p>Hello,</p>
<p>You have been invited to {{if .tenant}}<strong>{{.tenant}}</strong> on {{end}}the platform. Open the link below to choose your password and activate your account.</p>
<p><a href="{{.link}}">Accept the invitation</a></p>
`+linkHint+`
<p>The link works once and expires in {{.valid_for}}. If you did not expect this invitation, you can ignore this message.</p>`),
		Variables: []string{"link", "valid_for", "tenant"},
		Required:  []string{"link", "valid_for"},
		Secret:    []string{"link"},
	},
	{
		Key:     "auth.account_reset",
		Subject: `Your account has been reset`,
		Body: styled(toneWarning, `Your account was reset`, `<p>Hello,</p>
<p>An administrator has reset your account. Open the link below to choose a new password.</p>
<p><a href="{{.link}}">Set a new password</a></p>
`+linkHint+`
<p>The link works once and expires in {{.valid_for}}. If you did not expect this, contact your administrator.</p>`),
		Variables: []string{"link", "valid_for"},
		Required:  []string{"link", "valid_for"},
		Secret:    []string{"link"},
	},
	{
		Key:     "auth.recovery",
		Subject: `Reset your password`,
		Body: styled(toneInfo, `Password reset requested`, `<p>Hello,</p>
<p>We received a request to reset the password of your account. Open the link below to choose a new one.</p>
<p><a href="{{.link}}">Reset your password</a></p>
`+linkHint+`
<p>The link works once and expires in {{.valid_for}}. If you did not ask for this, you can ignore this message: your password stays unchanged.</p>`),
		Variables: []string{"link", "valid_for"},
		Required:  []string{"link", "valid_for"},
		Secret:    []string{"link"},
	},
	{
		// Messages queued by auth 4.1 or older carry pre-rendered text only;
		// the text may hold a link, so all of it is secret.
		Key:       "auth.message",
		Subject:   `{{.subject}}`,
		Body:      framed(`<div style="white-space: pre-wrap">{{.text}}</div>`),
		Variables: []string{"subject", "text"},
		Required:  []string{"subject", "text"},
		Secret:    []string{"text"},
	},
	{
		Key:     "warden.share",
		Subject: `A secret has been shared with you`,
		Body: styled(toneInfo, `A secret was shared with you`, `<p>Hello,</p>
<p>A secret, <strong>{{.secret_name}}</strong>, has been shared with you.</p>
{{if .message}}<p>Message from the sender:</p>
<blockquote>{{.message}}</blockquote>
{{end}}<p><a href="{{.link}}">Open the secret</a></p>
`+linkHint+`
<p>The link is valid until {{.expires}}. Number of times it can be opened: {{.openings}}.</p>
<p>Do not forward this message: anyone with the link can open the secret.</p>`),
		Variables: []string{"link", "secret_name", "expires", "openings", "message"},
		Required:  []string{"link", "secret_name", "expires", "openings"},
		Secret:    []string{"link"},
	},
	{
		// lcm's expiring-certificates digest: sent by a scheduled task
		// (feature 026) and daily to the tenant's certificate administrators.
		// certificates is a plain-text list pre-rendered by lcm (one line per
		// certificate, with its portal address when lcm knows the portal); it
		// is escaped and kept preformatted. link opens the certificate list.
		// Coloured like deployer.deployment_finished: an amber banner (red
		// when a certificate has 3 days or less), and one row per line,
		// red at <= 3 days left, amber at <= 7. Lines are lcm's
		// "- name — serial X — expires T (N day(s) left)[ — url]"; any other
		// line is shown plain.
		Key:     "lcm.certificates_expiring",
		Subject: `{{if or (contains .certificates "(0 day") (contains .certificates "(1 day") (contains .certificates "(2 day") (contains .certificates "(3 day")}}✖ {{.count}} certificate(s) expire within {{.days}} days, some within 3 days{{else}}⚠ {{.count}} certificate(s) expire within {{.days}} days{{end}}`,
		Body: `<div style="font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:14px;line-height:1.5;color:#1f2328;max-width:640px">
{{if or (contains .certificates "(0 day") (contains .certificates "(1 day") (contains .certificates "(2 day") (contains .certificates "(3 day")}}<div style="background:#ffebe9;border-left:6px solid #cf222e;color:#82071e;padding:12px 16px;border-radius:6px;margin:0 0 16px"><strong style="font-size:16px">✖ Certificates expire within 3 days</strong><br>{{.count}} certificate(s){{if .tenant}} of <strong>{{.tenant}}</strong>{{end}} expire within the next {{.days}} days. Renew or replace them now.</div>
{{else}}<div style="background:#fff8c5;border-left:6px solid #bf8700;color:#6c4400;padding:12px 16px;border-radius:6px;margin:0 0 16px"><strong style="font-size:16px">⚠ Certificates expire soon</strong><br>{{.count}} certificate(s){{if .tenant}} of <strong>{{.tenant}}</strong>{{end}} expire within the next {{.days}} days. Renew or replace them before they expire.</div>
{{end}}<table style="border-collapse:collapse;width:100%;margin:0 0 16px;border:1px solid #d1d9e0" cellpadding="0" cellspacing="0">
{{range lines .certificates}}{{$p := split . " — "}}{{if ge (len $p) 3}}{{if or (contains . "(0 day") (contains . "(1 day") (contains . "(2 day") (contains . "(3 day")}}<tr><td style="background:#ffebe9;color:#82071e;padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px;vertical-align:top"><strong>✖</strong></td><td style="background:#ffebe9;color:#82071e;padding:8px 12px;border-bottom:1px solid #d1d9e0"><strong>{{trimPrefix (index $p 0) "- "}}</strong> <span style="font-size:12px">{{index $p 1}}</span><br><strong>{{index $p 2}}</strong>{{if ge (len $p) 4}} <a href="{{index $p 3}}" style="color:#82071e">Open</a>{{end}}</td></tr>
{{else if or (contains . "(4 day") (contains . "(5 day") (contains . "(6 day") (contains . "(7 day")}}<tr><td style="background:#fff8c5;color:#6c4400;padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px;vertical-align:top"><strong>⚠</strong></td><td style="background:#fff8c5;color:#6c4400;padding:8px 12px;border-bottom:1px solid #d1d9e0"><strong>{{trimPrefix (index $p 0) "- "}}</strong> <span style="font-size:12px">{{index $p 1}}</span><br>{{index $p 2}}{{if ge (len $p) 4}} <a href="{{index $p 3}}" style="color:#6c4400">Open</a>{{end}}</td></tr>
{{else}}<tr><td style="color:#bf8700;padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px;vertical-align:top">•</td><td style="padding:8px 12px;border-bottom:1px solid #d1d9e0"><strong>{{trimPrefix (index $p 0) "- "}}</strong> <span style="color:#59636e;font-size:12px">{{index $p 1}}</span><br>{{index $p 2}}{{if ge (len $p) 4}} <a href="{{index $p 3}}">Open</a>{{end}}</td></tr>
{{end}}{{else}}<tr><td style="padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px"></td><td style="color:#59636e;padding:8px 12px;border-bottom:1px solid #d1d9e0">{{.}}</td></tr>
{{end}}{{end}}</table>
{{if .link}}<p style="margin:0 0 16px"><a href="{{.link}}" style="display:inline-block;background:{{if or (contains .certificates "(0 day") (contains .certificates "(1 day") (contains .certificates "(2 day") (contains .certificates "(3 day")}}#cf222e{{else}}#bf8700{{end}};color:#ffffff;text-decoration:none;padding:8px 16px;border-radius:6px;font-weight:600">Open the certificates</a></p>
{{end}}<p style="margin:0;color:#59636e;font-size:12px">This daily digest is sent by the certificate lifecycle module to the certificate administrators.</p>
</div>`,
		Variables: []string{"days", "count", "certificates", "tenant", "link"},
		Required:  []string{"days", "count", "certificates"},
	},
	{
		// deployer: every job of a target run finished (status completed,
		// partial, failed or cancelled). results is one line per
		// configuration ("name — status: message"); link opens the run.
		Key: "deployer.deployment_finished",
		// Coloured by outcome (green completed, amber partial, red failed)
		// and per configuration line, so a failure stands out. Styles are
		// inline and static (mail clients drop <style>; html/template
		// refuses dynamic CSS).
		Subject: `{{if eq .status "completed"}}✔ Deployment completed{{else if eq .status "partial"}}⚠ Deployment partially failed{{else}}✖ Deployment {{.status}}{{end}}: {{.target}}`,
		Body: `<div style="font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:14px;line-height:1.5;color:#1f2328;max-width:640px">
{{if eq .status "completed"}}<div style="background:#dafbe1;border-left:6px solid #1a7f37;color:#0f5323;padding:12px 16px;border-radius:6px;margin:0 0 16px"><strong style="font-size:16px">✔ Deployment completed</strong><br>All {{.total}} configurations of <strong>{{.target}}</strong> were deployed.</div>
{{else if eq .status "partial"}}<div style="background:#fff8c5;border-left:6px solid #bf8700;color:#6c4400;padding:12px 16px;border-radius:6px;margin:0 0 16px"><strong style="font-size:16px">⚠ Deployment partially failed</strong><br>{{.failed}} of {{.total}} configurations of <strong>{{.target}}</strong> failed.</div>
{{else}}<div style="background:#ffebe9;border-left:6px solid #cf222e;color:#82071e;padding:12px 16px;border-radius:6px;margin:0 0 16px"><strong style="font-size:16px">✖ Deployment {{.status}}</strong><br>{{if .failed}}{{.failed}} of {{.total}} configurations{{else}}The deployment{{end}} of <strong>{{.target}}</strong> failed.</div>
{{end}}<table style="border-collapse:collapse;margin:0 0 16px" cellpadding="0" cellspacing="0">
<tr><td style="padding:2px 16px 2px 0;color:#59636e">Target</td><td style="padding:2px 0"><strong>{{.target}}</strong></td></tr>
{{if .certificate}}<tr><td style="padding:2px 16px 2px 0;color:#59636e">Certificate</td><td style="padding:2px 0">{{.certificate}}</td></tr>
{{end}}<tr><td style="padding:2px 16px 2px 0;color:#59636e">Configurations</td><td style="padding:2px 0"><span style="color:#1a7f37">{{.succeeded}} succeeded</span>{{if and .failed (ne .failed "0")}}, <strong style="color:#cf222e">{{.failed}} failed</strong>{{end}} of {{.total}}</td></tr>
<tr><td style="padding:2px 16px 2px 0;color:#59636e">Triggered by</td><td style="padding:2px 0">{{.triggered_by}}</td></tr>
{{if .finished_at}}<tr><td style="padding:2px 16px 2px 0;color:#59636e">Finished</td><td style="padding:2px 0">{{.finished_at}}</td></tr>
{{end}}{{if .duration}}<tr><td style="padding:2px 16px 2px 0;color:#59636e">Duration</td><td style="padding:2px 0">{{.duration}}</td></tr>
{{end}}</table>
{{if .results}}<table style="border-collapse:collapse;width:100%;margin:0 0 16px;border:1px solid #d1d9e0" cellpadding="0" cellspacing="0">
{{range lines .results}}{{if contains . " — failed"}}<tr><td style="background:#ffebe9;color:#82071e;padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px;vertical-align:top"><strong>✖</strong></td><td style="background:#ffebe9;color:#82071e;padding:8px 12px;border-bottom:1px solid #d1d9e0"><strong>{{.}}</strong></td></tr>
{{else if contains . " — completed"}}<tr><td style="color:#1a7f37;padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px;vertical-align:top">✔</td><td style="padding:8px 12px;border-bottom:1px solid #d1d9e0">{{.}}</td></tr>
{{else}}<tr><td style="color:#59636e;padding:8px 12px;border-bottom:1px solid #d1d9e0;width:20px;vertical-align:top">•</td><td style="color:#59636e;padding:8px 12px;border-bottom:1px solid #d1d9e0">{{.}}</td></tr>
{{end}}{{end}}</table>
{{end}}{{if .link}}<p style="margin:0 0 16px"><a href="{{.link}}" style="display:inline-block;background:{{if eq .status "completed"}}#1a7f37{{else if eq .status "partial"}}#bf8700{{else}}#cf222e{{end}};color:#ffffff;text-decoration:none;padding:8px 16px;border-radius:6px;font-weight:600">Open the deployment</a></p>
{{end}}<p style="margin:0;color:#59636e;font-size:12px">You receive this because you administer deployments and the target sends status notifications.</p>
</div>`,
		Variables: []string{"target", "status", "triggered_by", "certificate", "total", "succeeded", "failed", "finished_at", "duration", "results", "link", "job_id"},
		Required:  []string{"target", "status", "triggered_by", "total", "succeeded"},
	},
	{
		// signing (feature 027): variables are names, links and reasons only —
		// never field values. Links open the portal (sign-in required).
		Key:     "signing.invitation",
		Subject: `Please sign: {{.document}}`,
		Body: styled(toneInfo, `Please sign {{.document}}`, `<p>Hello {{.signer}},</p>
<p>{{if .sender}}{{.sender}} asks you{{else}}You are asked{{end}} to sign <strong>{{.document}}</strong>.</p>
<p><a href="{{.link}}">Open the document</a></p>
`+linkHint+`
<p lang="bg">Моля, подпишете документа „{{.document}}“.</p>`),
		Variables: []string{"document", "sender", "signer", "link"},
		Required:  []string{"document", "signer", "link"},
	},
	{
		Key:     "signing.next_signer",
		Subject: `Your turn to sign: {{.document}}`,
		Body: styled(toneInfo, `Your turn to sign {{.document}}`, `<p>Hello {{.signer}},</p>
<p>The previous signers have signed <strong>{{.document}}</strong>{{if .sender}} (sent by {{.sender}}){{end}}. It is your turn now.</p>
<p><a href="{{.link}}">Open the document</a></p>
`+linkHint+`
<p lang="bg">Ваш ред е да подпишете „{{.document}}“.</p>`),
		Variables: []string{"document", "sender", "signer", "link"},
		Required:  []string{"document", "signer", "link"},
	},
	{
		Key:     "signing.certificate_setup",
		Subject: `Set up your signing certificate`,
		Body: styled(toneInfo, `Set up your signing certificate`, `<p>Hello {{.signer}},</p>
<p>To sign documents you need a personal signing certificate protected by a PIN that only you know. Setting it up takes a minute.</p>
<p><a href="{{.link}}">Set up my certificate</a></p>
`+linkHint),
		Variables: []string{"signer", "link"},
		Required:  []string{"signer", "link"},
	},
	{
		Key:     "signing.reminder",
		Subject: `Reminder: please sign {{.document}}`,
		Body: styled(toneWarning, `Reminder {{.reminder_no}}: {{.document}} waits for your signature`, `<p>Hello {{.signer}},</p>
<p>This is reminder {{.reminder_no}}: <strong>{{.document}}</strong>{{if .sender}} from {{.sender}}{{end}} still waits for your signature.</p>
<p><a href="{{.link}}">Open the document</a></p>
`+linkHint+`
<p lang="bg">Напомняне: документът „{{.document}}“ очаква вашия подпис.</p>`),
		Variables: []string{"document", "sender", "signer", "link", "reminder_no"},
		Required:  []string{"document", "signer", "link", "reminder_no"},
	},
	{
		Key:     "signing.completed",
		Subject: `Signed by everyone: {{.document}}`,
		Body: styled(toneSuccess, `Signed by everyone: {{.document}}`, `<p>Hello{{if .recipient}} {{.recipient}}{{end}},</p>
<p>Everyone has signed <strong>{{.document}}</strong>. The signed document and its audit trail are available.</p>
<p><a href="{{.link}}">Open the document</a></p>
`+linkHint+`
<p lang="bg">Документът „{{.document}}“ е подписан от всички страни.</p>`),
		Variables: []string{"document", "recipient", "link"},
		Required:  []string{"document", "link"},
	},
	{
		Key:     "signing.declined",
		Subject: `Declined: {{.document}}`,
		Body: styled(toneDanger, `Declined: {{.document}}`, `<p>Hello{{if .recipient}} {{.recipient}}{{end}},</p>
<p>{{.signer}} declined to sign <strong>{{.document}}</strong>, so the signing was cancelled.</p>
<p>Reason given:</p>
<blockquote>{{.reason}}</blockquote>
<p><a href="{{.link}}">Open the submission</a></p>
`+linkHint),
		Variables: []string{"document", "signer", "reason", "recipient", "link"},
		Required:  []string{"document", "signer", "reason", "link"},
	},
	{
		Key:     "signing.cancelled",
		Subject: `Cancelled: {{.document}}`,
		Body: styled(toneWarning, `Cancelled: {{.document}}`, `<p>Hello{{if .recipient}} {{.recipient}}{{end}},</p>
<p>The signing of <strong>{{.document}}</strong> was cancelled. You no longer need to sign it.</p>
<p>Reason given:</p>
<blockquote>{{.reason}}</blockquote>
<p><a href="{{.link}}">Open the submission</a></p>
`+linkHint),
		Variables: []string{"document", "reason", "recipient", "link"},
		Required:  []string{"document", "reason", "link"},
	},
	{
		Key:     "signing.expired",
		Subject: `Expired: {{.document}}`,
		Body: styled(toneDanger, `Expired: {{.document}}`, `<p>Hello{{if .recipient}} {{.recipient}}{{end}},</p>
<p>The signing of <strong>{{.document}}</strong> expired before everyone signed. It can no longer be signed.</p>
<p><a href="{{.link}}">Open the submission</a></p>
`+linkHint),
		Variables: []string{"document", "recipient", "link"},
		Required:  []string{"document", "link"},
	},
	{
		Key:     "signing.certificate_locked",
		Subject: `Your signing certificate is locked`,
		Body: styled(toneDanger, `Your signing certificate is locked`, `<p>Hello {{.signer}},</p>
<p>Your signing certificate was locked after too many wrong PINs. You can sign again after {{.locked_until}}.</p>
<p>If you did not try to sign, tell your administrator.</p>
<p><a href="{{.link}}">My signing certificate</a></p>
`+linkHint),
		Variables: []string{"signer", "locked_until", "link"},
		Required:  []string{"signer", "locked_until", "link"},
	},
	{
		// hr (feature 028): names, dates, day counts and the review notes the
		// people involved wrote; links open the portal (sign-in required).
		// Reasons and notes never appear in subjects.
		Key:     "hr.request_submitted",
		Subject: `Leave request: {{.EmployeeName}}, {{.StartDate}} – {{.EndDate}}`,
		Body: styled(toneInfo, `Leave request: {{.EmployeeName}}`, `<p>Hello{{if .ApproverName}} {{.ApproverName}}{{end}},</p>
<p>{{.EmployeeName}} asks for <strong>{{.AbsenceType}}</strong> from {{.StartDate}} to {{.EndDate}} ({{.Days}} days).</p>
{{if .Reason}}<p>Reason given:</p>
<blockquote>{{.Reason}}</blockquote>
{{end}}<p><a href="{{.ReviewURL}}">Review leave requests</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.ReviewURL}}</p>
<p lang="bg">{{.EmployeeName}} подаде заявка за отпуск от {{.StartDate}} до {{.EndDate}} ({{.Days}} дни).</p>`),
		Variables: []string{"ApproverName", "EmployeeName", "AbsenceType", "StartDate", "EndDate", "Days", "Reason", "ReviewURL"},
		Required:  []string{"EmployeeName", "AbsenceType", "StartDate", "EndDate", "Days", "ReviewURL"},
	},
	{
		Key:     "hr.request_approved",
		Subject: `Leave approved: {{.StartDate}} – {{.EndDate}}`,
		Body: styled(toneSuccess, `Leave approved`, `<p>Hello{{if .EmployeeName}} {{.EmployeeName}}{{end}},</p>
<p>Your <strong>{{.AbsenceType}}</strong> from {{.StartDate}} to {{.EndDate}} ({{.Days}} days) was approved{{if .ReviewerName}} by {{.ReviewerName}}{{end}}.</p>
<p><a href="{{.RequestURL}}">Open the request</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.RequestURL}}</p>
<p lang="bg">Вашият отпуск от {{.StartDate}} до {{.EndDate}} е одобрен.</p>`),
		Variables: []string{"EmployeeName", "AbsenceType", "StartDate", "EndDate", "Days", "ReviewerName", "RequestURL"},
		Required:  []string{"AbsenceType", "StartDate", "EndDate", "Days", "RequestURL"},
	},
	{
		Key:     "hr.request_rejected",
		Subject: `Leave rejected: {{.StartDate}} – {{.EndDate}}`,
		Body: styled(toneDanger, `Leave rejected`, `<p>Hello{{if .EmployeeName}} {{.EmployeeName}}{{end}},</p>
<p>Your <strong>{{.AbsenceType}}</strong> from {{.StartDate}} to {{.EndDate}} ({{.Days}} days) was rejected{{if .ReviewerName}} by {{.ReviewerName}}{{end}}.</p>
{{if .ReviewNotes}}<p>Notes:</p>
<blockquote>{{.ReviewNotes}}</blockquote>
{{end}}<p><a href="{{.RequestURL}}">Open the request</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.RequestURL}}</p>
<p lang="bg">Вашата заявка за отпуск от {{.StartDate}} до {{.EndDate}} е отхвърлена.</p>`),
		Variables: []string{"EmployeeName", "AbsenceType", "StartDate", "EndDate", "Days", "ReviewerName", "ReviewNotes", "RequestURL"},
		Required:  []string{"AbsenceType", "StartDate", "EndDate", "Days", "RequestURL"},
	},
	{
		Key:     "hr.request_revoked",
		Subject: `Leave revoked: {{.StartDate}} – {{.EndDate}}`,
		Body: styled(toneWarning, `Leave revoked`, `<p>Hello{{if .EmployeeName}} {{.EmployeeName}}{{end}},</p>
<p>Your approved <strong>{{.AbsenceType}}</strong> from {{.StartDate}} to {{.EndDate}} ({{.Days}} days) was revoked{{if .ReviewerName}} by {{.ReviewerName}}{{end}}. The days are back in your allowance.</p>
{{if .Reason}}<p>Reason given:</p>
<blockquote>{{.Reason}}</blockquote>
{{end}}<p><a href="{{.RequestURL}}">Open the request</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.RequestURL}}</p>
<p lang="bg">Одобреният ви отпуск от {{.StartDate}} до {{.EndDate}} е отменен.</p>`),
		Variables: []string{"EmployeeName", "AbsenceType", "StartDate", "EndDate", "Days", "ReviewerName", "Reason", "RequestURL"},
		Required:  []string{"AbsenceType", "StartDate", "EndDate", "Days", "RequestURL"},
	},
	{
		Key:     "hr.signing_failed",
		Subject: `Leave form not signed: {{.EmployeeName}}, {{.StartDate}} – {{.EndDate}}`,
		Body: styled(toneDanger, `Leave form not signed`, `<p>Hello{{if .RecipientName}} {{.RecipientName}}{{end}},</p>
<p>The leave form for {{.EmployeeName}}'s <strong>{{.AbsenceType}}</strong> from {{.StartDate}} to {{.EndDate}} was not signed ({{.Outcome}}). The request is pending again and needs a new review.</p>
<p><a href="{{.RequestURL}}">Open the request</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.RequestURL}}</p>
<p lang="bg">Формулярът за отпуск не е подписан; заявката отново очаква преглед.</p>`),
		Variables: []string{"RecipientName", "EmployeeName", "AbsenceType", "StartDate", "EndDate", "Outcome", "RequestURL"},
		Required:  []string{"EmployeeName", "AbsenceType", "StartDate", "EndDate", "Outcome", "RequestURL"},
	},
	{
		Key:     "hr.allowance_overdrawn",
		Subject: `Allowance overdrawn: {{.EmployeeName}}, {{.Year}}`,
		Body: styled(toneWarning, `Allowance overdrawn: {{.EmployeeName}}, {{.Year}}`, `<p>Hello,</p>
<p>An approved <strong>{{.AbsenceType}}</strong> left {{.EmployeeName}} with {{.Remaining}} days in {{.Year}}. Check the allowance.</p>
<p><a href="{{.RequestURL}}">Open the request</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.RequestURL}}</p>
<p lang="bg">Полагаемият отпуск на {{.EmployeeName}} за {{.Year}} е надвишен.</p>`),
		Variables: []string{"EmployeeName", "AbsenceType", "Year", "Remaining", "RequestURL"},
		Required:  []string{"EmployeeName", "AbsenceType", "Year", "Remaining", "RequestURL"},
	},
	{
		// teleport (go-tangra-teleport contracts/events-and-tasks.md): the
		// one-time invite link of a provisioned Teleport user. The caller
		// resolves the tangra user to an address; cluster_id is sent but not
		// shown.
		Key:     "teleport.invite",
		Subject: `Your Teleport account on {{.display_name}}`,
		Body: styled(toneInfo, `Your Teleport account on {{.display_name}}`, `<p>Hello,</p>
<p>A Teleport user, <strong>{{.teleport_username}}</strong>, was created for you on the cluster <strong>{{.display_name}}</strong> ({{.cluster_name}}). Open the link below to set your password and multi-factor authentication.</p>
<p><a href="{{.invite_url}}">Set up my Teleport account</a></p>
<p>If the link does not open, copy this address into your browser:<br>{{.invite_url}}</p>
<p>The link works once and expires at {{.expires_at}}. You can also use Teleport through the portal.</p>
<p>If you did not expect this message, tell your administrator.</p>`),
		Variables: []string{"invite_url", "expires_at", "teleport_username", "cluster_id", "display_name", "cluster_name"},
		Required:  []string{"invite_url", "expires_at", "teleport_username", "display_name", "cluster_name"},
		Secret:    []string{"invite_url"},
	},
	{
		// An alert rule matched a Teleport audit event (event_* variables,
		// count and window_minutes) or a module condition such as
		// resource_offline (resource_id, kind, hostname, offline_since).
		// Optional parts render only when given.
		Key:     "teleport.alert",
		Subject: `Teleport alert{{if .rule_name}} {{.rule_name}}{{end}}: {{.display_name}}`,
		Body: styled(toneDanger, `Teleport alert{{if .rule_name}}: {{.rule_name}}{{end}}`, `<p>Hello,</p>
<p>{{if .rule_name}}The alert rule <strong>{{.rule_name}}</strong> was triggered{{else}}An alert was raised{{end}} on the Teleport cluster <strong>{{.display_name}}</strong> ({{.cluster_name}}) at {{.time}}.</p>
{{if .summary}}<p>{{.summary}}</p>
{{end}}<ul>
<li>Condition: {{.condition}}</li>
{{if .event_type}}<li>Event: {{.event_type}}{{if .event_code}} ({{.event_code}}){{end}}</li>
{{end}}{{if .user}}<li>User: {{.user}}</li>
{{end}}{{if .resource}}<li>Resource: {{.resource}}{{if .kind}} ({{.kind}}){{end}}{{if .hostname}} on {{.hostname}}{{end}}</li>
{{end}}{{if .offline_since}}<li>Offline since: {{.offline_since}}</li>
{{end}}{{if and .count (ne .count "1")}}<li>{{.count}} events within {{.window_minutes}} minutes</li>
{{end}}</ul>
<p>Open the Teleport module in the portal for details.</p>`),
		Variables: []string{"condition", "rule_id", "rule_name", "cluster_id", "display_name", "cluster_name", "event_id", "event_type", "event_code",
			"user", "resource", "summary", "time", "count", "window_minutes", "resource_id", "kind", "hostname", "offline_since"},
		Required: []string{"condition", "display_name", "cluster_name", "time"},
	},
	{
		Key:     "teleport.cluster_unreachable",
		Subject: `Teleport cluster unreachable: {{.display_name}}`,
		Body: styled(toneDanger, `Teleport cluster unreachable: {{.display_name}}`, `<p>Hello,</p>
<p>The portal can no longer reach the Teleport cluster <strong>{{.display_name}}</strong> ({{.cluster_name}}).{{if .last_contact_at}} Last contact: {{.last_contact_at}}.{{end}}</p>
{{if .status_reason}}<p>{{.status_reason}}</p>
{{end}}<p>Status: {{.status}}. Check the cluster's address and the network path from the portal.</p>`),
		Variables: []string{"cluster_id", "display_name", "cluster_name", "status", "status_reason", "last_contact_at", "expires_at"},
		Required:  []string{"display_name", "cluster_name", "status", "status_reason"},
	},
	{
		// The management credential, or (credential=access_identity) the
		// access identity for portal terminals, nears or passed its expiry.
		Key:     "teleport.credential_expiring",
		Subject: `Teleport credential expiring: {{.display_name}}`,
		Body: styled(toneWarning, `Teleport credential expiring: {{.display_name}}`, `<p>Hello,</p>
<p>The {{if eq .credential "access_identity"}}access identity for portal terminals{{else}}management credential{{end}} of the Teleport cluster <strong>{{.display_name}}</strong> ({{.cluster_name}}) is about to expire or has expired{{if .expires_at}} (expiry: {{.expires_at}}){{end}}.</p>
{{if .status_reason}}<p>{{.status_reason}}</p>
{{end}}<p>Replace it in time: {{if eq .credential "access_identity"}}portal terminals stop working{{else}}the portal cannot manage the cluster{{end}} once it has expired.</p>
<p>Status: {{.status}}.</p>`),
		Variables: []string{"cluster_id", "display_name", "cluster_name", "status", "status_reason", "last_contact_at", "expires_at", "credential"},
		Required:  []string{"display_name", "cluster_name", "status", "status_reason"},
	},
}

// SeedResult counts what EnsureSystemTemplates did.
type SeedResult struct {
	Created   int
	Refreshed int
	Updated   int // unedited templates moved to the new built-in wording
}

// EnsureSystemTemplates inserts the system templates missing from the
// platform tenant and refreshes the built-in wording and variable sets of
// existing ones. A template nobody has edited (never saved by a user, or
// still the built-in wording) follows the built-in: its subject and body
// move to the new wording too. An operator's edit is never overwritten. A
// key that cannot be seeded (a template of that name already exists) does
// not stop the others; every failure is returned.
func (t *Templates) EnsureSystemTemplates(ctx context.Context, tenantID string) (SeedResult, error) {
	var res SeedResult
	var errs []error
	for _, st := range SystemTemplates {
		row, err := t.st.TemplateByKey(ctx, tenantID, st.Key)
		switch {
		case errors.Is(err, store.ErrNotFound):
			key := st.Key
			row = store.Template{ID: store.NewID(), TenantID: tenantID, Name: st.Key, ChannelType: channel.TypeEmail, Subject: st.Subject, Body: st.Body,
				Variables: st.Variables, SystemKey: &key, BuiltinSubject: st.Subject, BuiltinBody: st.Body, RequiredVariables: st.Required, SecretVariables: st.Secret}
			if err := t.st.InsertTemplate(ctx, row); err != nil {
				errs = append(errs, fmt.Errorf("notify: system template %s: %w", st.Key, err))
				continue
			}
			res.Created++
			t.emit(audit.Event{Type: audit.TemplateCreated, TenantID: tenantID, ActorKind: "system", ActorID: "system_templates", SubjectKind: "template", SubjectID: row.ID, Outcome: "ok",
				Details: map[string]any{"name": st.Key, "system_key": st.Key}})
		case err != nil:
			errs = append(errs, fmt.Errorf("notify: system template %s: %w", st.Key, err))
		default:
			follows := row.UpdatedBy == nil || (row.Subject == row.BuiltinSubject && row.Body == row.BuiltinBody)
			if row.BuiltinSubject != st.Subject || row.BuiltinBody != st.Body || !slices.Equal(row.Variables, st.Variables) ||
				!slices.Equal(row.RequiredVariables, st.Required) || !slices.Equal(row.SecretVariables, st.Secret) {
				row.BuiltinSubject, row.BuiltinBody, row.Variables, row.RequiredVariables, row.SecretVariables = st.Subject, st.Body, st.Variables, st.Required, st.Secret
				if err := t.st.SetTemplateBuiltin(ctx, row); err != nil {
					errs = append(errs, fmt.Errorf("notify: system template %s: %w", st.Key, err))
					continue
				}
				res.Refreshed++
			}
			if follows && (row.Subject != st.Subject || row.Body != st.Body) {
				row.Subject, row.Body = st.Subject, st.Body
				if err := t.st.UpdateTemplate(ctx, row); err != nil {
					errs = append(errs, fmt.Errorf("notify: system template %s: %w", st.Key, err))
					continue
				}
				res.Updated++
				t.emit(audit.Event{Type: audit.TemplateUpdated, TenantID: tenantID, ActorKind: "system", ActorID: "system_templates", SubjectKind: "template", SubjectID: row.ID, Outcome: "ok",
					Details: map[string]any{"name": row.Name, "system_key": st.Key, "builtin_wording": true}})
			}
		}
	}
	return res, errors.Join(errs...)
}

func contains(list []string, v string) bool { return slices.Contains(list, v) }
