package authorization_tests

// A shared result: the run's info signs its time and hints, and a link
// carrying that signature gets a link preview of the result itself.

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
)

// resultShareOf is the result_share of run's info, "" when it has none.
func resultShareOf(t *testing.T, stack *matrixStack, run seededGuestRun) string {
	t.Helper()
	code, body := stack.do(t, run.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + run.id.String() + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	var out struct {
		ResultShare string `json:"result_share"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	return out.ResultShare
}

func TestChallengeResultShare_SessionInfo_SignsPlausibleTimesOnly(t *testing.T) {
	stack := subscriberStack(t)
	run := completedGuestRun(t, stack.db, 7)

	share := resultShareOf(t, stack, run)
	assert.Regexp(t, `^145\.2\.[A-Za-z0-9_-]{22}$`, share, "seconds with the two hints' penalty, hints, then the signature")

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", 200).Error)
	assert.Empty(t, resultShareOf(t, stack, run), "an implausible time is never signed")

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", 0).Error)
	t.Setenv("CHALLENGE_LINK_KEY", "")
	assert.Empty(t, resultShareOf(t, stack, run), "without the link key nothing is signed")
}

func getPublic(t *testing.T, stack *matrixStack, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestChallengeResultShare_OpenGraph_ShowsTheSignedResultOnly(t *testing.T) {
	stack := subscriberStack(t)
	share := resultShareOf(t, stack, completedGuestRun(t, stack.db, 7))
	otherShare := resultShareOf(t, stack, completedGuestRun(t, stack.db, 8))
	og := func(r string) string {
		rec := getPublic(t, stack, "/api/v1/public/og?path=/challenges/7&r="+url.QueryEscape(r))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	tags := og(share)
	assert.Contains(t, tags, `<meta property="og:title" content="Défi #7 · Le serveur · 2 min 25, 2 indices">`)
	assert.Contains(t, tags, `<meta property="og:image" content="https://app.example.com/challenges/7/result.png?r=`+share+`">`)
	assert.Contains(t, tags, `<meta property="og:url" content="https://app.example.com/challenges/7?r=`+share+`">`, "a crawler re-reading og:url keeps the result")

	forged := strings.Replace(share, "145.", "14.", 1)
	for name, r := range map[string]string{"forged time": forged, "another challenge's": otherShare, "garbage": "x.y", "none": ""} {
		tags := og(r)
		assert.Contains(t, tags, `<meta property="og:title" content="Défi #7 · Le serveur · Labinux">`, name)
		assert.NotContains(t, tags, "result.png", name)
		assert.Contains(t, tags, `<meta property="og:url" content="https://app.example.com/challenges/7">`, name)
	}
}

func TestChallengeResultShare_Image_DrawnForASignedResultOnly(t *testing.T) {
	stack := subscriberStack(t)
	share := resultShareOf(t, stack, completedGuestRun(t, stack.db, 7))

	rec := getPublic(t, stack, "/api/v1/public/challenges/7/result.png?r="+url.QueryEscape(share))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
	assert.Contains(t, rec.Header().Get("Cache-Control"), "public")
	card, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 1200, 630), card.Bounds(), "the size link previews draw")
	again := getPublic(t, stack, "/api/v1/public/challenges/7/result.png?r="+url.QueryEscape(share))
	assert.Equal(t, rec.Body.Bytes(), again.Body.Bytes(), "one link, one picture: caches may keep it")

	forged := strings.Replace(share, "145.", "14.", 1)
	assert.Equal(t, http.StatusNotFound, getPublic(t, stack, "/api/v1/public/challenges/7/result.png?r="+url.QueryEscape(forged)).Code)
	assert.Equal(t, http.StatusNotFound, getPublic(t, stack, "/api/v1/public/challenges/7/result.png").Code)
	assert.Equal(t, http.StatusNotFound, getPublic(t, stack, "/api/v1/public/challenges/99/result.png?r="+url.QueryEscape(share)).Code)
}

func TestChallengeResultShare_Challenge_CarriesTheSignedResultOnly(t *testing.T) {
	stack := subscriberStack(t)
	share := resultShareOf(t, stack, completedGuestRun(t, stack.db, 7))
	otherShare := resultShareOf(t, stack, completedGuestRun(t, stack.db, 8))
	sharedResult := func(r string) map[string]any {
		rec := getPublic(t, stack, "/api/v1/public/challenges/7?r="+url.QueryEscape(r))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			SharedResult map[string]any `json:"shared_result"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.SharedResult
	}

	assert.Equal(t, map[string]any{"seconds": float64(145), "hints": float64(2), "level": "discovery"}, sharedResult(share),
		"the page a shared link opens shows the time to beat")
	forged := strings.Replace(share, "145.", "14.", 1)
	for name, r := range map[string]string{"forged time": forged, "another challenge's": otherShare, "garbage": "x.y", "none": ""} {
		assert.Nil(t, sharedResult(r), name)
	}
}

func TestChallengeResultShare_OpenGraph_DrawsAChallengeWithoutItsOwnPicture(t *testing.T) {
	stack := subscriberStack(t)
	completedGuestRun(t, stack.db, 7)
	og := func() string {
		rec := getPublic(t, stack, "/api/v1/public/og?path=/challenges/7")
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	assert.Contains(t, og(), `<meta property="og:image" content="https://app.example.com/challenges/7/card.png">`)

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("og_image_url", "https://cdn.example.com/7.png").Error)
	assert.Contains(t, og(), `<meta property="og:image" content="https://cdn.example.com/7.png">`, "a challenge's own picture wins")
}

func TestChallengeResultShare_OpenGraph_ListPageShowsTheLatestChallenge(t *testing.T) {
	stack := subscriberStack(t)
	completedGuestRun(t, stack.db, 7)
	og := func(query string) string {
		rec := getPublic(t, stack, "/api/v1/public/og?path=/challenges"+query)
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	tags := og("")
	assert.Contains(t, tags, `<meta property="og:title" content="Les défis Labinux · Un défi Linux chaque mardi">`)
	assert.Contains(t, tags, `<meta property="og:image" content="https://app.example.com/challenges/7/card.png">`)
	assert.Contains(t, tags, `<meta property="og:url" content="https://app.example.com/challenges">`)

	tags = og("&lang=en")
	assert.Contains(t, tags, `<meta property="og:title" content="Labinux challenges · A Linux challenge every Tuesday">`)
	assert.Contains(t, tags, `<meta property="og:image" content="https://app.example.com/challenges/7/card.png?lang=en">`)
	assert.Contains(t, tags, `<meta property="og:url" content="https://app.example.com/challenges?lang=en">`)

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("og_image_url", "https://cdn.example.com/7.png").Error)
	assert.Contains(t, og(""), `<meta property="og:image" content="https://cdn.example.com/7.png">`, "the latest challenge's own picture wins")
}

func TestChallengeResultShare_Card_DrawsAPublishedChallenge(t *testing.T) {
	stack := subscriberStack(t)
	completedGuestRun(t, stack.db, 7)

	rec := getPublic(t, stack, "/api/v1/public/challenges/7/card.png")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
	card, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 1200, 630), card.Bounds())
	assert.Equal(t, http.StatusNotFound, getPublic(t, stack, "/api/v1/public/challenges/99/card.png").Code)
}

func TestChallengeResultShare_OpenGraph_SpeaksTheSharersLanguage(t *testing.T) {
	stack := subscriberStack(t)
	share := resultShareOf(t, stack, completedGuestRun(t, stack.db, 7))
	og := func(query string) string {
		rec := getPublic(t, stack, "/api/v1/public/og?path=/challenges/7&"+query)
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	tags := og("lang=en")
	assert.Contains(t, tags, `<meta property="og:title" content="Challenge #7 · The server · Labinux">`)
	assert.Contains(t, tags, `<meta property="og:image" content="https://app.example.com/challenges/7/card.png?lang=en">`)
	assert.Contains(t, tags, `<meta property="og:url" content="https://app.example.com/challenges/7?lang=en">`)

	tags = og("lang=en&r=" + url.QueryEscape(share))
	assert.Contains(t, tags, `<meta property="og:title" content="Challenge #7 · The server · 2 min 25, 2 hints">`)
	assert.Contains(t, tags, `<meta property="og:image" content="https://app.example.com/challenges/7/result.png?r=`+share+`&amp;lang=en">`)
	assert.Contains(t, tags, `<meta property="og:url" content="https://app.example.com/challenges/7?r=`+share+`&amp;lang=en">`)

	assert.Contains(t, og("lang=de"), `<meta property="og:title" content="Défi #7 · Le serveur · Labinux">`, "any other language reads French")
	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("title_en", "").Error)
	assert.Contains(t, og("lang=en"), `<meta property="og:title" content="Challenge #7 · Le serveur · Labinux">`, "a missing translation falls back to French")
}

func TestChallengeResultShare_Pictures_SpeakTheSharersLanguage(t *testing.T) {
	stack := subscriberStack(t)
	share := resultShareOf(t, stack, completedGuestRun(t, stack.db, 7))
	for _, path := range []string{"/api/v1/public/challenges/7/card.png", "/api/v1/public/challenges/7/result.png?r=" + url.QueryEscape(share) + "&"} {
		if !strings.Contains(path, "?") {
			path += "?"
		}
		fr := getPublic(t, stack, path+"lang=fr")
		en := getPublic(t, stack, path+"lang=en")
		require.Equal(t, http.StatusOK, en.Code, path)
		assert.NotEqual(t, fr.Body.Bytes(), en.Body.Bytes(), "the English picture differs: %s", path)
	}
}
