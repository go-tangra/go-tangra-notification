package notify

import (
	"regexp"
	"strings"
)

// Built-in e-mails share one look (as deployer.deployment_finished): a
// coloured banner saying what happened, the main link as a button, quoted
// text and the copy-the-address hint set apart. Styles are inline and static
// (mail clients drop <style>; html/template refuses dynamic CSS).

type tone struct{ bg, border, fg, icon string }

var (
	toneInfo    = tone{"#ddf4ff", "#0969da", "#0a3069", ""}
	toneSuccess = tone{"#dafbe1", "#1a7f37", "#0f5323", "✔ "}
	toneWarning = tone{"#fff8c5", "#bf8700", "#6c4400", "⚠ "}
	toneDanger  = tone{"#ffebe9", "#cf222e", "#82071e", "✖ "}
)

const (
	frameStart = `<div style="font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:14px;line-height:1.5;color:#1f2328;max-width:640px">` + "\n"
	frameEnd   = "\n</div>"
)

// primaryLink is a paragraph holding only a link to a template variable.
var primaryLink = regexp.MustCompile(`<p><a href="(\{\{\.[A-Za-z_]+\}\})">([^<]+)</a></p>`)

// styled frames body under a banner of tone t titled title (template
// expressions allowed), turning its link paragraphs into buttons.
func styled(t tone, title, body string) string {
	b := primaryLink.ReplaceAllString(body, `<p style="margin:16px 0"><a href="$1" style="display:inline-block;background:`+t.border+`;color:#ffffff;text-decoration:none;padding:8px 16px;border-radius:6px;font-weight:600">$2</a></p>`)
	b = strings.ReplaceAll(b, "<blockquote>", `<blockquote style="margin:8px 0 16px;padding:8px 12px;border-left:4px solid #d1d9e0;background:#f6f8fa;color:#1f2328">`)
	b = strings.ReplaceAll(b, "<p>If the link does not open", `<p style="color:#59636e;font-size:12px">If the link does not open`)
	b = strings.ReplaceAll(b, `<p lang="bg">`, `<p lang="bg" style="color:#59636e">`)
	banner := `<div style="background:` + t.bg + `;border-left:6px solid ` + t.border + `;color:` + t.fg + `;padding:12px 16px;border-radius:6px;margin:0 0 16px"><strong style="font-size:16px">` + t.icon + title + `</strong></div>` + "\n"
	return frameStart + banner + b + frameEnd
}

// framed sets body in the common font without a banner.
func framed(body string) string { return frameStart + body + frameEnd }
