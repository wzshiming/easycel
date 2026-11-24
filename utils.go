package easycel

import (
	"math"
	"reflect"

	"github.com/google/cel-go/cel"
)

// celTypeValue is the CEL type of a Go type, or nil if it is not supported.
type celTypeValue struct {
	typ *cel.Type
	// cyclic is set for a type that contains itself other than through a struct, such as type T []T.
	cyclic bool
}

var typeValueMap cache[reflect.Type, celTypeValue]

// independent is the outer depth of a CEL type that does not depend on a type that is still being converted.
const independent = math.MaxInt

// convertToCelType converts the Golang reflect.Type to CEL type, which is nil if the Go type is not supported.
func convertToCelType(refType reflect.Type) *cel.Type {
	typ, _ := convertToCelTypeVisiting(refType, nil, nil)
	return typ
}

// convertToCelTypeVisiting is convertToCelType with the registered conversions,
// and with the types that are being converted up the call stack and their depths.
//
// A type with a registered conversion has the CEL type of what the conversion gives, wherever it comes up.
// The cache is for the mapping without conversions, so it is not used with them.
//
// A type that contains itself other than through a struct, such as type T []T, is dyn where it comes up again inside itself.
// The CEL type of a type inside such a cycle then depends on the type the conversion started from,
// so it is returned with the depth of the outermost type it depends on, and is only cached when that is the type itself.
// The cached CEL type of such a type is the one it has when the conversion starts from it,
// so it is converted again where it comes up inside another type, which may be a type of the same cycle.
// The CEL type of each type thus does not depend on which types were converted before it.
func convertToCelTypeVisiting(refType reflect.Type, visiting map[reflect.Type]int, conversions map[reflect.Type]*convertType) (typ *cel.Type, outer int) {
	if conversion, ok := conversions[refType]; ok {
		// what a conversion gives is not converted again
		return convertToCelType(conversion.targetType), independent
	}

	cached := len(conversions) == 0
	depth := len(visiting)
	if value, ok := typeValueMap.load(refType); ok && cached && (!value.cyclic || depth == 0) {
		return value.typ, independent
	}

	outer = independent
	convert := func(refType reflect.Type) *cel.Type {
		typ, typOuter := convertToCelTypeVisiting(refType, visiting, conversions)
		outer = min(outer, typOuter)
		return typ
	}

	switch refType.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		if seen, ok := visiting[refType]; ok {
			return cel.DynType, seen
		}
		if visiting == nil {
			visiting = map[reflect.Type]int{}
		}
		visiting[refType] = depth
		defer delete(visiting, refType)
	}

	switch refType.Kind() {
	case reflect.Pointer:
		if ptrType := convert(refType.Elem()); ptrType != nil {
			typ = cel.NullableType(ptrType)
		}
	case reflect.Bool:
		typ = cel.BoolType
	case reflect.Float32, reflect.Float64:
		typ = cel.DoubleType
	case reflect.Int64:
		if refType == durationType {
			typ = cel.DurationType
		} else {
			typ = cel.IntType
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32:
		typ = cel.IntType
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		typ = cel.UintType
	case reflect.String:
		typ = cel.StringType
	case reflect.Slice:
		// only []byte itself is bytes: a named type such as net.IP is a list unless a conversion is registered for it
		if refType == bytesType {
			typ = cel.BytesType
		} else if elemType := convert(refType.Elem()); elemType != nil {
			typ = cel.ListType(elemType)
		}
	case reflect.Array:
		if elemType := convert(refType.Elem()); elemType != nil {
			typ = cel.ListType(elemType)
		}
	case reflect.Map:
		keyType := convert(refType.Key())
		elemType := convert(refType.Elem())
		if keyType != nil && elemType != nil {
			typ = cel.MapType(keyType, elemType)
		}
	case reflect.Struct:
		// rawTypeName gives time.Time, types.Timestamp and types.Duration the names of well-known types
		typ = cel.ObjectType(rawTypeName(refType), getTrait(refType))
	case reflect.Interface:
		typ = cel.DynType
	}
	if outer < depth {
		return typ, outer
	}
	if !cached {
		return typ, independent
	}
	return typeValueMap.store(refType, celTypeValue{typ: typ, cyclic: outer != independent}).typ, independent
}
