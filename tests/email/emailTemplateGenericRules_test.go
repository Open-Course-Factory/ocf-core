// tests/email/emailTemplateGenericRules_test.go
//
// Issue #606: EmailTemplate is written through the generic CRUD routes, so the
// rules must run there — an unparsable subject/body breaks every email sent
// from that template, and deleting a system template breaks the code that
// sends it by name. These drive the REAL generic service with the email
// module's hooks wired the way production wires them.
package email_tests

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	emailDto "soli/formations/src/email/dto"
	registration "soli/formations/src/email/entityRegistration"
	emailHooks "soli/formations/src/email/hooks"
	emailModels "soli/formations/src/email/models"
	emailServices "soli/formations/src/email/services"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	entityManagementModels "soli/formations/src/entityManagement/models"
	controller "soli/formations/src/entityManagement/routes"
	entityServices "soli/formations/src/entityManagement/services"
)

const invalidTemplate = "Hello {{.Name" // unclosed action: html/template refuses to parse it

// setupEmailTemplateEntity registers the real EmailTemplate entity and a fresh
// hook registry holding only the email module's hooks.
func setupEmailTemplateEntity(t *testing.T) entityServices.GenericService {
	t.Helper()
	db := freshTestDB(t)

	casdoor.Enforcer = mocks.NewMockEnforcer()
	if _, ok := ems.GlobalEntityRegistrationService.GetEntityOps("EmailTemplate"); !ok {
		registration.RegisterEmailTemplate(ems.GlobalEntityRegistrationService)
		t.Cleanup(func() { ems.GlobalEntityRegistrationService.UnregisterEntity("EmailTemplate") })
	}

	orig := hooks.GlobalHookRegistry
	hooks.GlobalHookRegistry = hooks.NewHookRegistry()
	t.Cleanup(func() { hooks.GlobalHookRegistry = orig })
	emailHooks.InitEmailHooks(db)

	return entityServices.NewGenericService(db, nil)
}

func seedEmailTemplate(t *testing.T, name string, isSystem bool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	require.NoError(t, sharedTestDB.Create(&emailModels.EmailTemplate{
		BaseModel:   entityManagementModels.BaseModel{ID: id},
		Name:        name,
		DisplayName: name,
		Subject:     "Hello {{.Name}}",
		HTMLBody:    "<p>Hi {{.Name}}</p>",
		IsActive:    true,
		IsSystem:    isSystem,
	}).Error)
	return id
}

func countTemplates(t *testing.T, where string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, sharedTestDB.Model(&emailModels.EmailTemplate{}).Where(where, args...).Count(&n).Error)
	return n
}

// requireClientError asserts the refusal reaches the controller as a 4xx, not
// the generic ENT007/500 a non-entity hook error becomes.
func requireClientError(t *testing.T, err error, wantStatus int) {
	t.Helper()
	require.Error(t, err)
	var entityErr *entityErrors.EntityError
	require.ErrorAs(t, err, &entityErr)
	if wantStatus != 0 {
		assert.Equal(t, wantStatus, entityErr.HTTPStatus, "error: %v", err)
	} else {
		assert.True(t, entityErr.HTTPStatus >= 400 && entityErr.HTTPStatus < 500,
			"want a 4xx, got %d: %v", entityErr.HTTPStatus, err)
	}
}

func validCreateInput(name string) emailDto.CreateTemplateInput {
	return emailDto.CreateTemplateInput{
		Name:        name,
		DisplayName: "Display " + name,
		Subject:     "Hello {{.Name}}",
		HTMLBody:    "<p>Hi {{.Name}}</p>",
		IsActive:    true,
	}
}

func TestEmailTemplateGeneric_CreateInvalidSyntax_Rejected(t *testing.T) {
	cases := map[string]func(*emailDto.CreateTemplateInput){
		"subject": func(in *emailDto.CreateTemplateInput) { in.Subject = invalidTemplate },
		"body":    func(in *emailDto.CreateTemplateInput) { in.HTMLBody = invalidTemplate },
	}
	for field, mutate := range cases {
		t.Run(field, func(t *testing.T) {
			svc := setupEmailTemplateEntity(t)
			in := validCreateInput("bad_" + field)
			mutate(&in)

			_, err := svc.CreateEntityWithUser(in, "EmailTemplate", "admin-1", "administrator")

			requireClientError(t, err, 400)
			assert.Equal(t, int64(0), countTemplates(t, "name = ?", in.Name), "refused template must not be persisted")
		})
	}
}

func TestEmailTemplateGeneric_CreateValid_Persisted(t *testing.T) {
	svc := setupEmailTemplateEntity(t)

	_, err := svc.CreateEntityWithUser(validCreateInput("good_one"), "EmailTemplate", "admin-1", "administrator")

	require.NoError(t, err)
	assert.Equal(t, int64(1), countTemplates(t, "name = ?", "good_one"))
}

func TestEmailTemplateGeneric_UpdateInvalidSyntax_Rejected(t *testing.T) {
	for _, field := range []string{"subject", "html_body"} {
		t.Run(field, func(t *testing.T) {
			svc := setupEmailTemplateEntity(t)
			id := seedEmailTemplate(t, "to_break", false)

			// The generic PATCH controller hands the service the DtoToMap output.
			err := svc.EditEntityWithUser(id, "EmailTemplate", &emailModels.EmailTemplate{},
				map[string]any{field: invalidTemplate}, "admin-1", "administrator")

			requireClientError(t, err, 400)
			assert.Equal(t, int64(0), countTemplates(t, field+" = ?", invalidTemplate), "refused patch must not be written")
		})
	}
}

func TestEmailTemplateGeneric_UpdateValid_Persisted(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "to_edit", false)

	err := svc.EditEntityWithUser(id, "EmailTemplate", &emailModels.EmailTemplate{},
		map[string]any{"subject": "Bonjour {{.Name}}"}, "admin-1", "administrator")

	require.NoError(t, err)
	assert.Equal(t, int64(1), countTemplates(t, "id = ? AND subject = ?", id, "Bonjour {{.Name}}"))
}

func TestEmailTemplateGeneric_DeleteSystemTemplate_Rejected(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "password_reset", true)

	err := svc.DeleteEntityWithUser(id, &emailModels.EmailTemplate{}, true, "admin-1", "administrator")

	requireClientError(t, err, 0)
	assert.Equal(t, int64(1), countTemplates(t, "id = ?", id), "a system template must survive the delete")
}

func TestEmailTemplateGeneric_DeleteNonSystemTemplate_Deleted(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "custom_one", false)

	err := svc.DeleteEntityWithUser(id, &emailModels.EmailTemplate{}, true, "admin-1", "administrator")

	require.NoError(t, err)
	assert.Equal(t, int64(0), countTemplates(t, "id = ?", id))
}

func TestEmailTemplateGeneric_UpdateWithoutSubjectOrBody_Persisted(t *testing.T) {
	for name, patch := range map[string]map[string]any{
		"description": {"description": "new description"},
		"is_active":   {"is_active": false},
	} {
		t.Run(name, func(t *testing.T) {
			svc := setupEmailTemplateEntity(t)
			id := seedEmailTemplate(t, "meta_"+name, false)

			err := svc.EditEntityWithUser(id, "EmailTemplate", &emailModels.EmailTemplate{}, patch, "admin-1", "administrator")

			require.NoError(t, err)
		})
	}
}

// A legacy row stored before the rules existed must stay editable on the
// fields the patch does not touch: its broken body is not this patch's fault.
func TestEmailTemplateGeneric_UpdateLegacyInvalidRowWithoutTouchingBody_Persisted(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "legacy_broken", false)
	require.NoError(t, sharedTestDB.Model(&emailModels.EmailTemplate{}).Where("id = ?", id).
		Update("html_body", invalidTemplate).Error)

	err := svc.EditEntityWithUser(id, "EmailTemplate", &emailModels.EmailTemplate{},
		map[string]any{"description": "still editable"}, "admin-1", "administrator")

	require.NoError(t, err)
	assert.Equal(t, int64(1), countTemplates(t, "id = ? AND description = ?", id, "still editable"))
}

// The system templates shipped by InitDefaultTemplates must pass the rules
// unchanged, and a template using nested fields, conditionals and ranges must
// not be refused for lacking data: the check is about syntax.
func TestEmailTemplateGeneric_RealTemplatesResaved_Persisted(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	emailServices.InitDefaultTemplates(sharedTestDB)
	var defaults []emailModels.EmailTemplate
	require.NoError(t, sharedTestDB.Where("name IN ?", []string{"password_reset", "welcome", "email_verification"}).Find(&defaults).Error)
	require.Len(t, defaults, 3)
	for _, tmpl := range defaults {
		err := svc.EditEntityWithUser(tmpl.ID, "EmailTemplate", &emailModels.EmailTemplate{},
			map[string]any{"subject": tmpl.Subject, "html_body": tmpl.HTMLBody}, "admin-1", "administrator")
		assert.NoError(t, err, tmpl.Name)
	}

	in := validCreateInput("rich_one")
	in.HTMLBody = `<p>Hi {{.User.Name}}</p>{{if .Admin}}<b>admin</b>{{end}}<ul>{{range .Items}}<li>{{.}}</li>{{end}}</ul>`
	_, err := svc.CreateEntityWithUser(in, "EmailTemplate", "admin-1", "administrator")
	assert.NoError(t, err, "nested field access must not fail on an empty data map")
}

func TestEmailTemplateGeneric_DeleteSystemTemplate_Conflict409(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "email_verification", true)

	err := svc.DeleteEntityWithUser(id, &emailModels.EmailTemplate{}, true, "admin-1", "administrator")

	requireClientError(t, err, 409)
}

// patchEmailTemplate drives the real generic PATCH handler, which decodes the
// body with mapstructure before the registration's DtoToMap runs (#695).
// Call setupEmailTemplateEntity first: it truncates the table.
func patchEmailTemplate(t *testing.T, id uuid.UUID, body string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	gc := controller.NewGenericController(sharedTestDB, nil)
	r.PATCH("/api/v1/email-templates/:id", func(c *gin.Context) { gc.EditEntity(c) })
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/email-templates/"+id.String(), bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestEmailTemplatePatch_EditorBody_SavesEveryField(t *testing.T) {
	setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "welcome_custom", false)

	patchEmailTemplate(t, id, `{
		"name": "welcome_custom",
		"display_name": "New display",
		"description": "New description",
		"subject": "Bonjour {{.Name}}",
		"html_body": "<p>Bonjour {{.Name}}</p>",
		"variables": "[\"Name\"]",
		"is_active": false
	}`)

	var got emailModels.EmailTemplate
	require.NoError(t, sharedTestDB.First(&got, "id = ?", id).Error)
	assert.Equal(t, "New display", got.DisplayName)
	assert.Equal(t, "New description", got.Description)
	assert.Equal(t, "Bonjour {{.Name}}", got.Subject)
	assert.Equal(t, "<p>Bonjour {{.Name}}</p>", got.HTMLBody)
	assert.Equal(t, `["Name"]`, got.Variables)
	assert.False(t, got.IsActive)
}

// Password reset and verification mails are only sent from active templates:
// deactivating a system template would silently stop them.
func TestEmailTemplateGeneric_DeactivateSystemTemplate_Conflict409(t *testing.T) {
	svc := setupEmailTemplateEntity(t)
	id := seedEmailTemplate(t, "password_reset", true)

	err := svc.EditEntityWithUser(id, "EmailTemplate", &emailModels.EmailTemplate{},
		map[string]any{"is_active": false}, "admin-1", "administrator")

	requireClientError(t, err, 409)
	assert.Equal(t, int64(1), countTemplates(t, "id = ? AND is_active = ?", id, true), "a system template must stay active")
}
