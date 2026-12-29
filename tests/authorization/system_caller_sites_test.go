package authorization_tests

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// systemWriteSites are the functions allowed to write as the system, each
// with what triggers it. A new site needs a line here, read by a reviewer:
// the system passes every rule as an administrator does.
var systemWriteSites = map[string]string{
	"src/cli/course_generator.go:ParseFlags":                                  "the course generator CLI, run by an operator",
	"src/courses/hooks/cascadeDeleteHook.go:Execute":                          "the chapter, section and page cascade of a delete its rights hooks already admitted",
	"src/cron/classAutoArchive.go:ArchiveExpiredClasses":                      "the class auto-archive cron",
	"src/organizations/hooks/organizationHooks.go:archiveOrganizationClasses": "the cleanup of an organization delete",
	"src/payment/services/stripeService.go:CreateSubscriptionPlanInStripe":    "the plan's Stripe ids, from admin sync routes, the plan hook and the sync worker",
	"src/payment/services/stripeService.go:migratePriceIfDrifted":             "the plan's Stripe price id, from the admin price migration",
	"src/scenarios/services/challengeEvents.go:RecordChallengeEvent":          "anonymous challenge counts, the public route's input allowlisted and rate-limited",
}

// Every *AsSystem call in src/ sits in a function listed in systemWriteSites.
func TestSystemWrites_OnlyKnownFunctionsWriteAsTheSystem(t *testing.T) {
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(thisFile), "../..")
	found := map[string]bool{}

	err := filepath.WalkDir(filepath.Join(root, "src"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && strings.HasSuffix(sel.Sel.Name, "AsSystem") {
						found[filepath.ToSlash(rel)+":"+fn.Name.Name] = true
					}
				}
				return true
			})
		}
		return nil
	})
	require.NoError(t, err)

	for site := range found {
		assert.Contains(t, systemWriteSites, site, "%s writes as the system: list it in systemWriteSites", site)
	}
	for site := range systemWriteSites {
		assert.Contains(t, found, site, "%s no longer writes as the system: drop it from systemWriteSites", site)
	}
}
