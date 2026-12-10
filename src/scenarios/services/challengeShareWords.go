package services

import (
	"fmt"

	"soli/formations/src/scenarios/models"
)

// ShareWords are the words a shared challenge link speaks, in its tags and
// pictures: the sharer's language, carried by the link (?lang=en).
type ShareWords struct {
	// Lang is "fr" or "en".
	Lang                                     string
	challenge, solvedIn, yourTurn, noAccount string
	noHint, oneHint, manyHints               string
	expert                                   string
	// listTitle and listHook preview the challenges' list page.
	listTitle, listHook string
}

var shareWords = map[string]ShareWords{
	"fr": {Lang: "fr", challenge: "Défi", solvedIn: "J'ai réussi le défi en", yourTurn: "Et vous ?",
		noAccount: "Sans compte, dans votre navigateur", noHint: "sans indice", oneHint: "1 indice", manyHints: "%d indices", expert: "Expert",
		listTitle: "Les défis Labinux · Un défi Linux chaque mardi",
		listHook:  "Chaque mardi, un nouveau défi Linux gratuit, à jouer dans le navigateur, sans compte."},
	"en": {Lang: "en", challenge: "Challenge", solvedIn: "I solved the challenge in", yourTurn: "Can you beat it?",
		noAccount: "No account, in your browser", noHint: "no hints", oneHint: "1 hint", manyHints: "%d hints", expert: "Expert",
		listTitle: "Labinux challenges · A Linux challenge every Tuesday",
		listHook:  "A new free Linux challenge every Tuesday, played in your browser, no account needed."},
}

// ShareWordsFor is lang's words; any language but English reads French, the
// challenges' own.
func ShareWordsFor(lang string) ShareWords {
	if words, ok := shareWords[lang]; ok {
		return words
	}
	return shareWords["fr"]
}

// HintCount matches the result screen's card: "sans indice", "1 indice".
func (w ShareWords) HintCount(hints int) string {
	switch hints {
	case 0:
		return w.noHint
	case 1:
		return w.oneHint
	}
	return fmt.Sprintf(w.manyHints, hints)
}

// Kicker is "Défi #3".
func (w ShareWords) Kicker(number int) string {
	return fmt.Sprintf("%s #%d", w.challenge, number)
}

// LevelKicker is the kicker of a result at level: "Défi #3 · Expert". The
// discovery level stays unnamed, as on a challenge that has no other.
func (w ShareWords) LevelKicker(number int, level string) string {
	if level == models.ChallengeLevelExpert {
		return w.Kicker(number) + " · " + w.expert
	}
	return w.Kicker(number)
}

// Title is the challenge's title in these words' language, the French one
// while it has no translation.
func (w ShareWords) Title(challenge *models.Challenge) string {
	if w.Lang == "en" && challenge.TitleEn != "" {
		return challenge.TitleEn
	}
	return challenge.TitleFr
}

// Hook is the challenge's hook, as Title.
func (w ShareWords) Hook(challenge *models.Challenge) string {
	if w.Lang == "en" && challenge.HookEn != "" {
		return challenge.HookEn
	}
	return challenge.HookFr
}

// ListTitle and ListHook preview the challenges' list page.
func (w ShareWords) ListTitle() string { return w.listTitle }
func (w ShareWords) ListHook() string  { return w.listHook }
