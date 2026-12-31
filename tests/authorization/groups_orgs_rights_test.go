package authorization_tests

// Who may read and write classes and organizations today, pinned cell by cell.
//
// This is a characterisation, not a spec: each cell records what the
// production chain answers (newProductionMatrixStack: Layer 2, the real
// AuthManagement against real Casbin, the production registry, permissions
// and hooks; only the JWT signature, the Casdoor SDK and the account client
// are stubbed), and the golden
// file holds the answers. Step 6 of the entity framework refactor moves
// ClassGroup, GroupMember, Organization and OrganizationMember to Access
// rules; each of its MRs shows what it changes as a diff of that file.
//
// A cell is an actor calling one operation. It records the HTTP status, the
// refusal's message, and what is there afterwards: the ids a list returns, or
// the state of the row a write aimed at, so a refused write is seen to have
// changed nothing. A cell runs on a freshly seeded world, or on one no
// earlier cell has written to (reusedWorld).
//
// Not reachable over HTTP, so not in the matrix: a write with an empty user id
// (orgMemberEmptyActor_test.go, the "SkipsUnauthenticatedWrites" case of
// groupPlacementValidation_test.go, the "RefusesAWriteWithNoCaller" case of
// organizationCreationEntitlement_test.go),
// since every generic write needs a login; the anonymous actor covers the
// HTTP side. Left to their own tests: data rules that refuse every caller
// alike (nesting depth, a full organization, an organization member's unknown
// role; a class member's unknown role or missing class is pinned, to show what
// an outsider is told), service calls
// with no generic route (UpdateMemberRole, CanUserManageGroup), the custom
// organization routes (offboard, reinstate, erase, import, convert to team),
// and the metadata-only and platform-administrator-member variants of the
// organization member rank rule.
//
// Regenerate with: UPDATE_GROUPS_ORGS_RIGHTS=1 go test ./tests/authorization/ -run TestGroupsOrgsRights

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	groupModels "soli/formations/src/groups/models"
	groupServices "soli/formations/src/groups/services"
	orgModels "soli/formations/src/organizations/models"
	orgServices "soli/formations/src/organizations/services"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/utils"
)

const groupsOrgsRightsGolden = "testdata/groups_orgs_rights.golden"

// The actors the matrix adds to the role matrix's world.
const (
	rxParentOwner    = "rx-parent-owner"    // owns classParent (not judged)
	rxParentManager  = "rx-parent-manager"  // manager of classParent, which holds classSub
	rxSubLearner     = "rx-sub-learner"     // learner of classParent and of classSub (not judged)
	rxRemovedManager = "rx-removed-manager" // was manager of classA, removed by its teacher
	rxOffboarded     = "rx-offboarded"      // was an École manager, offboarded by its owner
	rxImported       = "rx-imported"        // learner enrolled in École by the CSV import
	rxEnrolee        = "rx-enrolee"         // École member the writes enrol (not judged)
	rxPeerManager    = "rx-peer-manager"    // a second École manager, target of manager writes (not judged)
	rxOtherTeacher   = "rx-other-teacher"   // a second École teacher, target of manager writes (not judged)
	rxAnonymous      = ""                   // no token
)

var rightsActors = []struct{ label, id string }{
	{"platform-admin", mxAdmin},
	{"org-owner", mxOrgOwner},
	{"org-manager", mxOrgManager},
	{"org-teacher", mxTeacherB},
	{"org-learner", mxNewcomer},
	{"class-creator", mxTeacherA},
	{"class-co-manager", mxCoTrainer},
	{"class-learner", mxLearner},
	{"removed-class-manager", rxRemovedManager},
	{"parent-class-manager", rxParentManager},
	{"offboarded-org-manager", rxOffboarded},
	{"csv-imported-learner", rxImported},
	{"outsider", mxOutsider},
	{"anonymous", rxAnonymous},
}

// knownWrongCells are cells whose pinned answer is a known or suspected bug.
// Each pins the status of the wrong answer: the golden line carries the note,
// and the day the answer changes the cell fails until its entry goes, so the
// note never outlives the bug.
var knownWrongCells = []knownWrongCell{
	// #719: look wrong, to triage.
	{"remove class-creator's owner row from classA", http.StatusInternalServerError, []string{"platform-admin", "org-owner", "org-manager", "class-creator", "class-co-manager"}, "#719 a bare 500, not a 409"},
	{"create a class with no organization", http.StatusInternalServerError, []string{"platform-admin"}, "#719 a bare 500, not a 400"},
	{"create a class in an organization that does not exist", http.StatusInternalServerError, []string{"platform-admin"}, "#719 a bare 500, not a 404"},
	{"create a class in École, at its group limit", http.StatusInternalServerError, []string{"platform-admin", "org-owner", "org-manager", "org-teacher", "class-creator"}, "#719 a bare 500, not a 409"},
	{"add a member to an organization that does not exist", http.StatusInternalServerError, []string{"platform-admin"}, "#719 a bare 500, not a 404"},
	{"add a member to no organization", http.StatusInternalServerError, []string{"platform-admin"}, "#719 a bare 500, not a 400"},
	{"remove org-owner from École", http.StatusInternalServerError, []string{"platform-admin", "org-owner", "org-manager"}, "#719 a bare 500, not a 409"},
	{"add the offboarded manager back to École", http.StatusInternalServerError, []string{"platform-admin", "org-owner", "org-manager"}, "#719 a bare 500, not a 409"},
	{"remove myself from École", http.StatusInternalServerError, []string{"org-owner"}, "#719 a bare 500, not a 409"},
	{"create a personal organization", http.StatusCreated, []string{"platform-admin"}, "#719 the organization created is a team"},
	{"enrol an École member in classA as owner", http.StatusForbidden, []string{"org-owner", "org-manager"}, "#719 refused here, yet the PATCH to owner passes"},
	{"list class memberships", http.StatusOK, []string{"class-creator", "class-co-manager", "class-learner"}, "#719 lists the removed manager's inactive row"},
	{"list class memberships, once classA is deleted", http.StatusOK, []string{"class-creator", "class-co-manager", "class-learner"}, "#719 lists the removed manager's inactive row"},
	{"rename classSub", http.StatusForbidden, []string{"parent-class-manager"}, "#719 reads classSub, refused every write"},
	{"archive classSub", http.StatusForbidden, []string{"parent-class-manager"}, "#719 reads classSub, refused every write"},
	{"preview archiving classSub", http.StatusForbidden, []string{"parent-class-manager"}, "#719 reads classSub, refused every write"},
}

type knownWrongCell struct {
	op     string
	status int
	actors []string
	note   string
}

// ecoleLearners are the plain members of École among the actors.
func ecoleLearners() []string {
	return []string{"org-learner", "class-co-manager", "class-learner", "removed-class-manager", "parent-class-manager", "csv-imported-learner"}
}

func knownWrong(op, actor string) (knownWrongCell, bool) {
	for _, cell := range knownWrongCells {
		if cell.op == op && slices.Contains(cell.actors, actor) {
			return cell, true
		}
	}
	return knownWrongCell{}, false
}

// rightsWorld is the role matrix's world plus a nested class, the departed
// and imported members, and the ids the operations aim at.
type rightsWorld struct {
	matrixWorld
	db                                     *gorm.DB
	classParent, classSub                  uuid.UUID
	subLearnerGrpM, ownerGrpM              uuid.UUID
	managerOrgM, ownerOrgM, offboardedOrgM uuid.UUID
	peerManagerOrgM, otherTeacherOrgM      uuid.UUID
	classGone, classLoose, personalOrg     uuid.UUID // set by the operations that need them
	ownTeam                                uuid.UUID // set by the operations that need it
	actor                                  string    // the caller of the cell
	labels                                 map[uuid.UUID]string
}

func (s *matrixStack) freshRightsWorld(t *testing.T) *rightsWorld {
	t.Helper()
	w := &rightsWorld{matrixWorld: s.freshWorld(t), db: s.db}
	w.seedMembers(t)
	w.seedDepartedAndImportedMembers(t)
	w.seedNestedClass(t)
	w.labels = map[uuid.UUID]string{
		w.classA: "classA", w.classB: "classB", w.classParent: "classParent", w.classSub: "classSub",
		w.ecole: "École", w.otherOrg: "otherOrg",
	}
	return w
}

// seedMembers gives the added users the platform role and personal plan every
// account has, and makes them members of École.
func (w *rightsWorld) seedMembers(t *testing.T) {
	t.Helper()
	opts := utils.DefaultPermissionOptions()
	opts.LoadPolicyFirst = false
	for _, user := range []string{rxParentOwner, rxParentManager, rxSubLearner, rxRemovedManager, rxOffboarded, rxImported, rxEnrolee, rxPeerManager, rxOtherTeacher} {
		require.NoError(t, utils.AddGroupingPolicy(casdoor.Enforcer, user, string(authModels.Member), opts))
		matrixPersonalPlan(t, w.db, user)
	}
	matrixEnrolInOrg(t, w.db, w.ecole, rxParentOwner, orgModels.OrganizationMemberRole(access.RoleTeacher))
	for _, user := range []string{rxParentManager, rxSubLearner, rxRemovedManager, rxEnrolee} {
		matrixEnrolInOrg(t, w.db, w.ecole, user, orgModels.OrgRoleMember)
	}
	w.peerManagerOrgM = matrixEnrolInOrg(t, w.db, w.ecole, rxPeerManager, orgModels.OrgRoleManager)
	w.otherTeacherOrgM = matrixEnrolInOrg(t, w.db, w.ecole, rxOtherTeacher, orgModels.OrganizationMemberRole(access.RoleTeacher))
	w.managerOrgM = orgMembershipID(t, w.db, w.ecole, mxOrgManager)
	w.ownerOrgM = orgMembershipID(t, w.db, w.ecole, mxOrgOwner)
	w.ownerGrpM = groupMembershipIDOf(w, w.classA, mxTeacherA)
}

// seedDepartedAndImportedMembers goes through the production paths whose
// grants are under test: the CSV import's enrolment, an offboarding by the
// owner, and a class manager removed by the class's teacher.
func (w *rightsWorld) seedDepartedAndImportedMembers(t *testing.T) {
	t.Helper()
	offboarding := orgServices.NewMemberOffboardingService(w.db, nil, paymentServices.NewBulkLicenseService(w.db), nil, nil)
	require.NoError(t, offboarding.Enrol(w.ecole, rxImported, true))
	w.offboardedOrgM = matrixEnrolInOrg(t, w.db, w.ecole, rxOffboarded, orgModels.OrgRoleManager)
	require.NoError(t, offboarding.Offboard(w.ecole, []string{rxOffboarded}, mxOrgOwner))

	groupSvc := groupServices.NewGroupService(w.db)
	require.NoError(t, groupSvc.EnrolMember(w.classA, rxRemovedManager, groupModels.GroupMemberRoleManager, mxTeacherA))
	require.NoError(t, groupSvc.RemoveMemberFromGroup(w.classA, mxTeacherA, rxRemovedManager))
}

// seedNestedClass adds classParent, managed by parent-class-manager, and
// classSub inside it, whose learner also belongs to classParent.
func (w *rightsWorld) seedNestedClass(t *testing.T) {
	t.Helper()
	groupSvc := groupServices.NewGroupService(w.db)
	w.classParent = rightsClass(t, w.db, "class-parent", rxParentOwner, w.ecole, nil)
	require.NoError(t, groupSvc.EnrolMember(w.classParent, rxParentManager, groupModels.GroupMemberRoleManager, rxParentOwner))
	require.NoError(t, groupSvc.EnrolMember(w.classParent, rxSubLearner, groupModels.GroupMemberRoleMember, rxParentOwner))
	w.classSub = rightsClass(t, w.db, "class-sub", rxParentOwner, w.ecole, &w.classParent)
	require.NoError(t, groupSvc.EnrolMember(w.classSub, rxSubLearner, groupModels.GroupMemberRoleMember, rxParentOwner))
	w.subLearnerGrpM = groupMembershipIDOf(w, w.classSub, rxSubLearner)
}

func rightsClass(t *testing.T, db *gorm.DB, name, owner string, org uuid.UUID, parent *uuid.UUID) uuid.UUID {
	t.Helper()
	g := groupModels.ClassGroup{Name: name, DisplayName: name, OwnerUserID: owner, OrganizationID: &org, ParentGroupID: parent, MaxMembers: 50}
	require.NoError(t, db.Omit("Metadata").Create(&g).Error)
	require.NoError(t, groupServices.NewGroupService(db).EnrolMember(g.ID, owner, groupModels.GroupMemberRoleOwner, owner))
	return g.ID
}

func orgMembershipID(t *testing.T, db *gorm.DB, org uuid.UUID, user string) uuid.UUID {
	t.Helper()
	var m orgModels.OrganizationMember
	require.NoError(t, db.Where("organization_id = ? AND user_id = ?", org, user).First(&m).Error)
	return m.ID
}

// ---------------------------------------------------------------------------
// Labels: the golden file names rows, never their ids.
// ---------------------------------------------------------------------------

func (w *rightsWorld) user(id string) string {
	for _, a := range rightsActors {
		if a.id == id && id != "" {
			return a.label
		}
	}
	return id
}

func (w *rightsWorld) class(id uuid.UUID) string {
	if label, ok := w.labels[id]; ok {
		return label
	}
	var g groupModels.ClassGroup
	if w.db.Unscoped().First(&g, "id = ?", id).Error != nil {
		return "unknown-class"
	}
	return g.Name
}

func (w *rightsWorld) org(id *uuid.UUID) string {
	if id == nil {
		return "none"
	}
	if label, ok := w.labels[*id]; ok {
		return label
	}
	var o orgModels.Organization
	if w.db.Unscoped().First(&o, "id = ?", *id).Error != nil {
		return "unknown-org"
	}
	return o.Name
}

func (w *rightsWorld) optionalClass(id *uuid.UUID) string {
	if id == nil {
		return "none"
	}
	return w.class(*id)
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// unlabel replaces the ids a message quotes with their labels.
func (w *rightsWorld) unlabel(text string) string {
	return uuidPattern.ReplaceAllStringFunc(text, func(id string) string {
		parsed := uuid.MustParse(id)
		if label, ok := w.labels[parsed]; ok {
			return label
		}
		return "<id>"
	})
}

// ---------------------------------------------------------------------------
// Row states, rendered after a write.
// ---------------------------------------------------------------------------

func (w *rightsWorld) classState(id uuid.UUID) string {
	var g groupModels.ClassGroup
	if w.db.First(&g, "id = ?", id).Error != nil {
		return "gone"
	}
	return fmt.Sprintf("display_name=%q org=%s parent=%s archived=%v", g.DisplayName, w.org(g.OrganizationID), w.optionalClass(g.ParentGroupID), g.ArchivedAt != nil)
}

func (w *rightsWorld) createdClass(name string) string {
	var g groupModels.ClassGroup
	if w.db.First(&g, "name = ?", name).Error != nil {
		return "not created"
	}
	return fmt.Sprintf("created owner=%s org=%s parent=%s", w.user(g.OwnerUserID), w.org(g.OrganizationID), w.optionalClass(g.ParentGroupID))
}

func (w *rightsWorld) groupMemberState(id uuid.UUID) string {
	var m groupModels.GroupMember
	if w.db.First(&m, "id = ?", id).Error != nil {
		return "gone"
	}
	return fmt.Sprintf("role=%s active=%v", m.Role, m.IsActive)
}

func (w *rightsWorld) membershipOf(group uuid.UUID, user string) string {
	var m groupModels.GroupMember
	if w.db.First(&m, "group_id = ? AND user_id = ?", group, user).Error != nil {
		return "not enrolled"
	}
	return fmt.Sprintf("enrolled role=%s active=%v", m.Role, m.IsActive)
}

func (w *rightsWorld) orgState(id uuid.UUID) string {
	var o orgModels.Organization
	if w.db.First(&o, "id = ?", id).Error != nil {
		return "gone"
	}
	retention := "default"
	if o.RetentionDays != nil {
		retention = fmt.Sprint(*o.RetentionDays)
	}
	return fmt.Sprintf("display_name=%q retention_days=%s max_members=%d require_server_runs=%v", o.DisplayName, retention, o.MaxMembers, o.RequireServerRuns)
}

func (w *rightsWorld) createdOrg(name string) string {
	var o orgModels.Organization
	if w.db.First(&o, "name = ?", name).Error != nil {
		return "not created"
	}
	return fmt.Sprintf("created owner=%s type=%s", w.user(o.OwnerUserID), o.OrganizationType)
}

func (w *rightsWorld) orgMemberState(id uuid.UUID) string {
	var m orgModels.OrganizationMember
	if w.db.First(&m, "id = ?", id).Error != nil {
		return "gone"
	}
	return fmt.Sprintf("role=%s active=%v offboarded=%v", m.Role, m.IsActive, m.IsOffboarded())
}

func (w *rightsWorld) orgMembershipOf(org uuid.UUID, user string) string {
	var m orgModels.OrganizationMember
	if w.db.First(&m, "organization_id = ? AND user_id = ?", org, user).Error != nil {
		return "not a member"
	}
	return fmt.Sprintf("member role=%s active=%v", m.Role, m.IsActive)
}

// listItem names one item of a list answer.
func (w *rightsWorld) listItem(entity string, item map[string]any) string {
	id := func(key string) uuid.UUID { parsed, _ := uuid.Parse(fmt.Sprint(item[key])); return parsed }
	switch entity {
	case "ClassGroup":
		return w.class(id("id"))
	case "GroupMember":
		return w.class(id("group_id")) + "/" + w.user(fmt.Sprint(item["user_id"]))
	case "Organization":
		org := id("id")
		return w.org(&org)
	case "OrganizationMember":
		org := id("organization_id")
		return w.org(&org) + "/" + w.user(fmt.Sprint(item["user_id"]))
	}
	return "?"
}

// ---------------------------------------------------------------------------
// The operations.
// ---------------------------------------------------------------------------

type rightsOp struct {
	entity string
	route  string // the mounted route it calls, e.g. "PATCH /class-groups/:id"
	name   string
	// prepare runs before the request, on the cell's own world.
	prepare func(t *testing.T, s *matrixStack, w *rightsWorld, actor string)
	request func(w *rightsWorld, actor string) matrixRequest
	// state renders the row the write aimed at, afterwards; nil for a read.
	state func(w *rightsWorld) string
}

func (op rightsOp) isList() bool {
	method, path, _ := strings.Cut(op.route, " ")
	return method == http.MethodGet && path == ems.ResourceBasePath(op.entity)
}

// at is the path of entity's row id, or of its collection for uuid.Nil.
func at(entity string, id uuid.UUID, suffix string) string {
	if id == uuid.Nil {
		return "/api/v1" + ems.ResourceBasePath(entity) + suffix
	}
	return rowPath(entity, id) + suffix
}

func rowPath(entity string, id uuid.UUID) string {
	return "/api/v1" + ems.ResourceBasePath(entity) + "/" + id.String()
}

func call(method, entity string, id func(w *rightsWorld) uuid.UUID, suffix string, body func(w *rightsWorld) any) func(w *rightsWorld, actor string) matrixRequest {
	return func(w *rightsWorld, _ string) matrixRequest {
		target := uuid.Nil
		if id != nil {
			target = id(w)
		}
		var b any
		if body != nil {
			b = body(w)
		}
		return matrixRequest{method, at(entity, target, suffix), b}
	}
}

func fixed(body map[string]any) func(*rightsWorld) any {
	return func(*rightsWorld) any { return body }
}

var (
	rwClassA      = func(w *rightsWorld) uuid.UUID { return w.classA }
	rwClassSub    = func(w *rightsWorld) uuid.UUID { return w.classSub }
	rwClassB      = func(w *rightsWorld) uuid.UUID { return w.classB }
	rwClassGone   = func(w *rightsWorld) uuid.UUID { return w.classGone }
	rwClassLoose  = func(w *rightsWorld) uuid.UUID { return w.classLoose }
	rwEcole       = func(w *rightsWorld) uuid.UUID { return w.ecole }
	rwOtherOrg    = func(w *rightsWorld) uuid.UUID { return w.otherOrg }
	rwLearnerGrpM = func(w *rightsWorld) uuid.UUID { return w.learnerClassMembership }
	rwOwnerGrpM   = func(w *rightsWorld) uuid.UUID { return w.ownerGrpM }
	rwSubGrpM     = func(w *rightsWorld) uuid.UUID { return w.subLearnerGrpM }
	rwLearnerOrgM = func(w *rightsWorld) uuid.UUID { return w.learnerOrgMembership }
	rwManagerOrgM = func(w *rightsWorld) uuid.UUID { return w.managerOrgM }
	rwOwnerOrgM   = func(w *rightsWorld) uuid.UUID { return w.ownerOrgM }
	rwOffbOrgM    = func(w *rightsWorld) uuid.UUID { return w.offboardedOrgM }
	rwPeerMgrOrgM = func(w *rightsWorld) uuid.UUID { return w.peerManagerOrgM }
	rwTeacherOrgM = func(w *rightsWorld) uuid.UUID { return w.otherTeacherOrgM }
)

func classOps() []rightsOp {
	const e = "ClassGroup"
	create := func(name string, org func(w *rightsWorld) uuid.UUID, parent func(w *rightsWorld) uuid.UUID) func(w *rightsWorld) any {
		return func(w *rightsWorld) any {
			body := map[string]any{"name": name, "display_name": name, "organization_id": org(w), "max_members": 10}
			if parent != nil {
				body["parent_group_id"] = parent(w)
			}
			return body
		}
	}
	rename := fixed(map[string]any{"display_name": "Renamed"})
	return []rightsOp{
		{entity: e, route: "GET /class-groups", name: "list classes",
			request: call(http.MethodGet, e, nil, "", nil)},
		{entity: e, route: "GET /class-groups/:id", name: "read classA",
			request: call(http.MethodGet, e, rwClassA, "", nil)},
		{entity: e, route: "GET /class-groups/:id", name: "read classSub",
			request: call(http.MethodGet, e, rwClassSub, "", nil)},
		{entity: e, route: "POST /class-groups", name: "create a class in École",
			request: call(http.MethodPost, e, nil, "", create("new-class", rwEcole, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in otherOrg",
			request: call(http.MethodPost, e, nil, "", create("new-class", rwOtherOrg, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in my personal organization",
			prepare: createPersonalOrg,
			request: call(http.MethodPost, e, nil, "", create("new-class", func(w *rightsWorld) uuid.UUID { return w.personalOrg }, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in my own team organization, on my personal plan",
			prepare: ownTeamOnPersonalClassPlan,
			request: call(http.MethodPost, e, nil, "", create("new-class", func(w *rightsWorld) uuid.UUID { return w.ownTeam }, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in École, whose plan does not include classes",
			prepare: ecolePlanWithoutClasses,
			request: call(http.MethodPost, e, nil, "", create("new-class", rwEcole, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in École, with no plan at all",
			prepare: noPlanInEcole,
			request: call(http.MethodPost, e, nil, "", create("new-class", rwEcole, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in an organization that does not exist",
			request: call(http.MethodPost, e, nil, "", create("new-class", func(*rightsWorld) uuid.UUID { return unknownOrganization }, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class in École, at its group limit",
			prepare: ecoleAtItsGroupLimit,
			request: call(http.MethodPost, e, nil, "", create("new-class", rwEcole, nil)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a class with no organization",
			request: call(http.MethodPost, e, nil, "", fixed(map[string]any{"name": "new-class", "display_name": "new-class", "max_members": 10})),
			state:   func(w *rightsWorld) string { return w.createdClass("new-class") }},
		{entity: e, route: "POST /class-groups", name: "create a group inside classA",
			request: call(http.MethodPost, e, nil, "", create("new-group", rwEcole, rwClassA)),
			state:   func(w *rightsWorld) string { return w.createdClass("new-group") }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classA",
			request: call(http.MethodPatch, e, rwClassA, "", rename),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classA, whose creator's roster row is deactivated",
			prepare: deactivateCreatorRow,
			request: call(http.MethodPatch, e, rwClassA, "", rename),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classA, once class-co-manager is offboarded from École",
			prepare: offboardCoManager,
			request: call(http.MethodPatch, e, rwClassA, "", rename),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classA, restating its organization",
			request: call(http.MethodPatch, e, rwClassA, "", func(w *rightsWorld) any {
				return map[string]any{"display_name": "Renamed", "organization_id": w.ecole}
			}),
			state: func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "move classA to otherOrg",
			request: call(http.MethodPatch, e, rwClassA, "", func(w *rightsWorld) any { return map[string]any{"organization_id": w.otherOrg} }),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "put classB inside classA",
			request: call(http.MethodPatch, e, rwClassB, "", func(w *rightsWorld) any { return map[string]any{"parent_group_id": w.classA} }),
			state:   func(w *rightsWorld) string { return w.classState(w.classB) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classSub",
			request: call(http.MethodPatch, e, rwClassSub, "", rename),
			state:   func(w *rightsWorld) string { return w.classState(w.classSub) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classGone, of a deleted organization",
			prepare: classOfADeletedOrganization,
			request: call(http.MethodPatch, e, rwClassGone, "", rename),
			state:   func(w *rightsWorld) string { return w.classState(w.classGone) }},
		{entity: e, route: "PATCH /class-groups/:id", name: "rename classLoose, made by class-creator with no organization",
			prepare: classWithNoOrganization,
			request: call(http.MethodPatch, e, rwClassLoose, "", rename),
			state:   func(w *rightsWorld) string { return w.classState(w.classLoose) }},
		{entity: e, route: "DELETE /class-groups/:id", name: "delete classA",
			request: call(http.MethodDelete, e, rwClassA, "", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "DELETE /class-groups/:id", name: "delete classA, once class-learner is promoted to owner on its roster",
			prepare: promoteClassLearnerToOwner,
			request: call(http.MethodDelete, e, rwClassA, "", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "DELETE /class-groups/:id", name: "delete classGone, of a deleted organization",
			prepare: classOfADeletedOrganization,
			request: call(http.MethodDelete, e, rwClassGone, "", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classGone) }},
		{entity: e, route: "POST /class-groups/:id/archive", name: "archive classA",
			request: call(http.MethodPost, e, rwClassA, "/archive", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "POST /class-groups/:id/archive", name: "archive classA again, already archived",
			prepare: archiveClassAAsAdministrator,
			request: call(http.MethodPost, e, rwClassA, "/archive", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "POST /class-groups/:id/archive", name: "archive classSub",
			request: call(http.MethodPost, e, rwClassSub, "/archive", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classSub) }},
		{entity: e, route: "POST /class-groups/:id/unarchive", name: "unarchive classA",
			prepare: archiveClassAAsAdministrator,
			request: call(http.MethodPost, e, rwClassA, "/unarchive", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classA) }},
		{entity: e, route: "POST /class-groups/:id/unarchive", name: "unarchive classGone, of a deleted organization",
			prepare: classOfADeletedOrganization,
			request: call(http.MethodPost, e, rwClassGone, "/unarchive", nil),
			state:   func(w *rightsWorld) string { return w.classState(w.classGone) }},
		{entity: e, route: "GET /class-groups/:id/archive-preview", name: "preview archiving classA",
			request: call(http.MethodGet, e, rwClassA, "/archive-preview", nil)},
		{entity: e, route: "GET /class-groups/:id/archive-preview", name: "preview archiving classSub",
			request: call(http.MethodGet, e, rwClassSub, "/archive-preview", nil)},
	}
}

func groupMemberOps() []rightsOp {
	const e = "GroupMember"
	enrol := func(role string) func(w *rightsWorld) any {
		return func(w *rightsWorld) any {
			return map[string]any{"group_id": w.classA, "user_email": accountEmail(rxEnrolee), "role": role}
		}
	}
	role := func(r string) func(*rightsWorld) any { return fixed(map[string]any{"role": r}) }
	state := func(id func(w *rightsWorld) uuid.UUID) func(w *rightsWorld) string {
		return func(w *rightsWorld) string { return w.groupMemberState(id(w)) }
	}
	return []rightsOp{
		{entity: e, route: "GET /group-members", name: "list class memberships",
			request: call(http.MethodGet, e, nil, "", nil)},
		{entity: e, route: "GET /group-members", name: "list class memberships, once classA is deleted",
			prepare: deleteClassAAsAdministrator,
			request: call(http.MethodGet, e, nil, "", nil)},
		{entity: e, route: "GET /group-members/:id", name: "read class-learner's classA membership",
			request: call(http.MethodGet, e, rwLearnerGrpM, "", nil)},
		{entity: e, route: "GET /group-members/:id", name: "read the classSub learner's membership",
			request: call(http.MethodGet, e, rwSubGrpM, "", nil)},
		{entity: e, route: "POST /group-members", name: "enrol an École member in classA by id",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "user_id": rxEnrolee, "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, rxEnrolee) }},
		{entity: e, route: "POST /group-members", name: "enrol an École member in classA",
			request: call(http.MethodPost, e, nil, "", enrol("member")),
			state:   func(w *rightsWorld) string { return w.membershipOf(w.classA, rxEnrolee) }},
		{entity: e, route: "POST /group-members", name: "enrol a stranger to École in classA by id",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "user_id": mxOtherOwner, "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, mxOtherOwner) }},
		{entity: e, route: "POST /group-members", name: "enrol a stranger to École in classA by email",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "user_email": accountEmail(mxOtherOwner), "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, mxOtherOwner) }},
		{entity: e, route: "POST /group-members", name: "enrol an unknown email in classA",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "user_email": "nobody@elsewhere.test", "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, "nobody") }},
		{entity: e, route: "POST /group-members", name: "put a classParent learner from outside École in classSub by id",
			prepare: strangerLearnsInClassParent,
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classSub, "user_id": mxOtherOwner, "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classSub, mxOtherOwner) }},
		{entity: e, route: "POST /group-members", name: "put a stranger to École in classSub by id as manager",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classSub, "user_id": mxOtherOwner, "role": "manager"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classSub, mxOtherOwner) }},
		{entity: e, route: "POST /group-members", name: "enrol the offboarded manager in classA by id",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "user_id": rxOffboarded, "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, rxOffboarded) }},
		{entity: e, route: "POST /group-members", name: "enrol an École member in classA as owner",
			request: call(http.MethodPost, e, nil, "", enrol("owner")),
			state:   func(w *rightsWorld) string { return w.membershipOf(w.classA, rxEnrolee) }},
		{entity: e, route: "POST /group-members", name: "enrol an École member in classGone, of a deleted organization",
			prepare: classOfADeletedOrganization,
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classGone, "user_id": rxEnrolee, "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classGone, rxEnrolee) }},
		{entity: e, route: "POST /group-members", name: "enrol class-learner in classA again",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "user_email": accountEmail(mxLearner), "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.groupMemberState(w.learnerClassMembership) }},
		{entity: e, route: "POST /group-members", name: "enrol an École member in classA with an unknown role",
			request: call(http.MethodPost, e, nil, "", enrol("boss")),
			state:   func(w *rightsWorld) string { return w.membershipOf(w.classA, rxEnrolee) }},
		{entity: e, route: "POST /group-members", name: "enrol nobody in classA",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"group_id": w.classA, "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, "") }},
		{entity: e, route: "POST /group-members", name: "enrol an École member in no class",
			request: call(http.MethodPost, e, nil, "", func(*rightsWorld) any {
				return map[string]any{"user_email": accountEmail(rxEnrolee), "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.membershipOf(uuid.Nil, rxEnrolee) }},
		{entity: e, route: "PATCH /group-members/:id", name: "make class-learner a classA manager",
			request: call(http.MethodPatch, e, rwLearnerGrpM, "", role("manager")), state: state(rwLearnerGrpM)},
		{entity: e, route: "PATCH /group-members/:id", name: "give class-learner an unknown role in classA",
			request: call(http.MethodPatch, e, rwLearnerGrpM, "", role("boss")), state: state(rwLearnerGrpM)},
		{entity: e, route: "PATCH /group-members/:id", name: "make class-learner a classA manager, once classA is deleted",
			prepare: deleteClassAAsAdministrator,
			request: call(http.MethodPatch, e, rwLearnerGrpM, "", role("manager")), state: state(rwLearnerGrpM)},
		{entity: e, route: "PATCH /group-members/:id", name: "make class-learner a classA owner",
			request: call(http.MethodPatch, e, rwLearnerGrpM, "", role("owner")), state: state(rwLearnerGrpM)},
		{entity: e, route: "PATCH /group-members/:id", name: "make the classSub learner a classSub manager",
			request: call(http.MethodPatch, e, rwSubGrpM, "", role("manager")), state: state(rwSubGrpM)},
		{entity: e, route: "PATCH /group-members/:id", name: "make myself classA owner",
			request: func(w *rightsWorld, actor string) matrixRequest {
				return matrixRequest{http.MethodPatch, rowPath(e, ownGroupMembership(w, actor)), map[string]any{"role": "owner"}}
			},
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, w.actor) }},
		{entity: e, route: "DELETE /group-members/:id", name: "remove class-learner from classA",
			request: call(http.MethodDelete, e, rwLearnerGrpM, "", nil), state: state(rwLearnerGrpM)},
		{entity: e, route: "DELETE /group-members/:id", name: "remove class-learner from classA, once classA is deleted",
			prepare: deleteClassAAsAdministrator,
			request: call(http.MethodDelete, e, rwLearnerGrpM, "", nil), state: state(rwLearnerGrpM)},
		{entity: e, route: "DELETE /group-members/:id", name: "remove a classmate of class-learner from classA",
			prepare: enrolClassmateInClassA,
			request: func(w *rightsWorld, _ string) matrixRequest {
				return matrixRequest{http.MethodDelete, rowPath(e, groupMembershipIDOf(w, w.classA, rxEnrolee)), nil}
			},
			state: func(w *rightsWorld) string { return w.membershipOf(w.classA, rxEnrolee) }},
		{entity: e, route: "DELETE /group-members/:id", name: "remove class-creator's owner row from classA",
			request: call(http.MethodDelete, e, rwOwnerGrpM, "", nil), state: state(rwOwnerGrpM)},
		{entity: e, route: "DELETE /group-members/:id", name: "remove the classSub learner from classSub",
			request: call(http.MethodDelete, e, rwSubGrpM, "", nil), state: state(rwSubGrpM)},
	}
}

func organizationOps() []rightsOp {
	const e = "Organization"
	ecoleState := func(w *rightsWorld) string { return w.orgState(w.ecole) }
	return []rightsOp{
		{entity: e, route: "GET /organizations", name: "list organizations",
			request: call(http.MethodGet, e, nil, "", nil)},
		{entity: e, route: "GET /organizations/:id", name: "read École",
			request: call(http.MethodGet, e, rwEcole, "", nil)},
		{entity: e, route: "GET /organizations/:id", name: "read otherOrg",
			request: call(http.MethodGet, e, rwOtherOrg, "", nil)},
		{entity: e, route: "POST /organizations", name: "create a team organization",
			request: call(http.MethodPost, e, nil, "", fixed(map[string]any{"name": "new-org", "display_name": "New org", "organization_type": "team"})),
			state:   func(w *rightsWorld) string { return w.createdOrg("new-org") }},
		{entity: e, route: "POST /organizations", name: "create a team organization, on my own plan that includes classes",
			prepare: ownPlanIncludesClasses,
			request: call(http.MethodPost, e, nil, "", fixed(map[string]any{"name": "new-org", "display_name": "New org"})),
			state:   func(w *rightsWorld) string { return w.createdOrg("new-org") }},
		{entity: e, route: "POST /organizations", name: "create a personal organization",
			request: call(http.MethodPost, e, nil, "", fixed(map[string]any{"name": "new-org", "display_name": "New org", "organization_type": "personal"})),
			state:   func(w *rightsWorld) string { return w.createdOrg("new-org") }},
		{entity: e, route: "PATCH /organizations/:id", name: "rename École",
			request: call(http.MethodPatch, e, rwEcole, "", fixed(map[string]any{"display_name": "Renamed"})), state: ecoleState},
		{entity: e, route: "PATCH /organizations/:id", name: "set École's retention_days",
			request: call(http.MethodPatch, e, rwEcole, "", fixed(map[string]any{"retention_days": 30})), state: ecoleState},
		{entity: e, route: "PATCH /organizations/:id", name: "set École's max_members (platform field)",
			request: call(http.MethodPatch, e, rwEcole, "", fixed(map[string]any{"max_members": 9999})), state: ecoleState},
		{entity: e, route: "PATCH /organizations/:id", name: "make École's learners run on the servers",
			request: call(http.MethodPatch, e, rwEcole, "", fixed(map[string]any{"require_server_runs": true})), state: ecoleState},
		{entity: e, route: "DELETE /organizations/:id", name: "delete École",
			request: call(http.MethodDelete, e, rwEcole, "", nil), state: ecoleState},
		{entity: e, route: "DELETE /organizations/:id", name: "delete my personal organization",
			prepare: createPersonalOrg,
			request: call(http.MethodDelete, e, func(w *rightsWorld) uuid.UUID { return w.personalOrg }, "", nil),
			state:   func(w *rightsWorld) string { return w.orgState(w.personalOrg) }},
		{entity: e, route: "GET /organizations/:id", name: "read École, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodGet, e, rwEcole, "", nil)},
		{entity: e, route: "PATCH /organizations/:id", name: "rename École, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodPatch, e, rwEcole, "", fixed(map[string]any{"display_name": "Renamed"})), state: ecoleState},
		{entity: e, route: "PATCH /organizations/:id", name: "set École's retention_days, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodPatch, e, rwEcole, "", fixed(map[string]any{"retention_days": 30})), state: ecoleState},
		{entity: e, route: "DELETE /organizations/:id", name: "delete École, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodDelete, e, rwEcole, "", nil), state: ecoleState},
	}
}

func organizationMemberOps() []rightsOp {
	const e = "OrganizationMember"
	add := func(role string) func(w *rightsWorld) any {
		return func(w *rightsWorld) any {
			return map[string]any{"organization_id": w.ecole, "user_email": accountEmail("rx-fresh-member"), "role": role}
		}
	}
	role := func(r string) func(*rightsWorld) any { return fixed(map[string]any{"role": r}) }
	state := func(id func(w *rightsWorld) uuid.UUID) func(w *rightsWorld) string {
		return func(w *rightsWorld) string { return w.orgMemberState(id(w)) }
	}
	return []rightsOp{
		{entity: e, route: "GET /organization-members", name: "list organization memberships",
			request: call(http.MethodGet, e, nil, "", nil)},
		{entity: e, route: "GET /organization-members/:id", name: "read class-learner's École membership",
			request: call(http.MethodGet, e, rwLearnerOrgM, "", nil)},
		{entity: e, route: "POST /organization-members", name: "add a member to École",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"organization_id": w.ecole, "user_id": "rx-fresh-member", "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, "rx-fresh-member") }},
		{entity: e, route: "POST /organization-members", name: "add a member to École by email",
			request: call(http.MethodPost, e, nil, "", add("member")),
			state:   func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, "rx-fresh-member") }},
		{entity: e, route: "POST /organization-members", name: "add an unknown email to École",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"organization_id": w.ecole, "user_email": "nobody@elsewhere.test", "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, "nobody") }},
		{entity: e, route: "POST /organization-members", name: "add an owner to École",
			request: call(http.MethodPost, e, nil, "", add("owner")),
			state:   func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, "rx-fresh-member") }},
		{entity: e, route: "POST /organization-members", name: "add the offboarded manager back to École",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"organization_id": w.ecole, "user_email": accountEmail(rxOffboarded), "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.orgMemberState(w.offboardedOrgM) }},
		{entity: e, route: "POST /organization-members", name: "add class-learner to École again",
			request: call(http.MethodPost, e, nil, "", func(w *rightsWorld) any {
				return map[string]any{"organization_id": w.ecole, "user_email": accountEmail(mxLearner), "role": "member"}
			}),
			state: state(rwLearnerOrgM)},
		{entity: e, route: "POST /organization-members", name: "add a member to an organization that does not exist",
			request: call(http.MethodPost, e, nil, "", func(*rightsWorld) any {
				return map[string]any{"organization_id": unknownOrganization, "user_email": accountEmail("rx-fresh-member"), "role": "member"}
			}),
			state: func(w *rightsWorld) string { return w.orgMembershipOf(unknownOrganization, "rx-fresh-member") }},
		{entity: e, route: "POST /organization-members", name: "add a member to no organization",
			request: call(http.MethodPost, e, nil, "", fixed(map[string]any{"user_email": accountEmail("rx-fresh-member"), "role": "member"})),
			state:   func(w *rightsWorld) string { return w.orgMembershipOf(uuid.Nil, "rx-fresh-member") }},
		{entity: e, route: "POST /organization-members", name: "add a member to École by email, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodPost, e, nil, "", add("member")),
			state:   func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, "rx-fresh-member") }},
		{entity: e, route: "GET /organization-members", name: "list organization memberships, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodGet, e, nil, "", nil)},
		{entity: e, route: "GET /organization-members", name: "list organization memberships with include_inactive=true, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodGet, e, nil, "?include_inactive=true", nil)},
		{entity: e, route: "PATCH /organization-members/:id", name: "make class-learner an École teacher",
			request: call(http.MethodPatch, e, rwLearnerOrgM, "", role("teacher")), state: state(rwLearnerOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "make class-learner an École owner",
			request: call(http.MethodPatch, e, rwLearnerOrgM, "", role("owner")), state: state(rwLearnerOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "demote org-manager to member",
			request: call(http.MethodPatch, e, rwManagerOrgM, "", role("member")), state: state(rwManagerOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "demote another École manager to member",
			request: call(http.MethodPatch, e, rwPeerMgrOrgM, "", role("member")), state: state(rwPeerMgrOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "demote another École teacher to member",
			request: call(http.MethodPatch, e, rwTeacherOrgM, "", role("member")), state: state(rwTeacherOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "demote org-owner to member",
			request: call(http.MethodPatch, e, rwOwnerOrgM, "", role("member")), state: state(rwOwnerOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "change the offboarded manager's role",
			request: call(http.MethodPatch, e, rwOffbOrgM, "", role("member")), state: state(rwOffbOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "deactivate class-learner's École membership",
			request: call(http.MethodPatch, e, rwLearnerOrgM, "", fixed(map[string]any{"is_active": false})), state: state(rwLearnerOrgM)},
		{entity: e, route: "PATCH /organization-members/:id", name: "make myself École owner",
			request: func(w *rightsWorld, actor string) matrixRequest {
				return matrixRequest{http.MethodPatch, rowPath(e, ownOrgMembership(w, actor)), map[string]any{"role": "owner"}}
			},
			state: func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, w.actor) }},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove class-learner from École",
			request: call(http.MethodDelete, e, rwLearnerOrgM, "", nil), state: state(rwLearnerOrgM)},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove class-learner from École, once org-owner's membership row is deactivated",
			prepare: deactivateOrgOwnerRow,
			request: call(http.MethodDelete, e, rwLearnerOrgM, "", nil), state: state(rwLearnerOrgM)},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove org-owner from École",
			request: call(http.MethodDelete, e, rwOwnerOrgM, "", nil), state: state(rwOwnerOrgM)},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove org-manager from École",
			request: call(http.MethodDelete, e, rwManagerOrgM, "", nil), state: state(rwManagerOrgM)},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove another École manager",
			request: call(http.MethodDelete, e, rwPeerMgrOrgM, "", nil), state: state(rwPeerMgrOrgM)},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove another École teacher",
			request: call(http.MethodDelete, e, rwTeacherOrgM, "", nil), state: state(rwTeacherOrgM)},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove myself from École",
			request: func(w *rightsWorld, actor string) matrixRequest {
				return matrixRequest{http.MethodDelete, rowPath(e, ownOrgMembership(w, actor)), nil}
			},
			state: func(w *rightsWorld) string { return w.orgMembershipOf(w.ecole, w.actor) }},
		{entity: e, route: "DELETE /organization-members/:id", name: "remove the offboarded manager's row",
			request: call(http.MethodDelete, e, rwOffbOrgM, "", nil), state: state(rwOffbOrgM)},
	}
}

func groupsOrgsRightsOps() []rightsOp {
	return slices.Concat(classOps(), groupMemberOps(), organizationOps(), organizationMemberOps())
}

// The self-targeted writes aim at the caller's own row; a caller without one
// aims at the nil id.
func ownGroupMembership(w *rightsWorld, actor string) uuid.UUID {
	return groupMembershipIDOf(w, w.classA, actor)
}

func ownOrgMembership(w *rightsWorld, actor string) uuid.UUID {
	var m orgModels.OrganizationMember
	if w.db.First(&m, "organization_id = ? AND user_id = ?", w.ecole, actor).Error != nil {
		return uuid.Nil
	}
	return m.ID
}

// createPersonalOrg gives the caller (the outsider, for the anonymous caller)
// the personal organization every account has.
func createPersonalOrg(t *testing.T, _ *matrixStack, w *rightsWorld, actor string) {
	t.Helper()
	if actor == rxAnonymous {
		actor = mxOutsider
	}
	org, err := orgServices.NewOrganizationService(w.db).CreatePersonalOrganization(actor, actor)
	require.NoError(t, err)
	w.personalOrg = org.ID
	w.labels[org.ID] = "personal"
}

func archiveClassAAsAdministrator(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	code, body := s.do(t, mxAdmin, matrixRequest{http.MethodPost, at("ClassGroup", w.classA, "/archive"), nil})
	require.Equal(t, http.StatusOK, code, body)
}

// deleteClassAAsAdministrator deletes classA over the API. The class is
// soft-deleted, and its roster rows stay.
func deleteClassAAsAdministrator(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	code, body := s.do(t, mxAdmin, matrixRequest{http.MethodDelete, at("ClassGroup", w.classA, ""), nil})
	require.Equal(t, http.StatusNoContent, code, body)
}

// enrolClassmateInClassA puts a second learner in classA, beside class-learner.
func enrolClassmateInClassA(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	require.NoError(t, groupServices.NewGroupService(s.db).EnrolMember(w.classA, rxEnrolee, groupModels.GroupMemberRoleMember, mxTeacherA))
}

// groupMembershipIDOf is user's row on group's roster, or the nil id.
func groupMembershipIDOf(w *rightsWorld, group uuid.UUID, user string) uuid.UUID {
	var m groupModels.GroupMember
	if w.db.First(&m, "group_id = ? AND user_id = ?", group, user).Error != nil {
		return uuid.Nil
	}
	return m.ID
}

// strangerLearnsInClassParent enrols otherOrg's owner, who is not in École, in
// classParent, as a class manager adding a learner by email does.
func strangerLearnsInClassParent(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	require.NoError(t, groupServices.NewGroupService(s.db).EnrolMember(w.classParent, mxOtherOwner, groupModels.GroupMemberRoleMember, rxParentOwner))
}

// ownTeamOnPersonalClassPlan is the solo trainer: the actor owns a team
// organization, which holds no plan, and their own plan includes classes.
func ownTeamOnPersonalClassPlan(t *testing.T, s *matrixStack, w *rightsWorld, actor string) {
	t.Helper()
	if actor == rxAnonymous {
		actor = mxOutsider
	}
	w.ownTeam = matrixOrg(t, s.db, "own-team", actor)
	matrixEnrolInOrg(t, s.db, w.ownTeam, actor, orgModels.OrgRoleOwner)
	w.labels[w.ownTeam] = "own-team"
	ownPlanIncludesClasses(t, s, w, actor)
}

// ownPlanIncludesClasses puts classes in the plan the actor holds themselves:
// the trainer's tier, which an organization of their own needs (#721).
func ownPlanIncludesClasses(t *testing.T, s *matrixStack, _ *rightsWorld, actor string) {
	t.Helper()
	plans := s.db.Model(&paymentModels.UserSubscription{}).Select("subscription_plan_id").Where("user_id = ?", actor)
	require.NoError(t, s.db.Model(&paymentModels.SubscriptionPlan{}).Where("id IN (?)", plans).Update("group_management_enabled", true).Error)
}

// deactivateOrgOwnerRow stands org-owner's membership row on École down,
// grants untouched: the owner keeps the organization's owner_user_id only.
func deactivateOrgOwnerRow(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	require.NoError(t, s.db.Model(&orgModels.OrganizationMember{}).Where("id = ?", w.ownerOrgM).Update("is_active", false).Error)
}

// offboardCoManager offboards class-co-manager from École, as its owner does:
// they keep their seats in its classes (decided 2026-12-29).
func offboardCoManager(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	offboarding := orgServices.NewMemberOffboardingService(s.db, nil, paymentServices.NewBulkLicenseService(s.db), nil, nil)
	require.NoError(t, offboarding.Offboard(w.ecole, []string{mxCoTrainer}, mxOrgOwner))
}

var unknownOrganization = uuid.MustParse("00000000-0000-4000-8000-000000000719")

// ecoleAtItsGroupLimit sets École's group limit to the classes it holds.
func ecoleAtItsGroupLimit(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	var classes int64
	require.NoError(t, s.db.Model(&groupModels.ClassGroup{}).Where("organization_id = ?", w.ecole).Count(&classes).Error)
	require.NoError(t, s.db.Model(&orgModels.Organization{}).Where("id = ?", w.ecole).Update("max_groups", classes).Error)
}

// ecolePlanWithoutClasses takes classes out of the plan École holds.
func ecolePlanWithoutClasses(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	plans := s.db.Model(&paymentModels.OrganizationSubscription{}).Select("subscription_plan_id").Where("organization_id = ?", w.ecole)
	require.NoError(t, s.db.Model(&paymentModels.SubscriptionPlan{}).Where("id IN (?)", plans).Update("group_management_enabled", false).Error)
}

// noPlanInEcole ends École's subscription and the actor's own, so the actor
// holds no plan there.
func noPlanInEcole(t *testing.T, s *matrixStack, w *rightsWorld, actor string) {
	t.Helper()
	require.NoError(t, s.db.Where("organization_id = ?", w.ecole).Delete(&paymentModels.OrganizationSubscription{}).Error)
	require.NoError(t, s.db.Where("user_id = ?", actor).Delete(&paymentModels.UserSubscription{}).Error)
}

// deactivateCreatorRow stands class-creator's owner row on classA down: the
// creator manages the class through its creator field.
func deactivateCreatorRow(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	require.NoError(t, s.db.Model(&groupModels.GroupMember{}).Where("id = ?", w.ownerGrpM).Update("is_active", false).Error)
}

// promoteClassLearnerToOwner makes class-learner a second owner of classA's
// roster, as an organization manager may: an active owner row is an owner.
func promoteClassLearnerToOwner(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	require.NoError(t, s.db.Model(&groupModels.GroupMember{}).Where("id = ?", groupMembershipIDOf(w, w.classA, mxLearner)).
		Update("role", groupModels.GroupMemberRoleOwner).Error)
}

// classWithNoOrganization seeds classLoose, made by class-creator outside any
// organization, as classes were before organizations existed.
func classWithNoOrganization(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	g := groupModels.ClassGroup{Name: "class-loose", DisplayName: "class-loose", OwnerUserID: mxTeacherA, MaxMembers: 50}
	require.NoError(t, s.db.Omit("Metadata").Create(&g).Error)
	require.NoError(t, groupServices.NewGroupService(s.db).EnrolMember(g.ID, mxTeacherA, groupModels.GroupMemberRoleOwner, mxTeacherA))
	w.classLoose = g.ID
	w.labels[g.ID] = "classLoose"
}

// classOfADeletedOrganization seeds classGone, made by class-creator in an
// organization the platform admin then deletes.
func classOfADeletedOrganization(t *testing.T, s *matrixStack, w *rightsWorld, _ string) {
	t.Helper()
	gone := matrixOrg(t, s.db, "gone", mxOtherOwner)
	matrixEnrolInOrg(t, s.db, gone, mxOtherOwner, orgModels.OrgRoleOwner)
	matrixEnrolInOrg(t, s.db, gone, mxTeacherA, orgModels.OrganizationMemberRole(access.RoleTeacher))
	w.classGone = rightsClass(t, s.db, "class-gone", mxTeacherA, gone, nil)
	w.labels[w.classGone] = "classGone"
	code, body := s.do(t, mxAdmin, matrixRequest{http.MethodDelete, at("Organization", gone, ""), nil})
	require.Equal(t, http.StatusNoContent, code, body)
}

// ---------------------------------------------------------------------------
// The matrix.
// ---------------------------------------------------------------------------

func TestGroupsOrgsRights_RealRegistry_MatchesGolden(t *testing.T) {
	assertGroupsOrgsRightsGolden(t, newProductionMatrixStack(t))
}

func assertGroupsOrgsRightsGolden(t *testing.T, stack *matrixStack) {
	t.Helper()
	got := renderGroupsOrgsRights(t, stack)
	if os.Getenv("UPDATE_GROUPS_ORGS_RIGHTS") != "" {
		require.NoError(t, os.WriteFile(groupsOrgsRightsGolden, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(groupsOrgsRightsGolden)
	require.NoError(t, err, "golden file missing: run with UPDATE_GROUPS_ORGS_RIGHTS=1")
	assert.Equal(t, string(want), got, "who may read or write classes and organizations changed: review the diff, then regenerate with UPDATE_GROUPS_ORGS_RIGHTS=1")
}

func renderGroupsOrgsRights(t *testing.T, stack *matrixStack) string {
	t.Helper()
	ops := groupsOrgsRightsOps()
	cells := make([][]string, len(ops))
	worlds := newReusedWorld(stack, stack.freshRightsWorld)
	for i, op := range ops {
		cells[i] = stack.rightsCells(t, op, worlds)
	}

	var out strings.Builder
	out.WriteString("# Who may read and write classes and organizations today (see groups_orgs_rights_test.go).\n")
	out.WriteString("# actor | status | what is there afterwards, or the list's items | refusal\n")
	for i, op := range ops {
		fmt.Fprintf(&out, "\n## %s: %s (%s)\n", op.entity, op.name, op.route)
		for _, line := range cells[i] {
			out.WriteString(line + "\n")
		}
	}
	return out.String()
}

func (s *matrixStack) rightsCells(t *testing.T, op rightsOp, worlds *reusedWorld[*rightsWorld]) []string {
	t.Helper()
	lines := make([]string, 0, len(rightsActors))
	for _, actor := range rightsActors {
		w := worlds.next(t)
		w.actor = actor.id
		if op.prepare != nil {
			op.prepare(t, s, w, actor.id)
		}
		req := op.request(w, actor.id)
		path, _, _ := strings.Cut(strings.TrimPrefix(req.path, "/api/v1"), "?")
		require.Equal(t, op.route, req.method+" "+uuidPattern.ReplaceAllString(path, ":id"), "%s calls another route than it says", op.name)
		code, body := s.do(t, actor.id, req)
		if code >= http.StatusInternalServerError {
			t.Logf("%s by %s answered %d: %s", op.name, actor.label, code, body)
		}
		lines = append(lines, renderCell(t, op, actor.label, w, code, body))
		worlds.settle(t)
	}
	return lines
}

// renderCell is one golden line: the actor, the status, what is there
// afterwards (or the list's items), the refusal, and a known-bug note.
func renderCell(t *testing.T, op rightsOp, actor string, w *rightsWorld, code int, body string) string {
	t.Helper()
	line := fmt.Sprintf("%-23s %d", actor, code)
	switch {
	case op.state != nil:
		line += "  " + op.state(w)
	case op.isList() && code == http.StatusOK:
		line += "  " + listItems(t, w, op.entity, body)
	}
	if code >= http.StatusBadRequest {
		line += "  | " + refusal(w, body)
	}
	if wrong, known := knownWrong(op.name, actor); known {
		assert.Equal(t, wrong.status, code, "%s by %s no longer answers its known wrong status: remove its knownWrongCells entry (%s)", op.name, actor, wrong.note)
		line += "  # " + wrong.note
	}
	return strings.TrimRight(line, " ")
}

func listItems(t *testing.T, w *rightsWorld, entity, body string) string {
	t.Helper()
	var page struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &page), body)
	items := make([]string, 0, len(page.Data))
	for _, item := range page.Data {
		items = append(items, w.listItem(entity, item))
	}
	slices.Sort(items)
	return "[" + strings.Join(items, " ") + "]"
}

// refusal is the message of an error answer, with its ids named.
func refusal(w *rightsWorld, body string) string {
	var answer map[string]any
	if json.Unmarshal([]byte(body), &answer) != nil {
		return w.unlabel(body)
	}
	if nested, ok := answer["error"].(map[string]any); ok {
		text := fmt.Sprintf("%v: %v", nested["code"], nested["message"])
		// The reason the front words its upgrade prompt from (Organizations.vue).
		if details, ok := nested["details"].(map[string]any); ok && details["classroom_denied_reason"] != nil {
			text += fmt.Sprintf(" (classroom_denied_reason=%v)", details["classroom_denied_reason"])
		}
		return w.unlabel(text)
	}
	for _, key := range []string{"error_message", "msg", "error", "message"} {
		if text, ok := answer[key].(string); ok {
			return w.unlabel(text)
		}
	}
	return w.unlabel(body)
}

// The operations call exactly the generic routes the four entities mount, so
// a route added to them fails here rather than going unpinned.
func TestGroupsOrgsRights_OperationsCoverEveryMountedRoute(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	var called, mounted []string
	for _, op := range groupsOrgsRightsOps() {
		if !slices.Contains(called, op.route) {
			called = append(called, op.route)
		}
	}
	for route := range mountedEntityRoutes(t) {
		_, path, _ := strings.Cut(route, " ")
		for _, entity := range []string{"ClassGroup", "GroupMember", "Organization", "OrganizationMember"} {
			if base := ems.ResourceBasePath(entity); path == base || strings.HasPrefix(path, base+"/") {
				mounted = append(mounted, route)
			}
		}
	}
	slices.Sort(called)
	slices.Sort(mounted)
	assert.Equal(t, mounted, called, "the matrix's operations and the mounted routes differ")

	for _, wrong := range knownWrongCells {
		assert.True(t, slices.ContainsFunc(groupsOrgsRightsOps(), func(op rightsOp) bool { return op.name == wrong.op }),
			"knownWrongCells names an operation the matrix lacks: %q", wrong.op)
	}
}
