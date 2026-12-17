package oauth

import (
	"html/template"
	"net/http"
)

// pageCSP allows no scripts and no outside content. It deliberately has no
// form-action directive: a form-action list breaks Gemini's sign-in, whose
// redirect address is a Google relay that redirects again.
const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"

const pageStyle = `
:root { --bg:#f6f7f9; --card:#fff; --text:#1d2330; --muted:#5d6677; --line:#dfe3ea; --accent:#2f5fd0; --accent-text:#fff; --danger:#b3261e; }
@media (prefers-color-scheme: dark) { :root { --bg:#14171d; --card:#1c2029; --text:#e6e9ef; --muted:#9aa3b2; --line:#2c3240; --accent:#6d95f5; --accent-text:#0b1020; --danger:#ff8a80; } }
* { box-sizing: border-box; }
body { margin:0; font:15px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif; background:var(--bg); color:var(--text); }
main { max-width:520px; margin:40px auto; padding:24px; background:var(--card); border:1px solid var(--line); border-radius:12px; }
h1 { font-size:20px; margin:0 0 12px; }
p { margin:0 0 12px; }
.muted { color:var(--muted); font-size:13px; }
.error { color:var(--danger); font-weight:600; }
label { display:block; font-size:13px; color:var(--muted); margin:16px 0 6px; }
input { width:100%; padding:8px 10px; border:1px solid var(--line); border-radius:8px; background:var(--bg); color:var(--text); font:inherit; }
.buttons { display:flex; gap:8px; margin-top:16px; }
button, a.button { padding:8px 16px; border-radius:8px; border:1px solid var(--line); background:var(--card); color:var(--text); font:inherit; cursor:pointer; text-decoration:none; }
button.primary, a.button { background:var(--accent); border-color:var(--accent); color:var(--accent-text); }
`

type hiddenField struct{ Name, Value string }

type consentPage struct {
	AppName, Host, RedirectHost, Error string
	Fields                             []hiddenField
}

var consentTmpl = template.Must(template.New("consent").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>Allow {{.AppName}}?</title><style>` + pageStyle + `</style></head>
<body><main>
<h1>Allow {{.AppName}} to use DataGate?</h1>
<p><b>{{.AppName}}</b> wants to connect to DataGate at <b>{{.Host}}</b>.</p>
<p>It gets what DataGate's switches allow: the folders you turned on, and GitHub if it is on. Revoking the app, or making a new link, in DataGate's settings cuts it off at once.</p>
<p class="muted">After you answer, your browser goes back to {{.RedirectHost}}.</p>
{{if .Error}}<p class="error">{{.Error}}</p>{{end}}
<form method="post" autocomplete="off">
{{range .Fields}}<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{end}}<label for="key">Your DataGate link, from the settings page</label>
<input id="key" name="client_key" type="password" spellcheck="false" autocomplete="off" required autofocus>
<div class="buttons"><button class="primary" type="submit" name="decision" value="allow">Allow</button>
<button type="submit" name="decision" value="deny" formnovalidate>Deny</button></div>
</form>
<p class="muted" style="margin-top:16px">Only allow an app you are adding yourself right now. If you did not just add this server to an app, press Deny.</p>
</main></body></html>`))

var errorTmpl = template.Must(template.New("error").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>Sign-in problem</title><style>` + pageStyle + `</style></head>
<body><main><h1>Sign-in problem</h1><p>{{.}}</p></main></body></html>`))

// The address is put in both a refresh tag and a link. html/template
// escapes the refresh tag's value as plain attribute text, and the link's
// value as a URL.
var continueTmpl = template.Must(template.New("continue").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<meta http-equiv="refresh" content="{{.Refresh}}">
<title>Returning to the app</title><style>` + pageStyle + `</style></head>
<body><main><h1>Returning to the app…</h1>
<p>If nothing happens, press Continue.</p>
<div class="buttons"><a class="button" href="{{.URL}}">Continue</a></div></main></body></html>`))

func pageHeaders(w http.ResponseWriter, status int) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", pageCSP)
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	w.WriteHeader(status)
}

func showConsent(w http.ResponseWriter, status int, p consentPage) {
	pageHeaders(w, status)
	_ = consentTmpl.Execute(w, p)
}

func showError(w http.ResponseWriter, status int, msg string) {
	pageHeaders(w, status)
	_ = errorTmpl.Execute(w, msg)
}

func showContinue(w http.ResponseWriter, target string) {
	w.Header().Set("Location", target)
	pageHeaders(w, http.StatusSeeOther)
	_ = continueTmpl.Execute(w, struct {
		Refresh string
		URL     template.URL
	}{"0;url=" + target, template.URL(target)})
}
