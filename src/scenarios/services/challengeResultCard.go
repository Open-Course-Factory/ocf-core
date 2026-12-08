package services

import (
	"bytes"
	"fmt"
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
	// resultCardTextWidth keeps every line clear of the corner disc.
	resultCardTextWidth = 1000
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
func DrawChallengeResultCard(challenge *models.Challenge, result ChallengeResult) ([]byte, error) {
	card := image.NewRGBA(image.Rect(0, 0, resultCardWidth, resultCardHeight))
	draw.Draw(card, card.Bounds(), image.NewUniform(billboardBackground), image.Point{}, draw.Src)
	drawBrandDisc(card)

	drawText(card, resultCardBold, 40, resultCardText, 110, "Labinux")
	drawText(card, resultCardBold, 44, resultCardText, 230, fmt.Sprintf("Défi #%d · %s", challenge.Number, challenge.TitleFr))
	drawText(card, resultCardRegular, 50, resultCardText, 320, "J'ai réussi le défi en")
	drawText(card, resultCardBold, 110, billboardAccent, 440, formatRunTime(result.Seconds))
	drawText(card, resultCardRegular, 44, resultCardText, 515, sentence(frenchHintCount(result.Hints))+". Et vous\u00a0?")
	drawText(card, resultCardRegular, 30, resultCardMuted, 575, "Sans compte, dans votre navigateur")

	return encodeCard(card)
}

// DrawChallengeCard is challenge's own preview card as a PNG, for a link to
// it that carries no result: its number, title and hook on the billboard.
func DrawChallengeCard(challenge *models.Challenge) ([]byte, error) {
	card := image.NewRGBA(image.Rect(0, 0, resultCardWidth, resultCardHeight))
	draw.Draw(card, card.Bounds(), image.NewUniform(billboardBackground), image.Point{}, draw.Src)
	drawBrandDisc(card)

	drawText(card, resultCardBold, 40, resultCardText, 110, "Labinux")
	drawText(card, resultCardBold, 44, billboardAccent, 230, fmt.Sprintf("Défi #%d", challenge.Number))
	drawText(card, resultCardBold, 72, resultCardText, 320, challenge.TitleFr)
	for i, line := range wrapLines(resultCardRegular, 36, challenge.HookFr, resultCardTextWidth, 3) {
		drawText(card, resultCardRegular, 36, resultCardMuted, 390+i*48, line)
	}
	drawText(card, resultCardRegular, 30, resultCardMuted, 575, "Sans compte, dans votre navigateur")
	return encodeCard(card)
}

// wrapLines cuts text into at most maxLines lines no wider than width; the
// last one holds the rest, which drawText cuts with an ellipsis.
func wrapLines(f *opentype.Font, size float64, text string, width, maxLines int) []string {
	face := resultCardFace(f, size)
	defer face.Close()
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
	defer face.Close()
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
