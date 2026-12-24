package easycel

import (
	"fmt"
	"reflect"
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
		tagName:      tagName,
		conversions:  make(map[reflect.Type]*convertType),
		nativeTypes:  make(map[string]Type),
		baseAdapter:  adapter,
		baseProvider: provider,
	}
}

var _ types.Provider = (*nativeTypeProvider)(nil)

type nativeTypeProvider struct {
	tagName      string
	conversions  map[reflect.Type]*convertType
	nativeTypes  map[string]Type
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
	return nil
}

// registerNativeType registers rawType and every struct type that is reachable
// through its fields. Nothing is registered if it returns an error.
func (tp *nativeTypeProvider) registerNativeType(tagName string, rawType reflect.Type) (Type, error) {
	if rawType.Kind() != reflect.Struct {
		return nil, fmt.Errorf("unsupported native type: %v", rawType)
	}

	// The types reachable from a registered type are registered too.
	typeName := rawTypeName(rawType)
	if t, ok := tp.nativeTypes[typeName]; ok && t.GetRawType() == rawType {
		return t, nil
	}

	structTypes, err := getStructTypes(rawType, tagName)
	if err != nil {
		return nil, err
	}
	for name, t := range structTypes {
		if registered, ok := tp.nativeTypes[name]; ok {
			if err := checkSameType(name, registered.GetRawType(), t.GetRawType()); err != nil {
				return nil, err
			}
		}
	}
	for name, t := range structTypes {
		tp.nativeTypes[name] = t
	}
	return structTypes[typeName], nil
}

var structTypesMap cache[structKey, map[string]Type]

// getStructTypes returns the struct type typ and every struct type that is
// reachable through its fields, by type name. The result is shared between
// registries and must not be modified.
func getStructTypes(typ reflect.Type, tagName string) (map[string]Type, error) {
	key := structKey{typ: typ, tagName: tagName}
	entries, ok := structTypesMap.load(key)
	if ok {
		return entries, nil
	}
	entries = map[string]Type{}
	if err := collectStructTypes(tagName, typ, entries); err != nil {
		return nil, err
	}
	return structTypesMap.store(key, entries), nil
}

// checkSameType returns an error if two different types have the same name. Type
// names hold only the last element of the package path, so that can happen.
func checkSameType(typeName string, a, b reflect.Type) error {
	if a == b {
		return nil
	}
	return fmt.Errorf("native type name %v is used by different types: %v and %v",
		typeName, qualifiedTypeName(a), qualifiedTypeName(b))
}

// collectStructTypes adds the struct type rawType, and the struct types that are
// reachable through its fields, to entries. Types already in entries are skipped,
// which also ends the recursion on types that refer to themselves.
func collectStructTypes(tagName string, rawType reflect.Type, entries map[string]Type) error {
	typeName := rawTypeName(rawType)
	if t, ok := entries[typeName]; ok {
		return checkSameType(typeName, t.GetRawType(), rawType)
	}

	t, err := newStructType(tagName, rawType)
	if err != nil {
		return err
	}
	entries[typeName] = t

	for _, i := range getStructFieldMap(rawType, tagName) {
		fieldType := rawType.Field(i).Type
		if !isSupportedType(fieldType) {
			continue
		}
		if err := collectNestedTypes(tagName, fieldType, entries); err != nil {
			return fmt.Errorf("field %v.%v: %w", typeName, rawType.Field(i).Name, err)
		}
	}
	return nil
}

// collectNestedTypes looks for struct types in the type of a field, through
// pointers, lists and maps.
func collectNestedTypes(tagName string, refType reflect.Type, entries map[string]Type) error {
	// These are CEL values already, not native structs.
	if refType == timestampType || refType.Implements(refValType) || reflect.PointerTo(refType).Implements(refValType) {
		return nil
	}

	switch refType.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return collectNestedTypes(tagName, refType.Elem(), entries)
	case reflect.Map:
		if err := collectNestedTypes(tagName, refType.Key(), entries); err != nil {
			return err
		}
		return collectNestedTypes(tagName, refType.Elem(), entries)
	case reflect.Struct:
		return collectStructTypes(tagName, refType, entries)
	}
	return nil
}

// qualifiedTypeName returns the type name with the full package path.
func qualifiedTypeName(refType reflect.Type) string {
	if refType.Name() == "" {
		return refType.String()
	}
	return refType.PkgPath() + "." + refType.Name()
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
	if t, found := tp.nativeTypes[typeName]; found {
		return t, true
	}
	return tp.baseProvider.FindIdent(typeName)
}

func (tp *nativeTypeProvider) findStructRawType(structType string) (reflect.Type, bool) {
	t, found := tp.nativeTypes[structType]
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

	_, found = tp.nativeTypes[structType]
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
	t, found := tp.nativeTypes[typeName]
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
