package authorization_tests

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"

	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	controller "soli/formations/src/entityManagement/routes"
	scenarioModels "soli/formations/src/scenarios/models"
)

// converterException is a field and case the converter contract does not hold
// for, on purpose or as a known bug found by these tests. Each one is a
// decision visible in review; "*" covers every field or every case.
type converterException struct {
	entity string
	field  string
	kase   string
	reason string
}

// The PATCH cases each edit field is sent with.
const (
	caseNonZero = "non-zero"
	caseZero    = "zero"
	caseNull    = "null"
)

const (
	goFieldNameKeys   = "suspected bug: no DtoToMap and no mapstructure tags, so the fallback keys are Go field names that RetainRequestedFields does not narrow: a PATCH writes every field"
	emptyStringIgnore = "the converter ignores an empty string, kept as is"
	timeAsString      = "the output formats the time as a string"
	notCopied         = "suspected omission: the hand converter does not copy it"
	nullWritten       = "an explicit null is written as NULL, where other entities read it as not sent"
	labMachineField   = "a machine field: ScenarioMachineTemplateHook moves it onto the lab's main machine template, it is not a scenarios column"
	templateHookKey   = "not a column: the template hooks take it out of the update"
	objectList        = "a list of objects, which the contract has no PATCH sample for"
)

var editContractExceptions = []converterException{
	{"BillingAddress", "*", caseNull, nullWritten},
	{"Feature", "*", caseNull, nullWritten},
	{"OrganizationRolePlan", "*", caseNull, nullWritten},
	{"SubscriptionPlan", "*", caseNull, nullWritten},
	{"UsageMetrics", "*", "*", goFieldNameKeys},
	{"EmailTemplate", "DisplayName", caseZero, emptyStringIgnore},
	{"EmailTemplate", "HTMLBody", caseZero, emptyStringIgnore},
	{"EmailTemplate", "Description", caseZero, emptyStringIgnore},
	{"EmailTemplate", "Subject", caseZero, emptyStringIgnore},
	{"EmailTemplate", "Variables", caseZero, emptyStringIgnore},
	{"GroupMember", "Role", caseZero, emptyStringIgnore},
	{"SshKey", "KeyName", caseZero, emptyStringIgnore},
	// The consent date is RGPD evidence: the server stamps its own time, never
	// the value the client sends (!860).
	{"UserSetting", "RecordingAcknowledgedAt", "*", "the server stamps its own time"},
	{"Organization", "AllowedBackends", "*", "the converter JSON-encodes the list itself for its serializer:json column"},
	{"Page", "ParentSectionTitle", "*", "suspected bug: writes parent_section_title, which is not a column of Page"},
	{"Page", "Toc", caseZero, "the converter drops an empty list"},
	{"Page", "Content", caseZero, "the converter drops an empty list"},
	{"Chapter", "Sections", "*", "nested rows, not a column of Chapter"},
	{"Section", "Pages", "*", "nested rows, not a column of Section"},
	{"Section", "HiddenPages", caseZero, "suspected bug: the converter drops an empty list, so a PATCH cannot show every page again"},
	{"Terminal", "State", "*", "only the name is editable: state is synced from tt-backend"},
	{"Terminal", "PersistenceMode", "*", "only the name is editable: persistence mode is fixed at launch"},
	{"Scenario", "InstanceType", "*", labMachineField},
	{"Scenario", "Hostname", "*", labMachineField},
	{"Scenario", "ShellPrompt", "*", labMachineField},
	{"Scenario", "OsType", "*", labMachineField},
	{"Scenario", "RequiredFeatures", "*", labMachineField},
	{"Scenario", "SetupScript", "*", labMachineField},
	{"Scenario", "MachineApps", "*", labMachineField},
	{"Scenario", "MachineDisplay", "*", labMachineField},
	{"Scenario", "MachineBoot", "*", labMachineField},
	{"Scenario", "MachineTemplateID", "*", labMachineField},
	{"MachineTemplate", "Mode", "*", templateHookKey},
	{"MachineTemplate", "CompatibleInstanceTypes", "*", templateHookKey},
	{"MachineTemplate", "Ports", "*", objectList},
	{"MachineTemplate", "Disks", "*", objectList},
	{"MachineTemplate", "CategoryID", caseNull, nullWritten},
}

var outputContractExceptions = []converterException{
	{"GroupMember", "*", "*", "the converter calls Casdoor for the user"},
	{"Organization", "*", "*", "the converter queries the database for counts"},
	{"Chapter", "CreatedAt", "*", "suspected omission: the output string is left empty"},
	{"Chapter", "UpdatedAt", "*", "suspected omission: the output string is left empty"},
	{"Course", "Category", "*", notCopied},
	{"Course", "CourseID_str", "*", "the output derives it from ID"},
	{"Page", "CreatedAt", "*", timeAsString},
	{"Page", "UpdatedAt", "*", timeAsString},
	{"Schedule", "CreatedAt", "*", timeAsString},
	{"Schedule", "UpdatedAt", "*", timeAsString},
	{"Section", "CreatedAt", "*", timeAsString},
	{"Section", "UpdatedAt", "*", timeAsString},
	{"Theme", "CreatedAt", "*", timeAsString},
	{"Theme", "UpdatedAt", "*", timeAsString},
	{"Session", "Title", "*", notCopied},
	{"Terminal", "SubscriptionPlanID", "*", notCopied},
	{"UserSubscription", "SubscriptionBatchID", "*", notCopied},
	{"UserSubscription", "SubscriptionType", "*", notCopied},
	{"UserSubscription", "ExpiresAt", "*", notCopied},
	{"UserSubscription", "AssignedByUserID", "*", notCopied},
}

func isException(list []converterException, entity, field, kase string) bool {
	for _, e := range list {
		if e.entity == entity && (e.field == field || e.field == "*") && (e.kase == kase || e.kase == "*") {
			return true
		}
	}
	return false
}

var (
	contractUUID = "0190a000-0000-7000-8000-0000000000aa"
	contractTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
)

// patchCase is one value a client sends for a field in a PATCH body.
type patchCase struct {
	name string
	sent any
}

// patchCases lists what a client may send for a field of type t: a non-zero
// value, the zero value when JSON has one, and null when the field is a
// pointer. nil means the contract has no sample for that type.
func patchCases(t reflect.Type) []patchCase {
	values := patchValues(t)
	if values == nil {
		return nil
	}
	cases := []patchCase{{caseNonZero, values[0]}}
	if len(values) > 1 {
		cases = append(cases, patchCase{caseZero, values[1]})
	}
	if t.Kind() == reflect.Pointer {
		cases = append(cases, patchCase{caseNull, nil})
	}
	return cases
}

// patchValues returns a non-zero JSON value for type t and, when JSON has
// one, its zero value.
func patchValues(t reflect.Type) []any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == reflect.TypeFor[uuid.UUID]():
		return []any{contractUUID}
	case t == reflect.TypeFor[time.Time]():
		return []any{contractTime.Format(time.RFC3339)}
	case t == reflect.TypeFor[[]uuid.UUID]():
		return []any{[]any{contractUUID}, []any{}}
	}
	switch t.Kind() {
	case reflect.String:
		return []any{"sample", ""}
	case reflect.Bool:
		return []any{true, false}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return []any{float64(7), float64(0)}
	case reflect.Float32, reflect.Float64:
		return []any{1.5, float64(0)}
	case reflect.Map:
		if t.Key().Kind() == reflect.String {
			return []any{map[string]any{"sample": "value"}, map[string]any{}}
		}
	case reflect.Slice:
		switch t.Elem().Kind() {
		case reflect.String:
			return []any{[]any{"sample"}, []any{}}
		case reflect.Int:
			return []any{[]any{float64(7)}, []any{}}
		}
	}
	return nil
}

// requestKey is the name a client gives the field in a PATCH body.
func requestKey(f reflect.StructField) string {
	for _, tag := range []string{"json", "mapstructure"} {
		if name := strings.Split(f.Tag.Get(tag), ",")[0]; name != "" && name != "-" {
			return name
		}
	}
	return f.Name
}

func exportedFields(t reflect.Type) []reflect.StructField {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var out []reflect.StructField
	for _, f := range reflect.VisibleFields(t) {
		if !f.Anonymous && f.IsExported() {
			out = append(out, f)
		}
	}
	return out
}

func sameJSON(t *testing.T, want, got any) bool {
	t.Helper()
	w, err := json.Marshal(want)
	require.NoError(t, err)
	g, err := json.Marshal(got)
	require.NoError(t, err)
	return string(w) == string(g)
}

func sortedEntityNames(svc *ems.EntityRegistrationService) []string {
	var names []string
	for name := range svc.GetAllEntityRoles() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// TestEditConverters_EachEditField_WritesOnlyItsOwnColumn sends every field of
// every mounted PATCH, alone, through the same code EditEntity runs, and
// expects one key: a column of the model, holding the value sent.
func TestEditConverters_EachEditField_WritesOnlyItsOwnColumn(t *testing.T) {
	forEachPatchableEntity(t, func(name string, ops entityManagementInterfaces.EntityOperations, model *schema.Schema) {
		for _, field := range exportedFields(reflect.TypeOf(ops.NewEditDto())) {
			checkEditField(t, name, ops, model, field)
		}
	})
}

// forEachPatchableEntity boots the real registry and calls check for every
// entity with a PATCH route mounted, with its operations and GORM schema.
func forEachPatchableEntity(t *testing.T, check func(name string, ops entityManagementInterfaces.EntityOperations, model *schema.Schema)) {
	bootProductionEntitiesAndHooks(t)
	svc := ems.GlobalEntityRegistrationService
	for _, name := range sortedEntityNames(svc) {
		config := svc.GetSwaggerConfig(name)
		if config == nil || config.Update == nil {
			continue // no PATCH route mounted
		}
		ops, ok := svc.GetEntityOps(name)
		require.True(t, ok, name)
		model, err := schema.Parse(ops.NewModelInstance(), &sync.Map{}, schema.NamingStrategy{})
		require.NoError(t, err, name)
		check(name, ops, model)
	}
}

// checkEditField sends field alone, once per case, and expects the update map
// to hold one key: the column of the same-named model field, with the value sent. null is the
// exception: almost every converter reads a nil pointer as "not sent", so a
// null must write nothing.
func checkEditField(t *testing.T, entity string, ops entityManagementInterfaces.EntityOperations, model *schema.Schema, field reflect.StructField) {
	cases := patchCases(field.Type)
	if cases == nil && !isException(editContractExceptions, entity, field.Name, "*") {
		t.Errorf("%s.%s: no PATCH sample for type %s; add one or an exception", entity, field.Name, field.Type)
	}
	for _, c := range cases {
		nullWriter := c.name == caseNull && writesNull(entity, field.Name)
		if isException(editContractExceptions, entity, field.Name, c.name) && !nullWriter {
			continue
		}
		updates, err := controller.BuildUpdateMap(ops, map[string]any{requestKey(field): c.sent})
		if !assert.NoError(t, err, "%s.%s %s", entity, field.Name, c.name) {
			continue
		}
		if c.name == caseNull {
			checkNullCase(t, entity, field.Name, updates)
			continue
		}
		if !assert.Len(t, updates, 1, "%s.%s %s (%#v): update map %v", entity, field.Name, c.name, c.sent, updates) {
			continue
		}
		checkWritten(t, entity, field, model, c.sent, updates)
	}
}

// checkWritten expects updates to hold, under the column of the model field
// named like field (or its listed rename), the value sent.
func checkWritten(t *testing.T, entity string, field reflect.StructField, model *schema.Schema, sent any, updates map[string]any) {
	column := expectedColumn(entity, field.Name, model)
	written, ok := updates[column]
	if !assert.True(t, ok, "%s.%s: expected column %q, update map %v", entity, field.Name, column, updates) {
		return
	}
	assert.True(t, sameJSON(t, sent, written),
		"%s.%s: sent %#v, update map holds %#v", entity, field.Name, sent, written)
}

// editColumnRenames lists edit fields whose column is not the one of the
// same-named model field, on purpose. Each entry is a decision visible in review.
var editColumnRenames = map[string]string{}

// expectedColumn is the column a PATCH of field must write: its listed rename,
// or the column of the same-named model field ("" when there is none).
func expectedColumn(entity, field string, model *schema.Schema) string {
	if column, renamed := editColumnRenames[entity+"."+field]; renamed {
		return column
	}
	if modelField, ok := model.FieldsByName[field]; ok {
		return modelField.DBName
	}
	return ""
}

// writesNull tells whether the exception list records that a null on this
// field is written as NULL; that case is still checked, the other way round.
func writesNull(entity, field string) bool {
	for _, e := range editContractExceptions {
		if e.entity == entity && (e.field == field || e.field == "*") && e.kase == caseNull {
			return true
		}
	}
	return false
}

// checkNullCase expects a null to write nothing, unless the entity is listed
// as writing NULL: then it must still write exactly one NULL.
func checkNullCase(t *testing.T, entity, field string, updates map[string]any) {
	if !writesNull(entity, field) {
		assert.Empty(t, updates, "%s.%s null: a null pointer is a field not sent, but the update map holds %v", entity, field, updates)
		return
	}
	if assert.Len(t, updates, 1, "%s.%s null: listed as writing NULL, update map %v", entity, field, updates) {
		for _, written := range updates {
			assert.True(t, sameJSON(t, nil, written), "%s.%s null: listed as writing NULL, update map holds %#v", entity, field, written)
		}
	}
}

// TestEditConverters_TwoFieldBody_WritesBothColumns sends, for every mounted
// PATCH, the first two fields the contract covers together, and expects both
// columns and nothing else.
func TestEditConverters_TwoFieldBody_WritesBothColumns(t *testing.T) {
	forEachPatchableEntity(t, func(name string, ops entityManagementInterfaces.EntityOperations, model *schema.Schema) {
		fields := coveredNonZeroFields(name, reflect.TypeOf(ops.NewEditDto()))
		if len(fields) < 2 {
			return
		}
		body := map[string]any{}
		for _, f := range fields[:2] {
			body[requestKey(f)] = patchCases(f.Type)[0].sent
		}
		updates, err := controller.BuildUpdateMap(ops, body)
		if !assert.NoError(t, err, name) || !assert.Len(t, updates, 2, "%s: body %v, update map %v", name, body, updates) {
			return
		}
		for _, f := range fields[:2] {
			checkWritten(t, name, f, model, patchCases(f.Type)[0].sent, updates)
		}
	})
}

// coveredNonZeroFields lists the edit fields whose non-zero case the contract
// checks, in declaration order.
func coveredNonZeroFields(entity string, editType reflect.Type) []reflect.StructField {
	var out []reflect.StructField
	for _, f := range exportedFields(editType) {
		if patchCases(f.Type) != nil && !isException(editContractExceptions, entity, f.Name, caseNonZero) {
			out = append(out, f)
		}
	}
	return out
}

// fillModelSample sets every settable leaf field of model to a non-zero
// sample, and returns the names of the fields it set.
func fillModelSample(model reflect.Value) []string {
	var filled []string
	for _, f := range exportedFields(model.Type()) {
		target, err := model.FieldByIndexErr(f.Index)
		if err != nil {
			continue // behind a nil embedded pointer
		}
		value, ok := modelSample(f.Type, f.Name)
		if !ok {
			continue
		}
		target.Set(value)
		filled = append(filled, f.Name)
	}
	return filled
}

func modelSample(t reflect.Type, name string) (reflect.Value, bool) {
	if t.Kind() == reflect.Pointer {
		inner, ok := modelSample(t.Elem(), name)
		if !ok {
			return reflect.Value{}, false
		}
		ptr := reflect.New(t.Elem())
		ptr.Elem().Set(inner)
		return ptr, true
	}
	v := reflect.New(t).Elem()
	switch {
	case t == reflect.TypeFor[uuid.UUID]():
		v.Set(reflect.ValueOf(uuid.MustParse(contractUUID)))
		return v, true
	case t == reflect.TypeFor[time.Time]():
		v.Set(reflect.ValueOf(contractTime))
		return v, true
	}
	switch t.Kind() {
	case reflect.String:
		v.SetString("sample-" + name)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(7)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1.5)
	case reflect.Slice:
		if t.Elem().Kind() != reflect.String {
			return reflect.Value{}, false
		}
		v.Set(reflect.Append(v, reflect.ValueOf("sample-"+name).Convert(t.Elem())))
	default:
		return reflect.Value{}, false
	}
	return v, true
}

// convertWithoutPanic reports a converter that panics on a filled model as an
// error, so one entity does not hide the others.
// outputSampleAssociations loads, on an entity's sample model, the
// associations its output converter reads, as its read path preloads them.
var outputSampleAssociations = map[string]func(model any){
	"Scenario": func(model any) {
		model.(*scenarioModels.Scenario).Machines = scenarioModels.MainMachineOn(&scenarioModels.MachineTemplate{InstanceType: "sample"})
	},
}

func convertWithoutPanic(ops entityManagementInterfaces.EntityOperations, model any) (out any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("ModelToDto panics: %v", r)
		}
	}()
	return ops.ConvertModelToDto(model)
}

// TestOutputConverters_EverySameNamedField_CarriesTheModelValue fills a model
// of every registered entity and expects each output field named like a model
// field to carry that field's value.
func TestOutputConverters_EverySameNamedField_CarriesTheModelValue(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	svc := ems.GlobalEntityRegistrationService

	for _, name := range sortedEntityNames(svc) {
		ops, ok := svc.GetEntityOps(name)
		require.True(t, ok, name)
		model := reflect.New(reflect.TypeOf(ops.NewModelInstance()).Elem())
		filled := fillModelSample(model.Elem())
		if loadAssociations, ok := outputSampleAssociations[name]; ok {
			loadAssociations(model.Interface())
		}

		if isException(outputContractExceptions, name, "*", "*") {
			continue
		}
		out, err := convertWithoutPanic(ops, model.Interface())
		if !assert.NoError(t, err, name) {
			continue
		}
		output := reflect.Indirect(reflect.ValueOf(out))
		for _, field := range filled {
			outField := output.FieldByName(field)
			if !outField.IsValid() || isException(outputContractExceptions, name, field, "*") {
				continue
			}
			modelValue := model.Elem().FieldByName(field).Interface()
			assert.True(t, sameJSON(t, modelValue, outField.Interface()),
				"%s.%s: model holds %s, output holds %s", name, field,
				fmt.Sprint(modelValue), fmt.Sprint(outField.Interface()))
		}
	}
}
