package scenarios_test

// A lab runs on a template its author can read, and a machine other labs
// share is edited on the template, never through one lab.

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func labTemplateID(t *testing.T, db *gorm.DB, labID uuid.UUID) uuid.UUID {
	t.Helper()
	templateID, err := models.MainMachineTemplateID(db, labID)
	require.NoError(t, err)
	return templateID
}

func TestScenarioPatch_PointAtAReadableTemplate_RunsOnIt(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, public.ID, labTemplateID(t, db, lab.ID))
}

func TestScenarioPatch_PointAtAnUnreadableTemplate_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	secret := makeTemplate(t, db, "secret", &otherOrg, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": secret.ID})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID))
}

func TestScenarioPatch_PointAtATemplateAndEditTheMachine_Refused(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID, "setup_script": "echo mine"})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "echo shared-debian", reloadTemplate(t, db, public.ID).SetupScript)
}

// Through the lab, an author would rewrite a machine other labs run on,
// without the warning the template editor shows.
func TestScenarioPatch_MachineFieldOnASharedTemplate_Conflict(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	pointLabAt(t, db, lab, public.ID)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": "echo mine"})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "echo shared-debian", reloadTemplate(t, db, public.ID).SetupScript)
}

func TestScenarioPatch_MachineFieldOnTheLabsOwnTemplate_Written(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": "echo mine"}).Code)
	assert.Equal(t, "echo mine", reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).SetupScript)
}

func TestScenarioPatch_PointAtATemplateWhileTheSwitchIsOff_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, false)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID}).Code)
	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID))
}

// An administrator reads every template, but a lab still runs only on one
// of its own organization or a public one.
func TestScenarioPatch_AdministratorPointingAtAnotherOrganizationsTemplate_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", "someone", &orgID, false)
	foreign := makeTemplate(t, db, "foreign", &otherOrg, false)
	r := setupScenarioPatchRouter(t, db, "admin-1", []string{"administrator"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": foreign.ID}).Code)
}

// A frozen version is only ever reached by freezing.
func TestScenarioPatch_PointAtAFrozenTemplate_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	frozen := makeTemplate(t, db, "router-2026-12-05", &orgID, false)
	require.NoError(t, db.Model(&frozen).Update("frozen_at", time.Now()).Error)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": frozen.ID}).Code)
	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID))
}

// NEW-2: a lab moved to another organization never runs on a template
// private to the organization it left. Shared there, the lab gets a copy of
// its own in the new organization.
func TestScenarioPatch_OrganizationMoveOffASharedPrivateTemplate_LabGetsItsOwnCopy(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "teacher", true)
	_, orgB := seedTemplateAuthor(t, db, "teacher", true)
	shared := makeTemplate(t, db, "org-a-router", &orgA, false)
	lab := makeScenario(t, db, "lab", "author", &orgA, false)
	sibling := makeScenario(t, db, "sibling", "author", &orgA, false)
	pointLabAt(t, db, lab, shared.ID)
	pointLabAt(t, db, sibling, shared.ID)
	r := setupScenarioPatchRouter(t, db, "admin-1", []string{"administrator"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"organization_id": orgB}).Code)

	own := reloadTemplate(t, db, labTemplateID(t, db, lab.ID))
	assert.NotEqual(t, shared.ID, own.ID)
	assert.True(t, own.LabOwned)
	require.NotNil(t, own.OrganizationID)
	assert.Equal(t, orgB, *own.OrganizationID)
	assert.Equal(t, "echo org-a-router", own.SetupScript, "the same machine")
	assert.Equal(t, shared.ID, labTemplateID(t, db, sibling.ID), "the lab left behind keeps the template")
}

// Its own template, which no other lab runs on, simply moves with the lab.
func TestScenarioPatch_OrganizationMoveWithItsOwnTemplate_TemplateMovesToo(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "teacher", true)
	_, orgB := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", "author", &orgA, false)
	r := setupScenarioPatchRouter(t, db, "admin-1", []string{"administrator"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"organization_id": orgB}).Code)

	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID))
	moved := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	require.NotNil(t, moved.OrganizationID)
	assert.Equal(t, orgB, *moved.OrganizationID)
}

// The template a lab moves to is weighed against the organization the lab
// will be in, not the one it leaves.
func TestScenarioPatch_MoveAndPointAtTheNewOrganizationsTemplate_Allowed(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "teacher", true)
	_, orgB := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", "author", &orgA, false)
	target := makeTemplate(t, db, "org-b-router", &orgB, false)
	r := setupScenarioPatchRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"organization_id": orgB, "machine_template_id": target.ID})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, target.ID, labTemplateID(t, db, lab.ID))
}

// Picking a template takes the right to author them in the lab's
// organization: the same gate as the front's picker.
func TestScenarioPatch_PointAtATemplateWithoutTheRightToAuthor_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID}).Code)
	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID))
}

// A lab's own template is that lab's machine: no other lab runs on it, or
// its teacher would edit a colleague's lab machine from their own lab.
func TestScenarioPatch_PointAtAnotherLabsOwnTemplate_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	theirs := makeScenario(t, db, "theirs", author, &orgID, false)
	mine := makeScenario(t, db, "mine", colleague, &orgID, false)
	r := setupScenarioPatchRouter(t, db, colleague, []string{"member"})
	before := labTemplateID(t, db, mine.ID)

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+mine.ID.String(), map[string]any{"machine_template_id": labTemplateID(t, db, theirs.ID)})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "another lab's own machine")
	assert.Equal(t, before, labTemplateID(t, db, mine.ID))
}

// A lab's own template stays its lab's after the lab is gone: another lab
// picks it once it is in the library (promote), not before.
func TestScenarioPatch_PointAtAnUnusedLabsOwnTemplate_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	gone := makeScenario(t, db, "gone", teacher, &orgID, false)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", gone.ID).Error)
	mine := makeScenario(t, db, "mine", teacher, &orgID, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+mine.ID.String(), map[string]any{"machine_template_id": gone.MainMachine().MachineTemplateID})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, mine.MainMachine().MachineTemplateID, labTemplateID(t, db, mine.ID))
}

// Every machine of a moved lab, not only its main one, is kept off a template
// private to the organization it left.
func TestScenarioPatch_OrganizationMove_OtherMachinesFollowToo(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "teacher", true)
	_, orgB := seedTemplateAuthor(t, db, "teacher", true)
	shared := makeTemplate(t, db, "org-a-router", &orgA, false)
	lab := makeScenario(t, db, "lab", "author", &orgA, false)
	router := models.ScenarioMachine{ScenarioID: lab.ID, Name: "router", Order: 1, MachineTemplateID: shared.ID}
	require.NoError(t, db.Create(&router).Error)
	r := setupScenarioPatchRouter(t, db, "admin-1", []string{"administrator"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"organization_id": orgB}).Code)

	require.NoError(t, db.First(&router, "id = ?", router.ID).Error)
	own := reloadTemplate(t, db, router.MachineTemplateID)
	assert.NotEqual(t, shared.ID, own.ID, "the router gets a copy in the lab's new organization")
	require.NotNil(t, own.OrganizationID)
	assert.Equal(t, orgB, *own.OrganizationID)
	assert.Equal(t, lab.Name+"-router", own.Name)
}

// Moving a lab and repointing its main machine in one PATCH still keeps its
// other machines off the old organization's private templates.
func TestScenarioPatch_MoveAndRepointAtOnce_OtherMachinesFollowToo(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "teacher", true)
	_, orgB := seedTemplateAuthor(t, db, "teacher", true)
	shared := makeTemplate(t, db, "org-a-router", &orgA, false)
	public := makeTemplate(t, db, "public-debian", nil, true)
	lab := makeScenario(t, db, "lab", "author", &orgA, false)
	router := models.ScenarioMachine{ScenarioID: lab.ID, Name: "router", Order: 1, MachineTemplateID: shared.ID}
	require.NoError(t, db.Create(&router).Error)
	r := setupScenarioPatchRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"organization_id": orgB, "machine_template_id": public.ID})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	assert.Equal(t, public.ID, labTemplateID(t, db, lab.ID))
	require.NoError(t, db.First(&router, "id = ?", router.ID).Error)
	own := reloadTemplate(t, db, router.MachineTemplateID)
	require.NotNil(t, own.OrganizationID)
	assert.Equal(t, orgB, *own.OrganizationID, "the router gets a copy in the lab's new organization")
}

// A library template is its organization's, even while one lab runs on it: that
// lab's edits and re-imports leave it as it is.
func TestLibraryTemplate_UsedByOneLab_NeverRewrittenThroughIt(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	library := makeTemplate(t, db, "library", &orgID, false)
	pointLabAt(t, db, lab, library.ID)
	before := reloadTemplate(t, db, library.ID)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": "echo mine"})

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, before, reloadTemplate(t, db, library.ID))

	_, updated, err := services.NewScenarioSeedService(db).SeedScenario(dto.SeedScenarioInput{Title: lab.Title, InstanceType: "m", SetupScript: "echo file",
		Steps: []dto.SeedStepInput{{Title: "One"}}}, teacher, []string{"member"}, &orgID)

	require.NoError(t, err)
	require.True(t, updated)
	assert.Equal(t, before, reloadTemplate(t, db, library.ID))
	assert.Equal(t, "echo file", reloadTemplate(t, db, labTemplateID(t, db, lab.ID)).SetupScript, "the lab gets a machine of its own")
}
