package scenarioController

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// requestLocale is the language the request asks for, from its
// Accept-Language: the primary subtag of the first entry, "fr" for
// "fr-FR,fr;q=0.9". "" when it names none.
func requestLocale(ctx *gin.Context) string {
	first, _, _ := strings.Cut(ctx.GetHeader("Accept-Language"), ",")
	tag, _, _ := strings.Cut(first, ";")
	primary, _, _ := strings.Cut(strings.TrimSpace(tag), "-")
	return strings.ToLower(primary)
}
