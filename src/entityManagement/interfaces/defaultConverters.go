package entityManagementInterfaces

import (
	"fmt"
	"reflect"
	"sync"

	"gorm.io/gorm/schema"
)

// valueCopy writes a source value into a settable destination value.
type valueCopy func(dst, src reflect.Value)

// fieldPairing decides which side of a struct copy names the fields: every
// field of that side must find a same-named field on the other one.
type fieldPairing func(dstT, srcT reflect.Type) []fieldPair

type fieldPair struct {
	dstIndex []int
	srcIndex []int
	dstType  reflect.Type
	srcType  reflect.Type
}

// withDefaultConverters fills a nil output or create converter with one
// derived from field names, then wraps Extra and After. The reflection plan is
// built here, once per entity at registration, and panics on a field it cannot
// map so the mistake stops the boot. A nil DtoToMap stays nil: see
// DefaultDtoToMap.
func withDefaultConverters[M any, C any, E any, O any](c TypedEntityConverters[M, C, E, O]) TypedEntityConverters[M, C, E, O] {
	if c.ModelToDto == nil {
		c.ModelToDto = defaultModelToDto[M, O]()
	}
	// A create DTO without fields (struct{}) means the entity takes no
	// create: it keeps no converter, as before.
	if c.DtoToModel == nil && reflect.TypeFor[C]().NumField() > 0 {
		c.DtoToModel = defaultDtoToModel[C, M]()
	}
	if c.Extra != nil {
		c.DtoToMap = runExtra(c.DtoToMap, c.Extra)
	}
	if c.After != nil {
		c.DtoToModel = runAfter(c.DtoToModel, c.After)
	}
	return c
}

func defaultDtoToModel[C any, M any]() func(C) *M {
	copyFn := copyBetween(reflect.TypeFor[M](), reflect.TypeFor[C](), pairBySource)
	return func(input C) *M {
		model := new(M)
		copyFn(reflect.ValueOf(model).Elem(), reflect.ValueOf(input))
		return model
	}
}

// editColumn is one edit DTO field and the column it updates.
type editColumn struct {
	index     []int
	column    string
	modelType reflect.Type
	copyValue valueCopy
}

// DefaultDtoToMap maps each pointer field of E to the column GORM uses for
// the same-named field of M, and sends it only when it is not nil: a nil
// pointer, null included, is a field the request did not send.
//
// An entity names it as its DtoToMap; a nil DtoToMap keeps the generic PATCH's
// mapstructure fallback, which writes an explicit null as NULL, so existing
// entities do not change by accident.
//
// ponytail: JsonEncodeSerializedFields finds serializer:json values by the
// model's json tag first; such a field whose json tag differs from its column
// reaches GORM unencoded. Key that helper on the column when one turns up.
func DefaultDtoToMap[E any, M any]() func(E) map[string]any {
	fields := namedFields(reflect.TypeFor[E]())
	model := parseModelSchema[M]()
	columns := make([]editColumn, len(fields))
	for i, f := range fields {
		columns[i] = editColumnFor(f, model)
	}
	return func(input E) map[string]any {
		updates := map[string]any{}
		value := reflect.ValueOf(input)
		for _, col := range columns {
			sent := value.FieldByIndex(col.index)
			if sent.IsNil() {
				continue
			}
			converted := reflect.New(col.modelType).Elem()
			col.copyValue(converted, sent.Elem())
			updates[col.column] = converted.Interface()
		}
		return updates
	}
}

func editColumnFor(f reflect.StructField, model *schema.Schema) editColumn {
	if f.Type.Kind() != reflect.Pointer {
		panic(fmt.Sprintf("default converter: edit field %s must be a pointer, nil meaning not sent", f.Name))
	}
	modelField, ok := model.FieldsByName[f.Name]
	if !ok || modelField.DBName == "" {
		panic(fmt.Sprintf("default converter: edit field %s is not a column of %s", f.Name, model.Name))
	}
	// A nullable column (*time.Time) takes the pointed-to value: GORM writes
	// it the same way. ponytail: nil means "not sent", so the default cannot
	// set a column back to NULL, and neither can Extra, which sees the same
	// decoded DTO. An entity that needs it keeps a hand-written DtoToMap that
	// writes nil and lets RetainRequestedFields drop the fields not sent.
	return editColumn{
		index:     f.Index,
		column:    modelField.DBName,
		modelType: modelField.IndirectFieldType,
		copyValue: copyBetween(modelField.IndirectFieldType, f.Type.Elem(), pairBySource),
	}
}

// parseModelSchema reads M the way GORM does, so an explicit column tag is
// honoured. The naming strategy matches the one src/db opens the database with.
func parseModelSchema[M any]() *schema.Schema {
	model, err := schema.Parse(new(M), &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		panic(fmt.Sprintf("default converter: cannot read the GORM schema of %s: %v", reflect.TypeFor[M](), err))
	}
	return model
}

// runExtra panics without a base converter: the generic PATCH fallback would
// skip Extra in silence.
func runExtra[E any](build func(E) map[string]any, extra func(E, map[string]any)) func(E) map[string]any {
	if build == nil {
		panic(fmt.Sprintf("default converter: Extra on %s needs a DtoToMap, such as DefaultDtoToMap", reflect.TypeFor[E]()))
	}
	return func(input E) map[string]any {
		updates := build(input)
		extra(input, updates)
		return updates
	}
}

// runAfter panics without a base converter: an entity with no create DTO
// fields would never run it.
func runAfter[C any, M any](build func(C) *M, after func(C, *M)) func(C) *M {
	if build == nil {
		panic(fmt.Sprintf("default converter: After needs a DtoToModel, or a create DTO %s with fields", reflect.TypeFor[C]()))
	}
	return func(input C) *M {
		model := build(input)
		after(input, model)
		return model
	}
}

func defaultModelToDto[M any, O any]() func(*M) (O, error) {
	copyFn := copyBetween(reflect.TypeFor[O](), reflect.TypeFor[M](), pairByDestination)
	return func(model *M) (O, error) {
		var out O
		copyFn(reflect.ValueOf(&out).Elem(), reflect.ValueOf(model).Elem())
		return out, nil
	}
}

// copyBetween picks how one value type is copied into another. The cases do
// not overlap, so their order carries no meaning.
// ponytail: a pointer to a nested DTO of another type (*AddressOutput from
// *Address) fails at boot; add a pointer case when an entity needs one.
func copyBetween(dstT, srcT reflect.Type, pairing fieldPairing) valueCopy {
	bothSlices := dstT.Kind() == reflect.Slice && srcT.Kind() == reflect.Slice
	bothStructs := dstT.Kind() == reflect.Struct && srcT.Kind() == reflect.Struct
	// ConvertibleTo also turns an int into a one-rune string: refuse any
	// conversion to or from a string.
	convertible := srcT.ConvertibleTo(dstT) && (dstT.Kind() == reflect.String) == (srcT.Kind() == reflect.String)
	// A struct with no exported field (time.Time, type Day time.Time) can only
	// convert as a whole. Any other struct is walked even when Go could
	// convert it, so nil slices inside become [] and computed fields stay zero.
	opaqueStructs := bothStructs && len(namedFields(dstT)) == 0
	switch {
	case bothSlices:
		return copySlice(dstT, srcT, pairing)
	case !bothSlices && dstT == srcT:
		return func(dst, src reflect.Value) { dst.Set(src) }
	case !bothSlices && dstT != srcT && convertible && (!bothStructs || opaqueStructs):
		return func(dst, src reflect.Value) { dst.Set(src.Convert(dstT)) }
	case !bothSlices && dstT != srcT && bothStructs && !opaqueStructs:
		return copyStruct(dstT, srcT, pairing)
	}
	panic(fmt.Sprintf("default converter: cannot copy %s into %s", srcT, dstT))
}

// copySlice turns a nil slice into an empty one, so the API sends [] and not
// null, and converts the elements when the slice types differ.
func copySlice(dstT, srcT reflect.Type, pairing fieldPairing) valueCopy {
	if dstT == srcT {
		return func(dst, src reflect.Value) {
			if src.IsNil() {
				dst.Set(reflect.MakeSlice(dstT, 0, 0))
				return
			}
			dst.Set(src)
		}
	}
	copyElem := copyBetween(dstT.Elem(), srcT.Elem(), pairing)
	return func(dst, src reflect.Value) {
		out := reflect.MakeSlice(dstT, src.Len(), src.Len())
		for i := range src.Len() {
			copyElem(out.Index(i), src.Index(i))
		}
		dst.Set(out)
	}
}

func copyStruct(dstT, srcT reflect.Type, pairing fieldPairing) valueCopy {
	pairs := pairing(dstT, srcT)
	if len(pairs) == 0 {
		panic(fmt.Sprintf("default converter: %s shares no exported field with %s, nothing would be copied", dstT, srcT))
	}
	copies := make([]valueCopy, len(pairs))
	for i, p := range pairs {
		copies[i] = copyBetween(p.dstType, p.srcType, pairing)
	}
	return func(dst, src reflect.Value) {
		for i, p := range pairs {
			copies[i](dst.FieldByIndex(p.dstIndex), src.FieldByIndex(p.srcIndex))
		}
	}
}

// pairByDestination names fields from the output DTO: each must have a source
// on the model, unless tagged ems:"computed" for code that fills it later.
func pairByDestination(dstT, srcT reflect.Type) []fieldPair {
	var pairs []fieldPair
	for _, f := range namedFields(dstT) {
		if f.Tag.Get("ems") == "computed" {
			continue
		}
		src := sameNamedField(f, dstT, srcT)
		pairs = append(pairs, fieldPair{dstIndex: f.Index, srcIndex: src.Index, dstType: f.Type, srcType: src.Type})
	}
	return pairs
}

// pairBySource names fields from the create DTO: each must set a model field.
func pairBySource(dstT, srcT reflect.Type) []fieldPair {
	var pairs []fieldPair
	for _, f := range namedFields(srcT) {
		dst := sameNamedField(f, srcT, dstT)
		pairs = append(pairs, fieldPair{dstIndex: dst.Index, srcIndex: f.Index, dstType: dst.Type, srcType: f.Type})
	}
	return pairs
}

// sameNamedField finds the field of other named like f, declared on owner.
func sameNamedField(f reflect.StructField, owner, other reflect.Type) reflect.StructField {
	match, ok := other.FieldByName(f.Name)
	if !ok || !match.IsExported() {
		panic(fmt.Sprintf("default converter: %s.%s has no field %s on %s", owner, f.Name, f.Name, other))
	}
	return match
}

// namedFields lists the exported fields of t, promoted ones included; the
// embedded structs themselves are skipped, their fields stand for them.
func namedFields(t reflect.Type) []reflect.StructField {
	var out []reflect.StructField
	for _, f := range reflect.VisibleFields(t) {
		if f.Anonymous || !f.IsExported() {
			continue
		}
		out = append(out, f)
	}
	return out
}
