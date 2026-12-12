package controller

import (
	"encoding/json"
	stdErrors "errors"
	"net/http"
	"reflect"
	"strings"
	"time"

	"soli/formations/src/auth/errors"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
)

// StringToUUIDHook converts string to uuid.UUID for mapstructure decoding
func StringToUUIDHook() mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		// Check if we're converting from string to uuid.UUID
		if f.Kind() != reflect.String {
			return data, nil
		}

		// Check if target type is uuid.UUID
		uuidType := reflect.TypeFor[uuid.UUID]()
		if t != uuidType {
			return data, nil
		}

		// Convert string to UUID
		str := data.(string)
		if str == "" {
			return uuid.Nil, nil
		}

		parsed, err := uuid.Parse(str)
		if err != nil {
			return nil, err
		}

		return parsed, nil
	}
}

// JsonEncodeSerializedFields inspects the model struct for fields tagged with
// gorm:"serializer:json" and JSON-encodes corresponding values in updateMap.
// This is necessary because GORM's Updates(map[string]any) bypasses the
// serializer:json tag, passing raw Go values (e.g. []string) directly to the
// SQL driver instead of JSON-encoding them first.
func JsonEncodeSerializedFields(model any, updateMap map[string]any) {
	if model == nil || updateMap == nil {
		return
	}

	t := reflect.TypeOf(model)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return
	}

	CollectSerializerFields(t, updateMap)
}

// CollectSerializerFields walks struct fields (including embedded structs)
// looking for gorm:"serializer:json" tags and JSON-encodes matching map values.
func CollectSerializerFields(t reflect.Type, updateMap map[string]any) {
	for field := range t.Fields() {

		// Recurse into embedded (anonymous) structs
		if field.Anonymous {
			ft := field.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				CollectSerializerFields(ft, updateMap)
			}
			continue
		}

		// Check if field has gorm:"serializer:json"
		gormTag := field.Tag.Get("gorm")
		if !strings.Contains(gormTag, "serializer:json") {
			continue
		}

		// Determine the map key: prefer json tag, fall back to GORM column tag,
		// then derive from the struct field name using snake_case.
		mapKey := ""
		if jsonTag := field.Tag.Get("json"); jsonTag != "" && jsonTag != "-" {
			mapKey = strings.SplitN(jsonTag, ",", 2)[0]
		}
		if mapKey == "" {
			// Check for explicit gorm column tag
			gormParts := strings.SplitSeq(gormTag, ";")
			for part := range gormParts {
				part = strings.TrimSpace(part)
				if after, ok := strings.CutPrefix(part, "column:"); ok {
					mapKey = after
					break
				}
			}
		}
		if mapKey == "" {
			// Fall back to snake_case of the field name (GORM default)
			mapKey = CamelToSnake(field.Name)
		}
		if mapKey == "" {
			continue
		}

		val, exists := updateMap[mapKey]
		if !exists || val == nil {
			continue
		}

		// Only encode slices, arrays, and maps — scalar types don't need encoding
		rv := reflect.ValueOf(val)
		kind := rv.Kind()
		if kind == reflect.Slice || kind == reflect.Array || kind == reflect.Map {
			encoded, err := json.Marshal(val)
			if err == nil {
				updateMap[mapKey] = string(encoded)
			}
		}
	}
}

// stringFieldsOf inspects an Edit DTO instance and returns the set of
// JSON tag names whose target field is a string or *string. The PATCH
// cleanup uses this to decide whether an empty-string value in the
// inbound map represents "clear the field" (string target → keep) or
// "no change" (non-string target → drop, since "" can't decode to UUID,
// time, or be a meaningful zero for bool/int under WeaklyTypedInput).
//
// dto may be a value, pointer, or nil. Returns an empty set on anything
// that's not a struct so the caller can skip the lookup safely.
func stringFieldsOf(dto any) map[string]bool {
	out := map[string]bool{}
	if dto == nil {
		return out
	}
	t := reflect.TypeOf(dto)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return out
	}
	for field := range t.Fields() {
		ft := field.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() != reflect.String {
			continue
		}
		// Resolve the JSON tag (preferred) or fall back to mapstructure
		// or snake_case of the field name to match the inbound map keys.
		key := ""
		if jsonTag := field.Tag.Get("json"); jsonTag != "" && jsonTag != "-" {
			key = strings.SplitN(jsonTag, ",", 2)[0]
		}
		if key == "" {
			if msTag := field.Tag.Get("mapstructure"); msTag != "" && msTag != "-" {
				key = strings.SplitN(msTag, ",", 2)[0]
			}
		}
		if key == "" {
			key = CamelToSnake(field.Name)
		}
		if key != "" {
			out[key] = true
		}
	}
	return out
}

// CamelToSnake converts a Go CamelCase field name to snake_case,
// matching GORM's default column naming convention.
func CamelToSnake(s string) string {
	var result strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				result.WriteByte('_')
			}
			result.WriteRune(r + ('a' - 'A'))
		} else {
			result.WriteRune(r)
		}
	}
	return result.String()
}

// RetainRequestedFields narrows an update map to the fields the caller actually
// sent (#443).
//
// EditEntity decodes a sparse PATCH body into a FULL edit-DTO struct and then
// converts that whole struct to a map. Fields nobody mentioned therefore arrive
// as zero values — nil pointers, empty strings, false — and GORM's Updates(map)
// writes every key it is given. A one-field PATCH consequently blanked the rest
// of the row. Observed on subscription plans: PATCH {"is_catalog": false}
// returned 204 and wiped the name, both budget fields and every capability flag.
//
// Presence in the request is the only sound signal. A zero value cannot be told
// apart from "unset" once it is in the struct, and PATCH semantics require that
// callers can genuinely set false or "" — so the decision has to be made against
// the inbound map, before that information is lost.
//
// Conservative on purpose: a key that maps to no DTO field is left alone, since a
// converter may inject one and removing it would break whatever it was for.
func RetainRequestedFields(editDto any, inbound map[string]any, updateMap map[string]any) {
	if updateMap == nil || inbound == nil || editDto == nil {
		return
	}

	t := reflect.TypeOf(editDto)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return
	}

	for _, field := range requestFieldKeys(t) {
		if _, sent := inbound[field.requestKey]; sent {
			continue
		}
		delete(updateMap, field.updateKey)
	}
}

// fieldKeys pairs the name a field carries in the request body with the name it
// carries in the update map. They usually match, but a mapstructure tag may
// rename one side.
type fieldKeys struct {
	requestKey string
	updateKey  string
}

func requestFieldKeys(t reflect.Type) []fieldKeys {
	var out []fieldKeys
	for field := range t.Fields() {

		if field.Anonymous {
			ft := field.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				out = append(out, requestFieldKeys(ft)...)
			}
			continue
		}

		jsonKey := ""
		if tag := field.Tag.Get("json"); tag != "" && tag != "-" {
			jsonKey = strings.SplitN(tag, ",", 2)[0]
		}
		msKey := ""
		if tag := field.Tag.Get("mapstructure"); tag != "" && tag != "-" {
			msKey = strings.SplitN(tag, ",", 2)[0]
		}

		snake := CamelToSnake(field.Name)
		requestKey := jsonKey
		if requestKey == "" {
			requestKey = msKey
		}
		if requestKey == "" {
			requestKey = snake
		}
		updateKey := msKey
		if updateKey == "" {
			updateKey = jsonKey
		}
		if updateKey == "" {
			updateKey = snake
		}

		out = append(out, fieldKeys{requestKey: requestKey, updateKey: updateKey})
	}
	return out
}

// ErrPatchBodyNotObject refuses a PATCH body that is not a JSON object.
var ErrPatchBodyNotObject = stdErrors.New("the PATCH body must be a JSON object")

// BuildUpdateMap turns a decoded PATCH body into the update map GORM writes:
// the entity's DtoToMap converter, or the mapstructure fallback, narrowed to
// the fields the body names. EditEntity and the converter contract test both
// go through it, so the test sees exactly what a request would write.
func BuildUpdateMap(ops entityManagementInterfaces.EntityOperations, body any) (map[string]any, error) {
	// Any other JSON value would skip the field narrowing below: a `null`
	// body decoded to a zero DTO and blanked the whole row.
	inbound, isObject := body.(map[string]any)
	if !isObject {
		return nil, ErrPatchBodyNotObject
	}
	decodedData := ops.NewEditDto()

	// Clean up the input map: drop empty strings ONLY for fields whose
	// target DTO type is not a string (e.g. *uuid.UUID, *time.Time, *bool).
	// Empty strings on those would either fail to decode (time) or coerce
	// to surprising zero values (bool false, int 0) under WeaklyTypedInput.
	//
	// Empty strings on string / *string fields MUST be preserved — PATCH
	// semantics require that callers can clear an optional text field by
	// sending "". Dropping them silently caused issue: a PATCH with
	// {"description": ""} returned 204 but kept the previous value.
	stringFields := stringFieldsOf(decodedData)
	for key, value := range inbound {
		strValue, isString := value.(string)
		if !isString || strValue != "" {
			continue
		}
		if !stringFields[key] {
			delete(inbound, key)
		}
	}

	// Use mapstructure to decode the map into the proper DTO struct type
	// Configure to handle time.Time, UUID, and other complex types
	config := &mapstructure.DecoderConfig{
		WeaklyTypedInput: true,
		Result:           &decodedData,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			StringToUUIDHook(), // Handle UUID strings
			mapstructure.StringToTimeHookFunc(time.RFC3339), // Handle ISO8601 time strings
			mapstructure.StringToTimeDurationHookFunc(),     // Handle duration strings
		),
	}

	decoder, err := mapstructure.NewDecoder(config)
	if err != nil {
		return nil, err
	}
	if err := decoder.Decode(inbound); err != nil {
		return nil, err
	}

	var updateMap map[string]any

	// Use typed operations for DtoToMap
	result, opsErr := ops.ConvertEditDtoToMap(decodedData)
	if opsErr == nil {
		updateMap = result
	} else {
		// Fallback to mapstructure-based conversion
		updateMap = make(map[string]any)
		fallbackConfig := &mapstructure.DecoderConfig{
			WeaklyTypedInput: true,
			Result:           &updateMap,
		}
		fallbackDecoder, fallbackErr := mapstructure.NewDecoder(fallbackConfig)
		if fallbackErr == nil {
			fallbackDecoder.Decode(decodedData)
		}
	}

	// Narrow the map to what the caller actually asked to change. Without this a
	// sparse PATCH writes the whole struct — zero values included — and blanks
	// every column the request did not mention (#443).
	RetainRequestedFields(decodedData, inbound, updateMap)
	return updateMap, nil
}

func (genericController genericController) EditEntity(ctx *gin.Context) {
	entityName := GetEntityNameFromPath(ctx.FullPath())

	// Get typed operations for this entity
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName)
	if !ok {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "entity not registered: " + entityName})
		return
	}

	// Bind JSON request body - this creates a map[string]any
	body := ops.NewEditDto()
	bindError := ctx.BindJSON(&body)
	if errors.HandleError(http.StatusBadRequest, bindError, ctx) {
		return
	}

	updateMap, err := BuildUpdateMap(ops, body)
	status := http.StatusInternalServerError
	if stdErrors.Is(err, ErrPatchBodyNotObject) {
		status = http.StatusBadRequest
	}
	if errors.HandleError(status, err, ctx) {
		return
	}

	// Parse the entity ID from URL
	id, parseErr := uuid.Parse(ctx.Param("id"))
	if errors.HandleError(http.StatusBadRequest, parseErr, ctx) {
		return
	}

	// Get entity model interface
	entityModelInterface := genericController.genericService.GetEntityModelInterface(entityName)

	// JSON-encode values for fields with serializer:json to prevent GORM bypass
	JsonEncodeSerializedFields(entityModelInterface, updateMap)

	// Extract user context for hook authorization
	userId := ctx.GetString("userId")
	userRoles := ctx.GetStringSlice("userRoles")

	// Perform the update with the map (GORM Updates requires map[string]any)
	errorUpdate := genericController.genericService.EditEntityWithUser(id, entityName, entityModelInterface, updateMap, userId, userRoles...)
	if errorUpdate != nil {
		// Map by the error's own status: a validation-hook rejection is 400, a
		// missing row is 404, a DB failure is 500 — not a blanket 404.
		HandleEntityError(ctx, errorUpdate)
		return
	}

	ctx.JSON(http.StatusNoContent, "Done")
}
