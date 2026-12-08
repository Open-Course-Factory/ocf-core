package services

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	config "soli/formations/src/configuration"
	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/models"
)

// challengeMailCopy is the wording of the public challenges' mails in one
// language. The layout is the email templates' (emailServices.Challenge*Template).
type challengeMailCopy struct {
	weeklySubject, kicker, timeLine, cta, lastLine, timesLabel string
	why, unsubscribe                                           string
	confirmSubject, confirmSentence, confirmButton             string
	keepSubject, keepSentence, keepButton                      string
	signUpKeepSentence                                         string
}

// nbsp goes before a French colon.
const nbsp = " "

var challengeMailCopies = map[string]challengeMailCopy{
	"fr": {
		weeklySubject: "Défi #%d" + nbsp + ": %s",
		kicker:        "LE DÉFI DE LA SEMAINE · #%d",
		timeLine:      "%d minutes.",
		cta:           "Relever le défi",
		lastLine:      "La semaine dernière, vous avez résolu le défi #%d en %s.",
		timesLabel:    "Voir tous mes temps",
		why:           "Vous recevez cet e-mail parce que vous avez inscrit cette adresse sur %s.",
		unsubscribe:   "Se désinscrire",

		confirmSubject:     "Confirmez votre adresse",
		confirmSentence:    "Confirmez votre adresse pour recevoir chaque défi dès sa sortie.",
		signUpKeepSentence: "Confirmez votre adresse pour garder votre temps sur le défi #%d et recevoir chaque défi dès sa sortie.",
		confirmButton:      "Confirmer mon adresse",
		keepSubject:        "Gardez votre temps sur le défi #%d",
		keepSentence:       "Confirmez pour ajouter votre temps sur le défi #%d à vos temps.",
		keepButton:         "Garder mon temps",
	},
	"en": {
		weeklySubject: "Challenge #%d: %s",
		kicker:        "CHALLENGE OF THE WEEK · #%d",
		timeLine:      "%d minutes.",
		cta:           "Take the challenge",
		lastLine:      "Last week, you solved challenge #%d in %s.",
		timesLabel:    "See all my times",
		why:           "You get this email because this address was signed up on %s.",
		unsubscribe:   "Unsubscribe",

		confirmSubject:     "Confirm your address",
		confirmSentence:    "Confirm your address to get each challenge as soon as it is out.",
		signUpKeepSentence: "Confirm your address to keep your time on challenge #%d and get each challenge as soon as it is out.",
		confirmButton:      "Confirm my address",
		keepSubject:        "Keep your time on challenge #%d",
		keepSentence:       "Confirm to add your time on challenge #%d to your times.",
		keepButton:         "Keep my time",
	},
}

// challengeLinks are the addresses the mails link to, from the configuration.
type challengeLinks struct {
	site, front, logo string
}

func readChallengeLinks() challengeLinks {
	return challengeLinks{
		site:  strings.TrimRight(config.GetEnv("CHALLENGES_SITE_URL", "https://www.labinux.com"), "/"),
		front: FrontendBaseURL(),
		logo:  os.Getenv("CHALLENGE_MAIL_LOGO_URL"),
	}
}

// FrontendBaseURL is the platform's first front (FRONTEND_URL may list several).
func FrontendBaseURL() string {
	first, _, _ := strings.Cut(os.Getenv("FRONTEND_URL"), ",")
	return strings.TrimRight(strings.TrimSpace(first), "/")
}

func (l challengeLinks) page(path, token string) string {
	return l.front + path + "?t=" + url.QueryEscape(token)
}

func (l challengeLinks) siteHost() string {
	if u, err := url.Parse(l.site); err == nil && u.Host != "" {
		return strings.TrimPrefix(u.Host, "www.")
	}
	return l.site
}

// WeeklyMailPreviewToken stands in a preview's personal links, where a
// subscriber's token goes: visible, and unchanged by URL escaping.
const WeeklyMailPreviewToken = "PREVIEW-TOKEN"

// challengeMail is one rendered mail, ready for the mailer.
type challengeMail struct {
	subject, html, text string
	headers             map[string]string
}

// commonVars are the variables both templates share.
func commonVars(words challengeMailCopy, lang, subject, token string, links challengeLinks) map[string]any {
	return map[string]any{
		"Subject": subject, "Lang": lang, "LogoURL": links.logo,
		"Why": fmt.Sprintf(words.why, links.siteHost()), "UnsubscribeLabel": words.unsubscribe,
		"UnsubscribeURL": links.page("/challenges/unsubscribe", token),
	}
}

func renderChallengeMail(templates emailServices.TemplateService, name string, vars map[string]any, text string) (challengeMail, error) {
	// The template's subject is HTML-escaped; a header is not HTML.
	_, html, err := templates.RenderTemplate(name, vars)
	if err != nil {
		return challengeMail{}, err
	}
	return challengeMail{subject: vars["Subject"].(string), html: html, text: text, headers: map[string]string{
		"List-Unsubscribe": "<" + vars["UnsubscribeURL"].(string) + ">",
		// RFC 8058: the front's nginx hands this link's POST to OneClickUnsubscribe.
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}}, nil
}

// confirmMail asks subscriber to confirm: their address, keeping keptNumber's
// time, or both. keptNumber 0 keeps nothing.
func confirmMail(templates emailServices.TemplateService, subscriber *models.ChallengeSubscriber, token string, keptNumber int, links challengeLinks) (challengeMail, error) {
	words := challengeMailCopies[subscriber.Lang]
	subject, sentence, button := words.confirmSubject, words.confirmSentence, words.confirmButton
	switch {
	case subscriber.ConfirmedAt != nil:
		subject, sentence, button = fmt.Sprintf(words.keepSubject, keptNumber), fmt.Sprintf(words.keepSentence, keptNumber), words.keepButton
	case subscriber.ConfirmedAt == nil && keptNumber > 0:
		sentence = fmt.Sprintf(words.signUpKeepSentence, keptNumber)
	}
	vars := commonVars(words, subscriber.Lang, subject, token, links)
	vars["Sentence"], vars["ButtonLabel"], vars["ButtonURL"] = sentence, button, links.page("/challenges/confirm", token)
	text := strings.Join([]string{sentence, button + "\n" + vars["ButtonURL"].(string), textFooter(vars)}, "\n\n")
	return renderChallengeMail(templates, emailServices.ChallengeConfirmTemplate, vars, text)
}

// weeklyMail announces challenge to subscriber; last is their kept result on
// the challenge before it, or nil.
func weeklyMail(templates emailServices.TemplateService, subscriber *models.ChallengeSubscriber, token string, challenge *models.Challenge, last *models.ChallengeSubscriberResult, links challengeLinks) (challengeMail, error) {
	words := challengeMailCopies[subscriber.Lang]
	title, hook := challenge.TitleFr, challenge.HookFr
	if subscriber.Lang == "en" {
		title, hook = challenge.TitleEn, challenge.HookEn
	}
	vars := commonVars(words, subscriber.Lang, fmt.Sprintf(words.weeklySubject, challenge.Number, title), token, links)
	vars["Kicker"], vars["Title"], vars["Hook"] = fmt.Sprintf(words.kicker, challenge.Number), title, hook
	vars["TimeLine"], vars["LastLine"] = "", ""
	if challenge.EstimatedMinutes > 0 {
		vars["TimeLine"] = fmt.Sprintf(words.timeLine, challenge.EstimatedMinutes)
	}
	if last != nil && last.DurationSeconds != nil {
		vars["LastLine"] = fmt.Sprintf(words.lastLine, last.Number, formatRunTime(*last.DurationSeconds))
	}
	vars["ButtonLabel"], vars["ButtonURL"] = words.cta, fmt.Sprintf("%s/challenges/%d?src=mail", links.site, challenge.Number)
	vars["TimesLabel"], vars["TimesURL"] = words.timesLabel, links.page("/challenges/my-times", token)

	lines := []string{vars["Kicker"].(string), strings.TrimSpace(title + " " + vars["TimeLine"].(string)), hook,
		words.cta + "\n" + vars["ButtonURL"].(string), vars["LastLine"].(string),
		words.timesLabel + "\n" + vars["TimesURL"].(string), textFooter(vars)}
	return renderChallengeMail(templates, emailServices.ChallengeWeeklyTemplate, vars, joinNonEmpty(lines))
}

func textFooter(vars map[string]any) string {
	return "--\n" + vars["Why"].(string) + "\n" + vars["UnsubscribeLabel"].(string) + "\n" + vars["UnsubscribeURL"].(string)
}

func joinNonEmpty(lines []string) string {
	kept := lines[:0]
	for _, line := range lines {
		if line != "" {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n\n")
}

// formatRunTime writes a run's duration the way the result screen does:
// "4 min 12", or "45 s" under a minute.
func formatRunTime(seconds int) string {
	if seconds < 60 {
		return fmt.Sprintf("%d s", seconds)
	}
	return fmt.Sprintf("%d min %02d", seconds/60, seconds%60)
}
