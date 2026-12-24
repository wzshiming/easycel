package easycel

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"
)

// Type provider for native types.
type Type interface {
	ref.Val
	ref.Type
	TagName() string
	GetRawType() reflect.Type
}

func newNativeTypeProvider(tagName string, adapter types.Adapter, provider types.Provider) *nativeTypeProvider {
	return &nativeTypeProvider{
		tagName:        tagName,
		conversions:    make(map[reflect.Type]*convertType),
		nativeTypes:    make(map[string]Type),
		rootTypes:      make(map[string]struct{}),
		visitedTypes:   make(map[reflect.Type]struct{}),
		ambiguousNames: make(map[string]struct{}),
		variables:      make(map[string]reflect.Type),
		baseAdapter:    adapter,
		baseProvider:   provider,
	}
}

var _ types.Provider = (*nativeTypeProvider)(nil)

type nativeTypeProvider struct {
	tagName     string
	conversions map[reflect.Type]*convertType
	// nativeTypes holds the types that CEL can resolve, by name: the types that
	// registerNativeType was called with, and the struct types of their fields.
	nativeTypes map[string]Type
	// rootTypes holds the names of the types that registerNativeType was called with.
	rootTypes map[string]struct{}
	// visitedTypes holds the struct types whose fields have been walked.
	visitedTypes map[reflect.Type]struct{}
	// ambiguousNames holds the names that several struct types of fields have.
	// None of these types is registered.
	ambiguousNames map[string]struct{}
	// variables holds the types of the variables, by name.
	variables    map[string]reflect.Type
	baseAdapter  types.Adapter
	baseProvider types.Provider
}

type convertType struct {
	targetType  reflect.Type
	convertFunc reflect.Value
}

func (tp *nativeTypeProvider) registerConversionsFunc(fun interface{}) error {
	typ := reflect.TypeOf(fun)
	if typ.Kind() != reflect.Func {
		return fmt.Errorf("conversion must be a function")
	}
	if typ.NumOut() != 1 {
		return fmt.Errorf("conversion must return a single value")
	}

	if !typ.Out(0).Implements(refValType) {
		return fmt.Errorf("conversion must return a value, must implement ref.Val")
	}

	if typ.NumIn() != 1 {
		return fmt.Errorf("conversion must accept a single value")
	}

	if typ.In(0).Implements(refValType) {
		return fmt.Errorf("conversion must accept a single value, must not implement ref.Val")
	}

	tp.conversions[typ.In(0)] = &convertType{
		targetType:  typ.Out(0),
		convertFunc: reflect.ValueOf(fun),
	}
	// CEL gets the result of the conversion, not a struct: the types of the fields
	// of a type with a conversion are not registered. The conversion can come after
	// the type.
	tp.resetNestedTypes()
	return nil
}

// registerNativeType registers the struct type rawType under its name, and the
// struct types that are reachable through its fields. Nothing is registered if
// it returns an error.
func (tp *nativeTypeProvider) registerNativeType(tagName string, rawType reflect.Type) (Type, error) {
	if rawType.Kind() != reflect.Struct {
		return nil, fmt.Errorf("unsupported native type: %v", rawType)
	}

	typeName := rawTypeName(rawType)
	if _, ok := tp.rootTypes[typeName]; ok {
		t := tp.nativeTypes[typeName]
		if t.GetRawType() != rawType {
			return nil, fmt.Errorf("native type name %v is used by different types: %v and %v",
				typeName, qualifiedTypeName(t.GetRawType()), qualifiedTypeName(rawType))
		}
		return t, nil
	}

	t, err := newStructType(tagName, rawType)
	if err != nil {
		return nil, err
	}
	// The type takes the name, also from a type that was found through a field.
	tp.rootTypes[typeName] = struct{}{}
	tp.nativeTypes[typeName] = t
	tp.registerFieldTypes(rawType)
	return t, nil
}

// resetNestedTypes registers the struct types of fields again, starting from the
// types that registerNativeType was called with.
func (tp *nativeTypeProvider) resetNestedTypes() {
	for typeName := range tp.nativeTypes {
		if _, ok := tp.rootTypes[typeName]; !ok {
			delete(tp.nativeTypes, typeName)
		}
	}
	clear(tp.visitedTypes)
	clear(tp.ambiguousNames)
	for typeName := range tp.rootTypes {
		tp.registerFieldTypes(tp.nativeTypes[typeName].GetRawType())
	}
}

// registerFieldTypes registers the struct types that are reachable through the
// fields of the struct type rawType. A type that was visited is skipped, which
// also ends the recursion on types that refer to themselves.
func (tp *nativeTypeProvider) registerFieldTypes(rawType reflect.Type) {
	if _, ok := tp.visitedTypes[rawType]; ok {
		return
	}
	tp.visitFieldTypes(getNestedStruct(rawType, tp.tagName))
}

func (tp *nativeTypeProvider) visitFieldTypes(nested *nestedStruct) {
	rawType := nested.structType.GetRawType()
	tp.visitedTypes[rawType] = struct{}{}

	// CEL gets the result of the conversion and never reads the fields.
	if _, ok := tp.conversions[rawType]; ok {
		return
	}
	for _, path := range nested.paths {
		if !tp.hasConversion(path) {
			tp.registerNestedType(path[len(path)-1])
		}
	}
}

// registerNestedType registers a struct type that was found through a field. It
// never takes the name of another type: the name stays with a type that
// registerNativeType was called with, and a name that several nested types have
// is given to none of them, whatever the order they are found in.
func (tp *nativeTypeProvider) registerNestedType(rawType reflect.Type) {
	if _, ok := tp.visitedTypes[rawType]; ok {
		return
	}

	nested := getNestedStruct(rawType, tp.tagName)
	typeName := nested.structType.TypeName()
	if _, ok := tp.rootTypes[typeName]; ok {
		// The name stays with the type that registerNativeType was called with.
	} else if _, ok := tp.ambiguousNames[typeName]; ok {
		// Other nested types have the name already.
	} else if _, ok := tp.nativeTypes[typeName]; ok {
		// Another nested type has the name.
		delete(tp.nativeTypes, typeName)
		tp.ambiguousNames[typeName] = struct{}{}
	} else {
		tp.nativeTypes[typeName] = nested.structType
	}
	tp.visitFieldTypes(nested)
}

// hasConversion reports whether one of the types has a conversion.
func (tp *nativeTypeProvider) hasConversion(path []reflect.Type) bool {
	if len(tp.conversions) == 0 {
		return false
	}
	for _, refType := range path {
		if _, ok := tp.conversions[refType]; ok {
			return true
		}
	}
	return false
}

// nestedStruct holds what a registry needs to register a struct type that it
// found through a field. It is shared between registries and must not be
// modified.
type nestedStruct struct {
	structType Type
	// paths holds the struct types that the fields hold, through pointers, lists
	// and maps. Each one comes with the types around it, from the type of the
	// field down to the struct type, which is last: for a field of the type
	// map[string][]*T these are the map, the list, the pointer and T. Fields that
	// CEL can't read are left out.
	paths [][]reflect.Type
}

var nestedStructMap cache[structKey, *nestedStruct]

func getNestedStruct(typ reflect.Type, tagName string) *nestedStruct {
	key := structKey{typ: typ, tagName: tagName}
	nested, ok := nestedStructMap.load(key)
	if ok {
		return nested
	}

	fieldMap := getStructFieldMap(typ, tagName)
	indexes := make([]int, 0, len(fieldMap))
	for _, i := range fieldMap {
		indexes = append(indexes, i)
	}
	slices.Sort(indexes)

	nested = &nestedStruct{
		structType: &structType{
			tagName:  tagName,
			typeName: rawTypeName(typ),
			refType:  typ,
		},
	}
	fieldTypes := make([]reflect.Type, 0, len(indexes))
	for _, i := range indexes {
		fieldType := typ.Field(i).Type
		if !isSupportedType(fieldType) || slices.Contains(fieldTypes, fieldType) {
			continue
		}
		fieldTypes = append(fieldTypes, fieldType)
		nested.paths = appendNestedStructPaths(nested.paths, nil, fieldType)
	}
	return nestedStructMap.store(key, nested)
}

// appendNestedStructPaths appends a path for each struct type that refType holds.
// parents holds the types around refType.
func appendNestedStructPaths(paths [][]reflect.Type, parents []reflect.Type, refType reflect.Type) [][]reflect.Type {
	switch refType.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map, reflect.Struct:
	default:
		return paths
	}
	if isCELValue(refType) {
		return paths
	}

	// The path gets an array of its own, the paths of a map share their parents.
	path := append(slices.Clone(parents), refType)
	switch refType.Kind() {
	case reflect.Map:
		paths = appendNestedStructPaths(paths, path, refType.Key())
		return appendNestedStructPaths(paths, path, refType.Elem())
	case reflect.Struct:
		return append(paths, path)
	}
	return appendNestedStructPaths(paths, path, refType.Elem())
}

// isCELValue reports whether values of the type are CEL values already, not
// native structs.
func isCELValue(refType reflect.Type) bool {
	return refType == timestampType || refType.Implements(refValType) || reflect.PointerTo(refType).Implements(refValType)
}

// qualifiedTypeName returns the type name with the full package path.
func qualifiedTypeName(refType reflect.Type) string {
	if refType.Name() == "" {
		return refType.String()
	}
	return refType.PkgPath() + "." + refType.Name()
}

// findNativeType returns the native type with the name.
//
// A type that was found through a field is left out if its name is also the
// path of a field of a variable, such as config.Server for the field Server of
// the variable config: CEL looks for a type with the name first, and would never
// read the field.
func (tp *nativeTypeProvider) findNativeType(typeName string) (Type, bool) {
	t, found := tp.nativeTypes[typeName]
	if !found {
		return nil, false
	}
	if _, ok := tp.rootTypes[typeName]; !ok && tp.isVariableField(typeName) {
		return nil, false
	}
	return t, true
}

// isVariableField reports whether the type name is also the path of a field, or
// of a key, of a variable.
func (tp *nativeTypeProvider) isVariableField(typeName string) bool {
	varName, fieldName, ok := strings.Cut(typeName, ".")
	if !ok {
		return false
	}
	varType, ok := tp.variables[varName]
	if !ok {
		return false
	}
	for varType.Kind() == reflect.Pointer {
		varType = varType.Elem()
	}
	switch varType.Kind() {
	case reflect.Struct:
		_, ok := getStructFieldMap(varType, tp.tagName)[fieldName]
		return ok
	case reflect.Map, reflect.Interface:
		// Any key can be selected.
		return true
	}
	return false
}

// unregisteredTypeValue returns the CEL type of a field that holds a struct type
// whose name is registered for another type. The struct type gets a name that
// is not registered, so that a value of the field can be passed on, but the
// fields of the other type are never selected on it. It returns false for any
// other field, which has the type that getTypeValue returns.
func (tp *nativeTypeProvider) unregisteredTypeValue(rawType reflect.Type) (*types.Type, bool) {
	switch rawType.Kind() {
	case reflect.Pointer:
		elem, ok := tp.unregisteredTypeValue(rawType.Elem())
		if !ok {
			return nil, false
		}
		return types.NewNullableType(elem), true
	case reflect.Slice, reflect.Array:
		elem, ok := tp.unregisteredTypeValue(rawType.Elem())
		if !ok {
			return nil, false
		}
		return types.NewListType(elem), true
	case reflect.Map:
		key, keyOK := tp.unregisteredTypeValue(rawType.Key())
		elem, elemOK := tp.unregisteredTypeValue(rawType.Elem())
		if !keyOK && !elemOK {
			return nil, false
		}
		if !keyOK {
			key = getTypeValue(rawType.Key())
		}
		if !elemOK {
			elem = getTypeValue(rawType.Elem())
		}
		return types.NewMapType(key, elem), true
	case reflect.Struct:
		t, ok := tp.nativeTypes[rawTypeName(rawType)]
		if !ok || t.GetRawType() == rawType || isCELValue(rawType) {
			return nil, false
		}
		return types.NewObjectType(unregisteredTypeName(rawType), getTrait(rawType)), true
	}
	return nil, false
}

// unregisteredTypeName returns the name of a struct type with the full package
// path, in a form that no type is registered with.
func unregisteredTypeName(rawType reflect.Type) string {
	typeName := qualifiedTypeName(rawType)
	if typeName == rawTypeName(rawType) {
		// There is no path to tell the name from a registered one.
		return strconv.Quote(typeName)
	}
	return typeName
}

func (tp *nativeTypeProvider) registerType(refType any) (Type, error) {
	switch rt := refType.(type) {
	case reflect.Type:
		rawType := rt
		return tp.registerNativeType(tp.tagName, rawType)
	case reflect.Value:
		rawType := rt.Type()
		return tp.registerNativeType(tp.tagName, rawType)
	default:
		return nil, fmt.Errorf("unsupported native type: %v (%T) must be reflect.Type or reflect.Value", rt, rt)
	}
}

// EnumValue proxies to the types.Provider configured at the times the NativeTypes
// option was configured.
func (tp *nativeTypeProvider) EnumValue(enumName string) ref.Val {
	return tp.baseProvider.EnumValue(enumName)
}

// FindIdent looks up natives type instances by qualified identifier, and if not found
// proxies to the composed types.Provider.
func (tp *nativeTypeProvider) FindIdent(typeName string) (ref.Val, bool) {
	if t, found := tp.findNativeType(typeName); found {
		return t, true
	}
	return tp.baseProvider.FindIdent(typeName)
}

func (tp *nativeTypeProvider) findStructRawType(structType string) (reflect.Type, bool) {
	t, found := tp.findNativeType(structType)
	if !found {
		return nil, false
	}
	rawType := t.GetRawType()

	return tp.toTargetType(rawType), true
}

func (tp *nativeTypeProvider) toTargetType(rawType reflect.Type) reflect.Type {
	convertInfo, ok := tp.conversions[rawType]
	if !ok {
		return rawType
	}
	return convertInfo.targetType
}

func (tp *nativeTypeProvider) toTargetValue(rawType reflect.Type, val reflect.Value) ([]reflect.Value, bool) {
	convertInfo, ok := tp.conversions[rawType]
	if !ok {
		return nil, false
	}

	// Convert the value using the conversion function.
	convertArgs := []reflect.Value{val}
	convertResult := convertInfo.convertFunc.Call(convertArgs)

	return convertResult, true
}

// FindStructType returns the Type give a qualified type name.
func (tp *nativeTypeProvider) FindStructType(structType string) (*types.Type, bool) {
	rawType, found := tp.findStructRawType(structType)
	if !found {
		return tp.baseProvider.FindStructType(structType)
	}
	if !isSupportedFieldType(rawType) {
		return nil, false
	}

	_, found = tp.findNativeType(structType)
	if !found {
		return tp.baseProvider.FindStructType(structType)
	}

	return types.NewTypeTypeWithParam(getTypeValue(rawType)), true
}

// FindStructFieldNames returns thet field names associated with the type, if the type
// is found.
func (tp *nativeTypeProvider) FindStructFieldNames(structType string) ([]string, bool) {
	rawType, found := tp.findStructRawType(structType)
	if !found {
		return nil, false
	}
	if !isSupportedFieldType(rawType) {
		return nil, false
	}

	fields := getStructFields(rawType, tp.tagName)
	return fields, true
}

// FindStructFieldType returns the field type for a checked type value. Returns
// false if the field could not be found.
func (tp *nativeTypeProvider) FindStructFieldType(structType, fieldName string) (*types.FieldType, bool) {
	rawType, found := tp.findStructRawType(structType)
	if !found {
		return tp.baseProvider.FindStructFieldType(structType, fieldName)
	}
	if !isSupportedFieldType(rawType) {
		return nil, false
	}

	fieldMap := getStructFieldMap(rawType, tp.tagName)
	if len(fieldMap) == 0 {
		return nil, false
	}

	fieldIndex, found := fieldMap[fieldName]
	if !found {
		return nil, false
	}

	fieldRawType := rawType.Field(fieldIndex)
	if !fieldRawType.IsExported() || !isSupportedType(fieldRawType.Type) {
		return nil, false
	}

	rawType = tp.toTargetType(fieldRawType.Type)
	typ := getTypeValue(rawType)
	if rawType == fieldRawType.Type {
		if unregistered, ok := tp.unregisteredTypeValue(rawType); ok {
			typ = unregistered
		}
	}

	ft := &types.FieldType{
		Type: typ,
		IsSet: func(obj any) bool {
			refVal := reflect.Indirect(reflect.ValueOf(obj))
			refField := refVal.Field(fieldIndex)
			return !refField.IsZero()
		},
	}

	getFrom := func(obj any) (reflect.Value, error) {
		if obj == nil {
			return reflect.Value{}, fmt.Errorf("failed to get field value: object is nil")
		}
		rawValue := reflect.ValueOf(obj)
		if rawValue.Kind() == reflect.Ptr {
			if rawValue.IsNil() {
				return reflect.Value{}, fmt.Errorf("failed to get field value: object is nil")
			}
			rawValue = rawValue.Elem()
		}

		refField := rawValue.Field(fieldIndex)
		return refField, nil
	}
	if rawType == fieldRawType.Type {
		ft.GetFrom = func(obj any) (any, error) {
			refField, err := getFrom(obj)
			if err != nil {
				return nil, err
			}
			return refField.Interface(), nil
		}
	} else {
		ft.GetFrom = func(obj any) (any, error) {
			refField, err := getFrom(obj)
			if err != nil {
				return nil, err
			}

			data, ok := tp.toTargetValue(fieldRawType.Type, refField)
			if !ok {
				return nil, fmt.Errorf("failed to convert field value")
			}
			return data[0].Interface(), nil
		}
	}

	return ft, true
}

// NewValue implements the types.Provider interface method.
func (tp *nativeTypeProvider) NewValue(typeName string, fields map[string]ref.Val) ref.Val {
	t, found := tp.findNativeType(typeName)
	if !found {
		return tp.baseProvider.NewValue(typeName, fields)
	}
	refPtr := reflect.New(t.GetRawType())
	refVal := refPtr.Elem()

	fieldMap := getStructFieldMap(t.GetRawType(), tp.tagName)
	if len(fieldMap) == 0 {
		return tp.baseProvider.NewValue(typeName, fields)
	}

	for fieldName, val := range fields {
		fieldIndex, found := fieldMap[fieldName]
		if !found {
			return types.NewErr("no such field: %s", fieldName)
		}

		refFieldDef := t.GetRawType().Field(fieldIndex)
		if !refFieldDef.IsExported() || !isSupportedType(refFieldDef.Type) {
			return types.NewErr("no such field: %s", fieldName)
		}
		refFieldVal, err := convertToNativeValue(val, refFieldDef.Type)
		if err != nil {
			return types.NewErr(err.Error())
		}
		refField := refVal.FieldByIndex(refFieldDef.Index)
		refField.Set(refFieldVal)
	}
	return tp.NativeToValue(refPtr.Interface())
}

// convertToNativeValue converts the CEL value to a value of the Go type.
// For a pointer type that the value does not convert to itself, it converts to the element type and takes its address.
func convertToNativeValue(val ref.Val, typ reflect.Type) (reflect.Value, error) {
	native, err := val.ConvertToNative(typ)
	if err == nil {
		refVal := reflect.ValueOf(native)
		if !refVal.IsValid() {
			return reflect.Zero(typ), nil
		}
		if refVal.Type().AssignableTo(typ) {
			return refVal, nil
		}
		err = fmt.Errorf("type conversion error from '%v' to '%v'", val.Type(), typ)
	}
	if typ.Kind() != reflect.Pointer {
		return reflect.Value{}, err
	}
	if val == types.NullValue {
		return reflect.Zero(typ), nil
	}
	elem, elemErr := convertToNativeValue(val, typ.Elem())
	if elemErr != nil {
		return reflect.Value{}, err
	}
	ptr := reflect.New(typ.Elem())
	ptr.Elem().Set(elem)
	return ptr, nil
}

// NativeToValue adapts native values to CEL values and will proxy to the composed type adapter
// for non-native types.
func (tp *nativeTypeProvider) NativeToValue(val any) ref.Val {
	if val == nil {
		return types.NullValue
	}
	if v, ok := val.(ref.Val); ok {
		return v
	}
	rawVal := reflect.ValueOf(val)

	out, ok := tp.toTargetValue(rawVal.Type(), rawVal)
	if ok {
		return out[0].Interface().(ref.Val)
	}

	// This isn't quite right if you're also supporting proto,
	// but maybe an acceptable limitation.
	switch rawVal.Kind() {
	case reflect.Array, reflect.Slice:
		switch val := val.(type) {
		case []byte:
			return tp.baseAdapter.NativeToValue(val)
		default:
			return newListObject(tp, val)
		}
	case reflect.Map:
		return newMapObject(tp, val)
	case reflect.Struct:
		switch val := val.(type) {
		case time.Time:
			return tp.baseAdapter.NativeToValue(val)
		default:
			return newStructObject(tp, tp.tagName, val, rawVal)
		}
	case reflect.Pointer:
		if rawVal.IsNil() {
			return types.NullValue
		}
		return tp.NativeToValue(rawVal.Elem().Interface())
	default:
		return tp.baseAdapter.NativeToValue(val)
	}
}
