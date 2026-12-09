package services

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"soli/formations/src/scenarios/models"
)

// The result card a shared link previews: the front's share card
// (ChallengeResultCard.vue) at the 1200x630 Open Graph size,
// with its colors (variables.css, --color-billboard-*, --gradient-brand).
const (
	resultCardWidth  = 1200
	resultCardHeight = 630
	resultCardMargin = 64
	// resultCardTextWidth keeps every line in the left part of the card: the
	// right part is the theme picture's (or the corner disc's).
	resultCardTextWidth = 680
)

var (
	billboardBackground = color.RGBA{0x0f, 0x17, 0x2a, 0xff}
	billboardAccent     = color.RGBA{0xfe, 0xe1, 0x40, 0xff}
	brandPink           = color.RGBA{0xfa, 0x70, 0x9a, 0xff}
	resultCardText      = color.White
	resultCardMuted     = color.RGBA{0xcb, 0xd5, 0xe1, 0xff}
)

var (
	resultCardBold    = mustParseFont(gobold.TTF)
	resultCardRegular = mustParseFont(goregular.TTF)
)

func mustParseFont(ttf []byte) *opentype.Font {
	parsed, err := opentype.Parse(ttf)
	if err != nil {
		panic(err)
	}
	return parsed
}

func resultCardFace(f *opentype.Font, size float64) font.Face {
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err) // only for an invalid size, a constant here
	}
	return face
}

// DrawChallengeResultCard is result's card as a PNG: the same bytes for the
// same challenge and result, so caches may keep it.
func DrawChallengeResultCard(challenge *models.Challenge, result ChallengeResult, words ShareWords) ([]byte, error) {
	card := newCard(challenge)
	drawText(card, resultCardBold, 40, resultCardText, 110, "Labinux")
	drawText(card, resultCardBold, 34, billboardAccent, 195, words.LevelKicker(challenge.Number, result.Level))
	drawText(card, resultCardBold, 34, resultCardText, 240, words.Title(challenge))
	drawText(card, resultCardRegular, 50, resultCardText, 320, words.solvedIn)
	drawText(card, resultCardBold, 110, billboardAccent, 440, formatRunTime(result.Seconds))
	drawText(card, resultCardRegular, 44, resultCardText, 515, sentence(words.HintCount(result.Hints))+". "+words.yourTurn)
	drawText(card, resultCardRegular, 30, resultCardMuted, 575, words.noAccount)

	return encodeCard(card)
}

// DrawChallengeCard is challenge's own preview card as a PNG, for a link to
// it that carries no result: its number, title and hook on the billboard.
func DrawChallengeCard(challenge *models.Challenge, words ShareWords) ([]byte, error) {
	card := newCard(challenge)
	drawText(card, resultCardBold, 40, resultCardText, 110, "Labinux")
	drawText(card, resultCardBold, 44, billboardAccent, 250, words.Kicker(challenge.Number))
	// The title on two lines at most, then the hook on the lines left above the
	// footer, its last one ending in an ellipsis when the hook runs longer.
	title := wrapLines(resultCardBold, 60, words.Title(challenge), resultCardTextWidth, 2)
	for i, line := range title {
		drawText(card, resultCardBold, 60, resultCardText, 325+i*68, line)
	}
	hookTop := 325 + len(title)*68 + 10
	hookLines := max(1, (540-hookTop)/40+1)
	for i, line := range wrapLines(resultCardRegular, 30, words.Hook(challenge), resultCardTextWidth, hookLines) {
		drawText(card, resultCardRegular, 30, resultCardMuted, hookTop+i*40, line)
	}
	drawText(card, resultCardRegular, 30, resultCardMuted, 575, words.noAccount)
	return encodeCard(card)
}

// wrapLines cuts text into at most maxLines lines no wider than width; the
// last one holds the rest, which drawText cuts with an ellipsis.
func wrapLines(f *opentype.Font, size float64, text string, width, maxLines int) []string {
	face := resultCardFace(f, size)
	defer func() { _ = face.Close() }()
	drawer := font.Drawer{Face: face}
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		next := strings.TrimSpace(line + " " + word)
		if line != "" && drawer.MeasureString(next).Ceil() > width {
			lines = append(lines, line)
			next = word
		}
		line = next
	}
	if line != "" {
		lines = append(lines, line)
	}
	if len(lines) > maxLines {
		lines = append(lines[:maxLines-1], strings.Join(lines[maxLines-1:], " "))
	}
	return lines
}

// ErrInvalidChallengeBackground: a card background must be a 1200x630 PNG.
var ErrInvalidChallengeBackground = errors.New("a challenge's card background must be a 1200x630 PNG")

// ChallengeBackgroundMaxBytes caps an uploaded card background.
const ChallengeBackgroundMaxBytes = 4 << 20

// CheckChallengeBackground says whether picture can be a challenge's card
// background: a PNG at the cards' own size, so text never lands on its art.
func CheckChallengeBackground(picture []byte) error {
	config, format, err := image.DecodeConfig(bytes.NewReader(picture))
	if err != nil || format != "png" || config.Width != resultCardWidth || config.Height != resultCardHeight {
		return ErrInvalidChallengeBackground
	}
	return nil
}

// newCard is the picture to draw a card's text on: the challenge's theme
// picture, or Labinux's billboard with its corner disc when it has none.
func newCard(challenge *models.Challenge) *image.RGBA {
	card := image.NewRGBA(image.Rect(0, 0, resultCardWidth, resultCardHeight))
	if len(challenge.CardBackground) > 0 {
		if background, err := png.Decode(bytes.NewReader(challenge.CardBackground)); err == nil {
			draw.Draw(card, card.Bounds(), background, image.Point{}, draw.Src)
			return card
		}
	}
	draw.Draw(card, card.Bounds(), image.NewUniform(billboardBackground), image.Point{}, draw.Src)
	drawBrandDisc(card)
	return card
}

func encodeCard(card *image.RGBA) ([]byte, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, card); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// drawBrandDisc is the card's corner disc, pink at its top to yellow below.
func drawBrandDisc(card *image.RGBA) {
	const radius, centerX, centerY = 260, resultCardWidth - 40, -60
	for y := 0; y < centerY+radius; y++ {
		shade := blend(brandPink, billboardAccent, float64(y-(centerY-radius))/float64(2*radius))
		for x := centerX - radius; x < resultCardWidth; x++ {
			if dx, dy := x-centerX, y-centerY; dx*dx+dy*dy <= radius*radius {
				card.SetRGBA(x, y, shade)
			}
		}
	}
}

// sentence capitalizes text's first letter: "sans indice" opens a line.
func sentence(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

func blend(from, to color.RGBA, at float64) color.RGBA {
	mix := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*at) }
	return color.RGBA{mix(from.R, to.R), mix(from.G, to.G), mix(from.B, to.B), 0xff}
}

// drawText draws one line from the left margin, cut with an ellipsis where
// it would run under the corner disc: a long title stays on its line.
func drawText(card *image.RGBA, f *opentype.Font, size float64, ink color.Color, baseline int, text string) {
	face := resultCardFace(f, size)
	defer func() { _ = face.Close() }()
	drawer := font.Drawer{Dst: card, Src: image.NewUniform(ink), Face: face, Dot: fixed.P(resultCardMargin, baseline)}
	drawer.DrawString(fitLine(&drawer, text, resultCardTextWidth))
}

// fitLine is text, or its longest prefix ending in "…" no wider than width.
func fitLine(drawer *font.Drawer, text string, width int) string {
	if drawer.MeasureString(text).Ceil() <= width {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 && drawer.MeasureString(string(runes)+"…").Ceil() > width {
		runes = runes[:len(runes)-1]
	}
	return strings.TrimSpace(string(runes)) + "…"
}
