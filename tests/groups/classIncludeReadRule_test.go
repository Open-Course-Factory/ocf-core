package groups_tests

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/entityManagement/repositories"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
)

// nestedClasses is GroupG (students userStudent1 and userStudent2) nested
// under "ParentClass" (student parentStudent), with orgManager managing their
// organization.
type nestedClasses struct {
	db                     *gorm.DB
	childID, parentID      uuid.UUID
	child, parent, classes string
}

func setupNestedClasses(t *testing.T) nestedClasses {
	t.Helper()
	registerClassEntities(t)
	db := setupGroupMemberVisibilityDB(t)
	orgOne, _, childID := seedFixture(t, db)
	addOrgMember(t, db, orgOne, "orgManager", orgModels.OrgRoleManager)
	parent := &groupModels.ClassGroup{Name: "ParentClass", DisplayName: "Parent Class", OwnerUserID: "userTeacher", OrganizationID: &orgOne, MaxMembers: 50}
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(parent).Error)
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: parent.ID, UserID: "parentStudent", Role: groupModels.GroupMemberRoleMember, JoinedAt: time.Now(), IsActive: true,
	}).Error)
	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("id = ?", childID).Update("parent_group_id", parent.ID).Error)
	classes := "/api/v1/class-groups"
	return nestedClasses{db: db, childID: childID, parentID: parent.ID, child: classes + "/" + childID.String(), parent: classes + "/" + parent.ID.String(), classes: classes}
}

// #698: a student of the child class reads neither the parent class nor its
// members through an include, as their direct GET of the parent refuses.
func TestClassInclude_ChildStudent_DoesNotSeeTheParentClass(t *testing.T) {
	classes := setupNestedClasses(t)
	require.Equal(t, http.StatusNotFound, readByIDAs(t, classes.db, classes.parent, "userStudent1", "member").Code)

	for _, path := range []string{
		classes.child + "?include=ParentGroup.Members",
		classes.child + "?include=*",
		classes.classes + "?include=ParentGroup.Members",
		classes.classes + "?include=ParentGroup.Members&cursor=",
	} {
		response := readByIDAs(t, classes.db, path, "userStudent1", "member")
		require.Equal(t, http.StatusOK, response.Code, path)
		assert.Contains(t, response.Body.String(), "userStudent2", "%s: the student still sees their own class's members", path)
		assert.NotContains(t, response.Body.String(), "ParentClass", path)
		assert.NotContains(t, response.Body.String(), "parentStudent", path)
	}
}

func TestClassInclude_ParentStudent_DoesNotSeeTheChildClassMembers(t *testing.T) {
	classes := setupNestedClasses(t)
	require.Equal(t, http.StatusNotFound, readByIDAs(t, classes.db, classes.child, "parentStudent", "member").Code)

	response := readByIDAs(t, classes.db, classes.parent+"?include=SubGroups.Members", "parentStudent", "member")
	require.Equal(t, http.StatusOK, response.Code)
	assert.NotContains(t, response.Body.String(), "userStudent")
}

func TestClassInclude_OrgManagerAndAdministrator_SeeTheParentClassMembers(t *testing.T) {
	classes := setupNestedClasses(t)
	for _, caller := range [][]string{{"orgManager", "member"}, {"platform-admin", "administrator"}} {
		response := readByIDAs(t, classes.db, classes.child+"?include=ParentGroup.Members", caller[0], caller[1])
		require.Equal(t, http.StatusOK, response.Code)
		assert.Contains(t, response.Body.String(), "parentStudent", "%s may read the parent class", caller[0])
	}
}

// GORM's wildcard constant clause.Associations is the plain string "~~~as~~~":
// a path segment that names no relation is refused, so it cannot load every
// association unnarrowed.
func TestClassInclude_SegmentNamingNoRelation_IsRefused(t *testing.T) {
	classes := setupNestedClasses(t)
	for _, include := range []string{"~~~as~~~", "~~~as~~~.~~~as~~~", "ParentGroup.~~~as~~~"} {
		for _, path := range []string{classes.child + "?include=" + include, classes.classes + "?include=" + include, classes.classes + "?include=" + include + "&cursor="} {
			response := readByIDAs(t, classes.db, path, "userStudent1", "member")
			assert.Equal(t, http.StatusNotFound, response.Code, path)
			assert.NotContains(t, response.Body.String(), "parentStudent", path)
		}
		_, err := repositories.NewGenericRepository(classes.db).GetEntity(classes.childID, nil, "ClassGroup", []string{include})
		assert.Error(t, err, "an internal read refuses %s too", include)
	}
}

// addParentManager puts "parentManager" on the parent class's roster as a
// manager, with no seat on the sub-class.
func addParentManager(t *testing.T, classes nestedClasses) {
	t.Helper()
	require.NoError(t, classes.db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: classes.parentID, UserID: "parentManager", Role: groupModels.GroupMemberRoleManager, JoinedAt: time.Now(), IsActive: true,
	}).Error)
}

// A manager of the parent class reads its sub-classes and their member lists:
// by id, in the lists and through the parent's SubGroups.Members.
func TestClassRead_ParentClassManager_ReadsTheSubClassAndItsMembers(t *testing.T) {
	classes := setupNestedClasses(t)
	addParentManager(t, classes)
	var student groupModels.GroupMember
	require.NoError(t, classes.db.First(&student, "user_id = ?", "userStudent1").Error)

	assert.Equal(t, http.StatusOK, readByIDAs(t, classes.db, classes.child, "parentManager", "member").Code)
	assert.Equal(t, http.StatusOK, readByIDAs(t, classes.db, "/api/v1/group-members/"+student.ID.String(), "parentManager", "member").Code)
	for _, path := range []string{classes.classes, classes.classes + "?cursor=", classes.parent + "?include=SubGroups,SubGroups.Members"} {
		response := readByIDAs(t, classes.db, path, "parentManager", "member")
		require.Equal(t, http.StatusOK, response.Code, path)
		assert.Contains(t, response.Body.String(), "GroupG", path)
	}
	assert.Contains(t, readByIDAs(t, classes.db, classes.parent+"?include=SubGroups,SubGroups.Members", "parentManager", "member").Body.String(), "userStudent1")
}

// A member of the parent class gains nothing on its sub-classes: reading them
// takes a manager role on the parent.
func TestClassRead_ParentClassStudent_DoesNotReadTheSubClass(t *testing.T) {
	classes := setupNestedClasses(t)
	addParentManager(t, classes)
	var student groupModels.GroupMember
	require.NoError(t, classes.db.First(&student, "user_id = ?", "userStudent1").Error)

	assert.Equal(t, http.StatusNotFound, readByIDAs(t, classes.db, classes.child, "parentStudent", "member").Code)
	assert.Equal(t, http.StatusNotFound, readByIDAs(t, classes.db, "/api/v1/group-members/"+student.ID.String(), "parentStudent", "member").Code)
	for _, path := range []string{classes.classes, classes.classes + "?cursor=", classes.parent + "?include=SubGroups,SubGroups.Members"} {
		assert.NotContains(t, readByIDAs(t, classes.db, path, "parentStudent", "member").Body.String(), "GroupG", path)
	}
}
