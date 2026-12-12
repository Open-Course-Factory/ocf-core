package entityManagement_tests

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"

	"gorm.io/gorm"
	authRegistration "soli/formations/src/auth/entityRegistration"
	authModels "soli/formations/src/auth/models"
	featureRegistration "soli/formations/src/configuration/entityRegistration"
	configModels "soli/formations/src/configuration/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	controller "soli/formations/src/entityManagement/routes"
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

	assert.Equal(t, `{"id":"0190a000-0000-7000-8000-000000000001","key":"labs","name":"Labs","description":"Labs module","enabled":true,"public":true,"category":"modules","module":"labs","value":"42","created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T04:04:05Z"}`,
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

	// permissions is filled by the read handlers, not by the converter.
	assert.Equal(t, `{"permissions":{"update":false,"delete":false},"id":"0190a000-0000-7000-8000-000000000003","name":"laptop","created_at":"2026-01-02T03:04:05Z"}`, got)
	assert.NotContains(t, got, "secret")
}

type convProbeAddress struct {
	City string
}

type convProbeModel struct {
	entityManagementModels.BaseModel
	Title   string
	Tags    []string       `gorm:"serializer:json"`
	Labels  pq.StringArray `gorm:"type:text[]"`
	Level   int32
	Address convProbeAddress `gorm:"serializer:json"`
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

// DefaultConvProbe has a column whose name GORM does not derive from the
// field: the default edit converter must honour the tag.
type DefaultConvProbe struct {
	entityManagementModels.BaseModel
	Title  string
	Note   string `gorm:"column:remark"`
	Active bool
	DueAt  *time.Time
}

type defaultConvProbeInput struct {
	Title  string `json:"title"`
	Note   string `json:"note"`
	Active bool   `json:"active"`
}

type defaultConvProbeEdit struct {
	Title  *string    `json:"title"`
	Note   *string    `json:"note"`
	Active *bool      `json:"active"`
	DueAt  *time.Time `json:"due_at" mapstructure:"due_at"`
}

type defaultConvProbeOutput struct {
	ID     uuid.UUID `json:"id"`
	Title  string    `json:"title"`
	Note   string    `json:"note"`
	Active bool      `json:"active"`
}

// patchDefaultConvProbe sends body through the real generic PATCH handler and
// returns the row as stored afterwards.
func patchDefaultConvProbe(t *testing.T, db *gorm.DB, id uuid.UUID, body string) DefaultConvProbe {
	t.Helper()
	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.PATCH("/api/v1/default-conv-probes/:id", func(c *gin.Context) { gc.EditEntity(c) })

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/default-conv-probes/"+id.String(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var stored DefaultConvProbe
	require.NoError(t, db.First(&stored, "id = ?", id).Error)
	return stored
}

func TestDefaultDtoToMap_PatchWritesOnlySentFieldsUnderTheirColumns(t *testing.T) {
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.DisableAllHooks(true)
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "DefaultConvProbe",
		entityManagementInterfaces.TypedEntityRegistration[DefaultConvProbe, defaultConvProbeInput, defaultConvProbeEdit, defaultConvProbeOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[DefaultConvProbe, defaultConvProbeInput, defaultConvProbeEdit, defaultConvProbeOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[defaultConvProbeEdit, DefaultConvProbe](),
			},
		})
	t.Cleanup(func() { ems.GlobalEntityRegistrationService.UnregisterEntity("DefaultConvProbe") })

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&DefaultConvProbe{}))
	row := DefaultConvProbe{Title: "Old", Note: "keep", Active: true}
	require.NoError(t, db.Create(&row).Error)

	stored := patchDefaultConvProbe(t, db, row.ID, `{"title":"New"}`)
	assert.Equal(t, "New", stored.Title)
	assert.Equal(t, "keep", stored.Note)
	assert.True(t, stored.Active)

	stored = patchDefaultConvProbe(t, db, row.ID, `{"note":"changed","active":false,"due_at":"2026-01-02T03:04:05Z"}`)
	assert.Equal(t, "New", stored.Title)
	assert.Equal(t, "changed", stored.Note)
	assert.False(t, stored.Active)
	require.NotNil(t, stored.DueAt)
	assert.True(t, goldenTime.Equal(*stored.DueAt))
}

func TestDefaultDtoToMap_ExtraAddsKeysThatAreNotColumns(t *testing.T) {
	ops := entityManagementInterfaces.NewTypedEntityOps(
		entityManagementInterfaces.TypedEntityConverters[convProbeModel, convProbeCreate, convProbeEdit, convProbeOutput]{
			DtoToMap: entityManagementInterfaces.DefaultDtoToMap[convProbeEdit, convProbeModel](),
			Extra:    func(_ convProbeEdit, updates map[string]any) { updates["mode"] = "draft" },
		})
	title := "New"

	updates, err := ops.ConvertEditDtoToMap(convProbeEdit{Title: &title})
	require.NoError(t, err)

	assert.Equal(t, map[string]any{"title": "New", "mode": "draft"}, updates)
}

// The hand converter SshKey had ignored an empty name: a PATCH sending
// {"name": ""} must still leave the stored name alone.
func TestSshKeyPatch_EmptyName_IsIgnored(t *testing.T) {
	service := ems.NewEntityRegistrationService()
	authRegistration.RegisterSshKey(service)
	ops, ok := service.GetEntityOps("SshKey")
	require.True(t, ok)

	empty, err := controller.BuildUpdateMap(ops, map[string]any{"name": ""})
	require.NoError(t, err)
	renamed, err := controller.BuildUpdateMap(ops, map[string]any{"name": "laptop"})
	require.NoError(t, err)

	assert.Empty(t, empty)
	assert.Equal(t, map[string]any{"key_name": "laptop"}, renamed)
}

// Every entity with no DtoToMap, pointer-only edit DTO or not, keeps the
// generic PATCH's mapstructure fallback: it writes an explicit null as NULL,
// and the default converter would not.
func TestNoDtoToMap_KeepsTheLegacyFallback(t *testing.T) {
	ops := defaultProbeOps()
	title := "New"

	_, err := ops.ConvertEditDtoToMap(convProbeEdit{Title: &title})

	assert.EqualError(t, err, "no DtoToMap converter registered")
}

// probeDay is a named time.Time, as a model may declare one: Go converts it to
// time.Time, so the default must convert it rather than walk its fields.
type probeDay time.Time

type convProbeDayModel struct {
	entityManagementModels.BaseModel
	Due  probeDay
	Seen sql.NullTime
}

type convProbeDueOutput struct {
	Due time.Time
}

type convProbeSeenOutput struct {
	Seen time.Time
}

func TestDefaultModelToDto_ConvertibleStructType_CopiesTheValue(t *testing.T) {
	ops := entityManagementInterfaces.NewTypedEntityOps(
		entityManagementInterfaces.TypedEntityConverters[convProbeDayModel, struct{}, convProbeEdit, convProbeDueOutput]{})

	out, err := ops.ConvertModelToDto(&convProbeDayModel{Due: probeDay(goldenTime)})
	require.NoError(t, err)

	assert.True(t, goldenTime.Equal(out.(convProbeDueOutput).Due), "got %v", out)
}

// sql.NullTime cannot convert to time.Time and shares no exported field with
// it: copying it field by field would write a zero time without a word.
func TestDefaultModelToDto_StructSharingNoField_FailsAtRegistration(t *testing.T) {
	assert.Panics(t, func() {
		entityManagementInterfaces.NewTypedEntityOps(
			entityManagementInterfaces.TypedEntityConverters[convProbeDayModel, struct{}, convProbeEdit, convProbeSeenOutput]{})
	})
}

type convProbeDueCreate struct {
	Due time.Time
}

func TestDefaultDtoToModel_ConvertibleStructType_CopiesTheValue(t *testing.T) {
	ops := entityManagementInterfaces.NewTypedEntityOps(
		entityManagementInterfaces.TypedEntityConverters[convProbeDayModel, convProbeDueCreate, convProbeEdit, convProbeDueOutput]{})

	model, err := ops.ConvertDtoToModel(convProbeDueCreate{Due: goldenTime})
	require.NoError(t, err)

	assert.True(t, goldenTime.Equal(time.Time(model.(*convProbeDayModel).Due)))
}

type convProbeAddrModel struct {
	entityManagementModels.BaseModel
	Addr convProbeLines `gorm:"serializer:json"`
}

type convProbeLines struct {
	Lines []string
	Note  string
}

// convProbeLinesOutput has the same shape as convProbeLines, so Go could
// convert it whole; the default must still walk it, to empty nil slices and
// leave computed fields alone.
type convProbeLinesOutput struct {
	Lines []string `json:"lines"`
	Note  string   `json:"note" ems:"computed"`
}

type convProbeAddrOutput struct {
	Addr convProbeLinesOutput `json:"addr"`
}

func TestDefaultModelToDto_SameShapeNestedStruct_IsCopiedFieldByField(t *testing.T) {
	ops := entityManagementInterfaces.NewTypedEntityOps(
		entityManagementInterfaces.TypedEntityConverters[convProbeAddrModel, struct{}, convProbeEdit, convProbeAddrOutput]{})

	out, err := ops.ConvertModelToDto(&convProbeAddrModel{Addr: convProbeLines{Note: "from the model"}})
	require.NoError(t, err)
	raw, err := json.Marshal(out)
	require.NoError(t, err)

	assert.Equal(t, `{"addr":{"lines":[],"note":""}}`, string(raw))
}

// Any caller of BuildUpdateMap, not only the PATCH handler, must refuse a body
// that is not a JSON object: a null body decoded to a zero DTO and blanked the row.
func TestBuildUpdateMap_BodyNotAnObject_IsRefused(t *testing.T) {
	service := ems.NewEntityRegistrationService()
	authRegistration.RegisterSshKey(service)
	ops, ok := service.GetEntityOps("SshKey")
	require.True(t, ok)

	for _, body := range []any{nil, []any{"name"}, "name", float64(1)} {
		_, err := controller.BuildUpdateMap(ops, body)
		assert.ErrorIs(t, err, controller.ErrPatchBodyNotObject, "body %#v", body)
	}
}
