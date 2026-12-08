package services

// The public challenges' mails. The copy comes from the caller in the
// subscriber's language (scenarios/services/challengeMail.go); these hold only
// the layout. Email-safe: tables, inline styles, and a solid colour under
// every gradient for the clients that drop background-image.

// ChallengeWeeklyTemplate is the mail announcing a new challenge, sent when it is published.
const ChallengeWeeklyTemplate = "challenge_weekly"

// ChallengeConfirmTemplate asks to confirm an address, or to keep a run's time.
const ChallengeConfirmTemplate = "challenge_confirm"

const challengeMailHead = `<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>{{.Subject}}</title>
</head>
<body style="margin:0;padding:0;background-color:#f8fafc;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color:#f8fafc;">
<tr><td align="center" style="padding:24px 12px;">
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" style="width:100%;max-width:600px;background-color:#ffffff;border:1px solid #e2e8f0;border-radius:12px;font-family:Inter,Arial,Helvetica,sans-serif;color:#334155;">
<tr><td style="padding:22px 28px;border-bottom:1px solid #e2e8f0;">{{if .LogoURL}}<img src="{{.LogoURL}}" alt="Labinux" width="119" height="30" style="display:block;border:0;height:30px;width:119px;">{{else}}<span style="font-size:22px;font-weight:800;color:#0f172a;">Labinux</span>{{end}}</td></tr>
`

const challengeMailFoot = `<tr><td bgcolor="#f8fafc" style="background-color:#f8fafc;padding:16px 28px 22px;border-top:1px solid #e2e8f0;font-size:13px;line-height:1.5;color:#475569;">{{.Why}} <a href="{{.UnsubscribeURL}}" style="color:#475569;">{{.UnsubscribeLabel}}</a></td></tr>
</table>
</td></tr>
</table>
</body>
</html>`

// challengeMailButton is the gradient pill button, solid yellow underneath.
const challengeMailButton = `<table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr><td bgcolor="#fee140" style="background-color:#fee140;background-image:linear-gradient(184.78deg,#fa709a 7.64%,#fee140 120.07%);border-radius:50px;">
<a href="{{.ButtonURL}}" style="display:inline-block;padding:13px 24px;font-size:16px;font-weight:800;color:#0f172a;text-decoration:none;">{{.ButtonLabel}}</a>
</td></tr></table>`

func getChallengeWeeklyTemplate() string {
	return challengeMailHead + `<tr><td bgcolor="#0f172a" style="background-color:#0f172a;padding:30px 28px;color:#ffffff;">
<table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr><td bgcolor="#fee140" style="background-color:#fee140;background-image:linear-gradient(184.78deg,#fa709a 7.64%,#fee140 120.07%);border-radius:50px;padding:5px 11px;font-size:12px;font-weight:800;letter-spacing:0.08em;color:#0f172a;">{{.Kicker}}</td></tr></table>
<div style="padding-top:12px;font-size:32px;line-height:1.08;font-weight:800;letter-spacing:-0.02em;color:#ffffff;">{{.Title}}{{if .TimeLine}}<br><span style="color:#fee140;">{{.TimeLine}}</span>{{end}}</div>
{{if .Hook}}<div style="padding-top:12px;font-size:16px;line-height:1.55;color:#cbd5e1;">{{.Hook}}</div>{{end}}
<div style="padding-top:18px;">` + challengeMailButton + `</div>
</td></tr>
<tr><td style="padding:20px 28px;font-size:15px;line-height:1.55;">
{{if .LastLine}}<p style="margin:0 0 10px;">{{.LastLine}}</p>{{end}}
<a href="{{.TimesURL}}" style="color:#2563eb;font-weight:600;">{{.TimesLabel}}</a>
</td></tr>
` + challengeMailFoot
}

func getChallengeConfirmTemplate() string {
	return challengeMailHead + `<tr><td style="padding:28px;font-size:16px;line-height:1.55;color:#334155;">
<p style="margin:0 0 20px;">{{.Sentence}}</p>
` + challengeMailButton + `
</td></tr>
` + challengeMailFoot
}
