package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/auth/access"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// Who may create a template, on either route: a teacher or above of its
// organization whose plan there allows templates; never a template of no
// organization, nor a public one, which only administrators publish. Scope
// and Allows say the same over stored rows.
func TestMachineTemplateCreators_RuleTable(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	manager := seedTemplateAuthorIn(t, db, orgID, "manager", true)
	noPlan := seedTemplateAuthorIn(t, db, orgID, "teacher", false)
	learner := seedTemplateAuthorIn(t, db, orgID, "member", true)
	otherTeacher, _ := seedTemplateAuthor(t, db, "teacher", true)
	stored := map[string]models.MachineTemplate{
		"org private": makeTemplate(t, db, "org-private", &orgID, false),
		"org public":  makeTemplate(t, db, "org-public", &orgID, true),
		"no org":      makeTemplate(t, db, "no-org", nil, false),
	}

	for name, c := range map[string]struct {
		caller access.Caller
		want   []string
	}{
		"anonymous":     {access.Caller{}, nil},
		"learner":       {access.Caller{UserID: learner, Roles: []string{"member"}}, nil},
		"teacher":       {access.Caller{UserID: teacher, Roles: []string{"member"}}, []string{"org private"}},
		"manager":       {access.Caller{UserID: manager, Roles: []string{"member"}}, []string{"org private"}},
		"no plan":       {access.Caller{UserID: noPlan, Roles: []string{"member"}}, nil},
		"other org":     {access.Caller{UserID: otherTeacher, Roles: []string{"member"}}, nil},
		"administrator": {access.Caller{UserID: "admin-1", Roles: []string{"administrator"}}, []string{"no org", "org private", "org public"}},
	} {
		var admitted []string
		for label, template := range stored {
			allowed, err := access.AdmitsIn(db, scenarioHooks.MachineTemplateCreators, c.caller, []any{&template})
			require.NoError(t, err)
			if allowed[0] {
				admitted = append(admitted, label)
			}
		}
		var scoped []models.MachineTemplate
		require.NoError(t, access.ScopeFor(scenarioHooks.MachineTemplateCreators, db.Model(&models.MachineTemplate{}), c.caller).Find(&scoped).Error)
		var inScope []string
		for label, template := range stored {
			for _, row := range scoped {
				if row.ID == template.ID {
					inScope = append(inScope, label)
				}
			}
		}
		sort.Strings(admitted)
		sort.Strings(inScope)
		assert.Equal(t, c.want, admitted, "Allows, %s", name)
		assert.Equal(t, c.want, inScope, "Scope, %s", name)
	}
}

// A teacher creates through the generic POST what the organization's route
// lets them create, and nothing more: the author, a frozen date and a lab's
// own mark are the server's, and only administrators publish.
func TestMachineTemplateGenericCreate_Teacher_TheServerSetsWhatTheOrgRouteSets(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	body := func(extra map[string]any) map[string]any {
		b := map[string]any{"name": "router-" + uuid.NewString()[:8], "title": "Router", "instance_type": "s", "organization_id": orgID}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", body(map[string]any{
		"created_by_id": "someone-else", "frozen_at": time.Now(), "lab_owned": true,
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created := createdTemplate(t, db, w.Body.Bytes())
	assert.Equal(t, teacher, created.CreatedByID)
	assert.Nil(t, created.FrozenAt)
	assert.False(t, created.LabOwned)
	assert.Equal(t, orgID, *created.OrganizationID)

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPost, "/machine-templates", body(map[string]any{"is_public": true})).Code,
		"only administrators publish")
	noOrg := body(nil)
	delete(noOrg, "organization_id")
	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPost, "/machine-templates", noOrg).Code,
		"a template of no organization is administrators'")
}

// The organization's route names the organization: a body naming another
// one does not move the template there.
func TestMachineTemplateOrgCreate_BodyOrganization_ThePathWins(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "router", "title": "Router", "instance_type": "s", "organization_id": otherOrg,
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, orgID, *createdTemplate(t, db, w.Body.Bytes()).OrganizationID)
}

// The generic POST answers what the organization's route answers: the
// template as a read shows it, its computed fields included.
func TestMachineTemplateGenericCreate_AnswersAsTheOrgRoute(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	body := map[string]any{"name": "router", "title": "Router", "instance_type": "s", "organization_id": orgID}
	answers := map[string]*httptest.ResponseRecorder{
		"generic": callTemplates(t, machineTemplateRouter(t, db, teacher, []string{"member"}), http.MethodPost, "/machine-templates", body),
	}
	body["name"] = "router-2"
	answers["org"] = callTemplates(t, machineTemplateOrgRouter(t, db, teacher, []string{"member"}), http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", body)

	for route, w := range answers {
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var out struct {
			CanManage     bool `json:"can_manage"`
			CanApplyToAll bool `json:"can_apply_to_all"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		assert.True(t, out.CanManage, route)
		assert.False(t, out.CanApplyToAll, "a teacher freezes a library template, a manager applies to all: %s", route)
	}
}

// The organization's route answers the permissions a read of the new
// template tells the same caller.
func TestMachineTemplateOrgCreate_AnswersThePermissionsAReadTells(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	w := callTemplates(t, machineTemplateOrgRouter(t, db, teacher, []string{"member"}), http.MethodPost,
		"/organizations/"+orgID.String()+"/machine-templates", map[string]any{"name": "router", "title": "Router", "instance_type": "s"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID          uuid.UUID             `json:"id"`
		Permissions access.RowPermissions `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	read := callTemplates(t, machineTemplateRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates/"+created.ID.String(), nil)
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	var got struct {
		Permissions access.RowPermissions `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(read.Body.Bytes(), &got))
	assert.Equal(t, access.RowPermissions{Update: true, Delete: true}, got.Permissions)
	assert.Equal(t, got.Permissions, created.Permissions)
}
