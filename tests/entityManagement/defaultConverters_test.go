package entityManagement_tests

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authRegistration "soli/formations/src/auth/entityRegistration"
	authModels "soli/formations/src/auth/models"
	featureRegistration "soli/formations/src/configuration/entityRegistration"
	configModels "soli/formations/src/configuration/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
)

var goldenTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func goldenBase(id string) entityManagementModels.BaseModel {
	base := entityManagementModels.BaseModel{ID: uuid.MustParse(id), OwnerIDs: []string{"owner-a"}}
	base.CreatedAt = goldenTime
	base.UpdatedAt = goldenTime.Add(time.Hour)
	return base
}

// registeredOutputJSON converts model through the converter the real
// registration installs, and returns what the API would send.
func registeredOutputJSON(t *testing.T, register func(*ems.EntityRegistrationService), entity string, model any) string {
	t.Helper()
	service := ems.NewEntityRegistrationService()
	register(service)
	ops, ok := service.GetEntityOps(entity)
	require.True(t, ok)
	out, err := ops.ConvertModelToDto(model)
	require.NoError(t, err)
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	return string(raw)
}

// The JSON below was taken from the hand-written converters; the default ones
// that replace them must produce the same bytes.
func TestFeatureOutput_MatchesGoldenJSON(t *testing.T) {
	withValue := &configModels.Feature{
		BaseModel: goldenBase("0190a000-0000-7000-8000-000000000001"),
		Key:       "labs", Name: "Labs", Description: "Labs module",
		Enabled: true, Public: true, Category: "modules", Module: "labs", Value: "42",
	}
	withoutValue := &configModels.Feature{
		BaseModel: goldenBase("0190a000-0000-7000-8000-000000000002"),
		Key:       "terminals", Name: "Terminals", Category: "modules", Module: "terminals",
	}

	assert.JSONEq(t, `{"id":"0190a000-0000-7000-8000-000000000001","key":"labs","name":"Labs","description":"Labs module","enabled":true,"public":true,"category":"modules","module":"labs","value":"42","created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T04:04:05Z"}`,
		registeredOutputJSON(t, featureRegistration.RegisterFeature, "Feature", withValue))
	assert.Equal(t, `{"id":"0190a000-0000-7000-8000-000000000002","key":"terminals","name":"Terminals","description":"","enabled":false,"public":false,"category":"modules","module":"terminals","created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T04:04:05Z"}`,
		registeredOutputJSON(t, featureRegistration.RegisterFeature, "Feature", withoutValue))
}

func TestSshKeyOutput_MatchesGoldenJSONWithoutPrivateKey(t *testing.T) {
	key := &authModels.SshKey{
		BaseModel:  goldenBase("0190a000-0000-7000-8000-000000000003"),
		KeyName:    "laptop",
		PrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----secret",
	}

	got := registeredOutputJSON(t, authRegistration.RegisterSshKey, "SshKey", key)

	assert.Equal(t, `{"id":"0190a000-0000-7000-8000-000000000003","name":"laptop","created_at":"2026-01-02T03:04:05Z"}`, got)
	assert.NotContains(t, got, "secret")
}

type convProbeAddress struct {
	City string
}

type convProbeModel struct {
	entityManagementModels.BaseModel
	Title   string
	Tags    []string
	Labels  pq.StringArray
	Level   int32
	Address convProbeAddress
	Secret  string
}

type convProbeAddressOutput struct {
	City string `json:"city"`
}

type convProbeOutput struct {
	ID        uuid.UUID              `json:"id"`
	Title     string                 `json:"title"`
	Tags      []string               `json:"tags"`
	Labels    []string               `json:"labels"`
	Level     int64                  `json:"level"`
	Address   convProbeAddressOutput `json:"address"`
	CreatedAt time.Time              `json:"created_at"`
	Score     int                    `json:"score" ems:"computed"`
}

type convProbeCreate struct {
	Title string
}

type convProbeEdit struct {
	Title *string
}

func defaultProbeOps() entityManagementInterfaces.EntityOperations {
	return entityManagementInterfaces.NewTypedEntityOps(
		entityManagementInterfaces.TypedEntityConverters[convProbeModel, convProbeCreate, convProbeEdit, convProbeOutput]{})
}

func TestDefaultModelToDto_CopiesSameNamedFieldsAndEmptiesNilSlices(t *testing.T) {
	model := &convProbeModel{
		BaseModel: goldenBase("0190a000-0000-7000-8000-000000000004"),
		Title:     "Probe", Labels: pq.StringArray{"a"}, Level: 3,
		Address: convProbeAddress{City: "Lyon"}, Secret: "never",
	}

	out, err := defaultProbeOps().ConvertModelToDto(model)
	require.NoError(t, err)
	raw, err := json.Marshal(out)
	require.NoError(t, err)

	assert.Equal(t, `{"id":"0190a000-0000-7000-8000-000000000004","title":"Probe","tags":[],"labels":["a"],"level":3,"address":{"city":"Lyon"},"created_at":"2026-01-02T03:04:05Z","score":0}`, string(raw))
}

type convProbeOrphanOutput struct {
	Missing string
}

func TestDefaultModelToDto_OutputFieldWithoutSource_FailsAtRegistration(t *testing.T) {
	assert.PanicsWithValue(t,
		"default converter: entityManagement_tests.convProbeOrphanOutput.Missing has no field Missing on entityManagement_tests.convProbeModel",
		func() {
			entityManagementInterfaces.NewTypedEntityOps(
				entityManagementInterfaces.TypedEntityConverters[convProbeModel, convProbeCreate, convProbeEdit, convProbeOrphanOutput]{})
		})
}

func TestDefaultDtoToModel_SetsSameNamedFieldsThenRunsAfter(t *testing.T) {
	ops := entityManagementInterfaces.NewTypedEntityOps(
		entityManagementInterfaces.TypedEntityConverters[convProbeModel, convProbeCreate, convProbeEdit, convProbeOutput]{
			After: func(input convProbeCreate, model *convProbeModel) { model.Secret = "set by " + input.Title },
		})

	model, err := ops.ConvertDtoToModel(convProbeCreate{Title: "Probe"})
	require.NoError(t, err)

	assert.Equal(t, &convProbeModel{Title: "Probe", Secret: "set by Probe"}, model)
}
