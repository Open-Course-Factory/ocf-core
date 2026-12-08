package authorization_tests

// A challenge's theme picture: the challenges repo uploads it, core draws the
// card's text on it and serves it to the pages. Without one, the cards keep
// Labinux's own billboard.

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
)

func solidPNG(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, img))
	return out.Bytes()
}

func putBackground(t *testing.T, stack *matrixStack, actor, challengeID string, body []byte) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/challenges/"+challengeID+"/background", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actor)
	req.Header.Set("Content-Type", "image/png")
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec.Code
}

func TestChallengeBackground_AdminUploads_AnyoneReadsIt(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	var challenge scenarioModels.Challenge
	require.NoError(t, stack.db.First(&challenge, "number = 1").Error)
	id := challenge.ID.String()

	assert.Equal(t, http.StatusNotFound, getPublic(t, stack, "/api/v1/public/challenges/1/background.png").Code, "no picture yet")

	red := solidPNG(t, 1200, 630, color.RGBA{200, 0, 0, 255})
	assert.Equal(t, http.StatusForbidden, putBackground(t, stack, mxLearner, id, red), "a member cannot")
	assert.Equal(t, http.StatusBadRequest, putBackground(t, stack, mxAdmin, id, []byte("not a png")))
	assert.Equal(t, http.StatusBadRequest, putBackground(t, stack, mxAdmin, id, solidPNG(t, 800, 600, color.Black)), "the Open Graph size only")
	require.Equal(t, http.StatusNoContent, putBackground(t, stack, mxAdmin, id, red))

	rec := getPublic(t, stack, "/api/v1/public/challenges/1/background.png")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
	assert.Equal(t, red, rec.Body.Bytes())

	// The card's text is drawn on it: the corner stays the picture's.
	card := getPublic(t, stack, "/api/v1/public/challenges/1/card.png")
	require.Equal(t, http.StatusOK, card.Code)
	img, err := png.Decode(bytes.NewReader(card.Body.Bytes()))
	require.NoError(t, err)
	r, g, b, _ := img.At(1190, 620).RGBA()
	assert.Equal(t, [3]uint32{200, 0, 0}, [3]uint32{r >> 8, g >> 8, b >> 8})
}

// The admin list says which challenges have their own card picture, without
// the picture itself.
func TestChallengeEntity_SaysWhetherACardPictureIsStored(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	var challenge scenarioModels.Challenge
	require.NoError(t, stack.db.First(&challenge, "number = 1").Error)
	item := "/api/v1/challenges/" + challenge.ID.String()

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: item})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"has_card_background":false`)

	require.Equal(t, http.StatusNoContent, putBackground(t, stack, mxAdmin, challenge.ID.String(), solidPNG(t, 1200, 630, color.White)))
	for _, path := range []string{item, "/api/v1/challenges"} {
		code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path})
		require.Equal(t, http.StatusOK, code, body)
		assert.Contains(t, body, `"has_card_background":true`, path)
		assert.Less(t, len(body), 4096, "%s: the picture's bytes stay out of the answer", path)
	}
}
