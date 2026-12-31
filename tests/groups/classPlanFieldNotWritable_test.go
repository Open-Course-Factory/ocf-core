// tests/groups/classPlanFieldNotWritable_test.go
//
// #733: ClassGroup.SubscriptionPlanID is deprecated (the organization's plan
// governs) and nothing reads it, yet a trainer could write any plan id into it
// through POST and PATCH /class-groups. Both decode paths must ignore it, so the
// column cannot start meaning something the day a reader appears.
package groups_tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	entityServices "soli/formations/src/entityManagement/services"
	groupModels "soli/formations/src/groups/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassGroupCreate_SubscriptionPlanID_IsIgnored(t *testing.T) {
	registerClassEntities(t)
	gin.SetMode(gin.TestMode)
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps("ClassGroup")
	require.True(t, ok)

	body := `{"name":"b3-devops","display_name":"B3 DevOps","organization_id":"` + uuid.NewString() +
		`","subscription_plan_id":"` + uuid.NewString() + `"}`
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/class-groups", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")

	decoded, err := entityServices.NewGenericService(nil, nil).DecodeInputDtoForEntityCreation("ClassGroup", ctx)
	require.NoError(t, err)
	model, err := ops.ConvertDtoToModel(decoded)
	require.NoError(t, err)

	assert.Nil(t, model.(*groupModels.ClassGroup).SubscriptionPlanID, "a class's plan id must not be writable on create")
}

func TestClassGroupEdit_SubscriptionPlanID_IsIgnored(t *testing.T) {
	registerClassEntities(t)
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps("ClassGroup")
	require.True(t, ok)

	updates, err := controller.BuildUpdateMap(ops, map[string]any{"subscription_plan_id": uuid.NewString()})
	require.NoError(t, err)

	assert.NotContains(t, updates, "subscription_plan_id", "a class's plan id must not be writable on edit")
}
