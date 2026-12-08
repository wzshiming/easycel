package easycel_test

import (
	"net"
	"reflect"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"

	"github.com/wzshiming/easycel"
)

type MappingFields struct {
	Any   any            `json:"any"`
	Dict  map[string]any `json:"dict"`
	Items []any          `json:"items"`
	Ptr   *any           `json:"ptr"`
	Func  *func()        `json:"func"`
}

func TestMappingInterfaceFieldsAreDyn(t *testing.T) {
	v := MappingFields{Any: "x", Dict: map[string]any{"k": 1}, Items: []any{"a"}}
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	if err := registry.RegisterType(v); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterVariable("v", v); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{`v.any == "x"`, `v.dict.k == 1`, `v.items[0] == "a"`} {
		program, err := env.Program(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, _, err := program.Eval(map[string]any{"v": v})
		if err != nil || got != types.True {
			t.Errorf("%s = %v, %v, want true", src, got, err)
		}
	}
}

func TestMappingFindStructFieldTypeHasType(t *testing.T) {
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	if err := registry.RegisterType(MappingFields{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"any", "dict", "items", "ptr"} {
		if field, found := registry.FindStructFieldType("easycel_test.MappingFields", name); !found || field.Type == nil {
			t.Errorf("FindStructFieldType(%q) = %v, %v, want a field with a type", name, field, found)
		}
	}
	if field, found := registry.FindStructFieldType("easycel_test.MappingFields", "func"); found {
		t.Errorf("FindStructFieldType(%q) = %v, want no field", "func", field)
	}
}

func TestMappingNewValueSetsPointerField(t *testing.T) {
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	if err := registry.RegisterType(MappingFields{}); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{
		`easycel_test.MappingFields{ptr: "s"}.ptr == "s"`,
		`easycel_test.MappingFields{ptr: null}.ptr == null`,
		`easycel_test.MappingFields{any: 1}.any == 1`,
	} {
		program, err := env.Program(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, _, err := program.Eval(map[string]any{})
		if err != nil || got != types.True {
			t.Errorf("%s = %v, %v, want true", src, got, err)
		}
	}
}

type MappingConverted struct {
	C *complex128 `json:"c"`
}

func TestMappingConvertedFieldOfUnsupportedType(t *testing.T) {
	c := complex(1, 2)
	v := MappingConverted{C: &c}
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	if err := registry.RegisterConversion(func(c *complex128) types.Double { return types.Double(real(*c)) }); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterType(v); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterVariable("v", v); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	program, err := env.Program(`v.c == 1.0`)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := program.Eval(map[string]any{"v": v})
	if err != nil || got != types.True {
		t.Errorf("v.c == 1.0 = %v, %v, want true", got, err)
	}
}

type MappingBytes []byte

type MappingAddr struct {
	Raw   []byte       `json:"raw"`
	Named MappingBytes `json:"named"`
	IP    net.IP       `json:"ip"`
}

// only []byte itself is bytes: a value of a named byte slice type is a list of its declared type
func TestMappingNamedByteSliceIsList(t *testing.T) {
	v := MappingAddr{Raw: []byte("ab"), Named: MappingBytes("ab"), IP: net.IP{1, 2}}
	vars := map[string]any{"v": v, "m": map[string]any{"ip": v.IP}}
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	if err := registry.RegisterType(v); err != nil {
		t.Fatal(err)
	}
	for name, val := range vars {
		if err := registry.RegisterVariable(name, val); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.RegisterFunction("f", func(b MappingBytes) MappingBytes { return b }); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{
		`v.raw == b"ab"`,
		`v.named == [97u, 98u]`,
		`v.named[0] == 97u`,
		`f(v.named) == [97u, 98u]`,
		`v.ip[0] == 1u`,
		`2u in v.ip`,
		`m.ip[0] == 1u`,
		`m.ip == [1u, 2u]`,
	} {
		program, err := env.Program(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, _, err := program.Eval(vars)
		if err != nil || got != types.True {
			t.Errorf("%s = %v, %v, want true", src, got, err)
		}
	}
}

type MappingAddrs struct {
	IP  net.IP   `json:"ip"`
	IPs []net.IP `json:"ips"`
	Ptr *net.IP  `json:"ptr"`
}

// a conversion says how a named byte slice type is handled instead,
// wherever the type comes up: in a field, a variable, a parameter or a result, also inside another type
func TestMappingConversionIsFollowedEverywhere(t *testing.T) {
	ip := net.IP{1, 2, 3, 4}
	vars := map[string]any{
		"v":   MappingAddrs{IP: ip, IPs: []net.IP{ip}, Ptr: &ip},
		"ip":  ip,
		"ips": []net.IP{ip},
		"m":   map[string]net.IP{"a": ip},
		"d":   map[string]any{"ip": ip},
	}
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	// the conversion is registered last: the types of what is registered before follow it as well
	if err := registry.RegisterType(MappingAddrs{}); err != nil {
		t.Fatal(err)
	}
	for name, val := range vars {
		if err := registry.RegisterVariable(name, val); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.RegisterFunction("local", func() net.IP { return net.IP{127, 0, 0, 1} }); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterFunction("locals", func() []net.IP { return []net.IP{{127, 0, 0, 1}} }); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterConversion(func(ip net.IP) types.String { return types.String(ip.String()) }); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{
		`v.ip == "1.2.3.4"`,
		`v.ips[0] == "1.2.3.4"`,
		`v.ptr == "1.2.3.4"`,
		`ip == "1.2.3.4"`,
		`ip.startsWith("1.2.")`,
		`ips[0] == "1.2.3.4"`,
		`m.a == "1.2.3.4"`,
		`d.ip == "1.2.3.4"`,
		`local() == "127.0.0.1"`,
		`local().endsWith(".1")`,
		`locals()[0] == "127.0.0.1"`,
	} {
		program, err := env.Program(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, _, err := program.Eval(vars)
		if err != nil || got != types.True {
			t.Errorf("%s = %v, %v, want true", src, got, err)
		}
	}
}

// MappingIPVal is what a conversion gives for a net.IP, and converts back to it.
type MappingIPVal struct {
	types.String
	ip net.IP
}

func (v MappingIPVal) Type() ref.Type {
	return cel.ObjectType("easycel_test.MappingIPVal")
}

func (v MappingIPVal) ConvertToNative(typeDesc reflect.Type) (any, error) {
	if typeDesc == reflect.TypeOf(v.ip) {
		return v.ip, nil
	}
	return v.String.ConvertToNative(typeDesc)
}

// a parameter of a type with a conversion takes what the conversion gives,
// and the function is called with what that converts back to
func TestMappingConversionIsFollowedByParameter(t *testing.T) {
	vars := map[string]any{"ip": net.IP{127, 0, 0, 1}}
	registry := easycel.NewRegistry("test")
	if err := registry.RegisterVariable("ip", vars["ip"]); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterFunction("isLoopback", func(ip net.IP) bool { return ip.IsLoopback() }); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterConversion(func(ip net.IP) MappingIPVal {
		return MappingIPVal{String: types.String(ip.String()), ip: ip}
	}); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	program, err := env.Program(`isLoopback(ip)`)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := program.Eval(vars)
	if err != nil || got != types.True {
		t.Errorf("isLoopback(ip) = %v, %v, want true", got, err)
	}
}

func TestMappingConversionToUnsupportedType(t *testing.T) {
	registry := easycel.NewRegistry("test")
	if err := registry.RegisterConversion(func(ip net.IP) mappingFuncVal { return nil }); err == nil {
		t.Error("RegisterConversion accepted a conversion to a type that has no CEL type")
	}
}

// mappingFuncVal is a ref.Val of a kind that has no CEL type.
type mappingFuncVal func()

func (mappingFuncVal) ConvertToNative(reflect.Type) (any, error) { return nil, nil }
func (mappingFuncVal) ConvertToType(ref.Type) ref.Val            { return nil }
func (mappingFuncVal) Equal(ref.Val) ref.Val                     { return nil }
func (mappingFuncVal) Type() ref.Type                            { return nil }
func (mappingFuncVal) Value() any                                { return nil }

func TestMappingSliceOfNamedByteValueIsList(t *testing.T) {
	type Byte byte
	registry := easycel.NewRegistry("test")
	if err := registry.RegisterFunction("f", func() []Byte { return []Byte{1, 2} }); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	program, err := env.Program(`f() == [1u, 2u]`)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := program.Eval(map[string]any{})
	if err != nil || got != types.True {
		t.Errorf(`f() == [1u, 2u] = %v, %v, want true`, got, err)
	}
}

type MappingTree map[string]MappingTree

func TestMappingSelfReferentialTypeIsUsable(t *testing.T) {
	tree := MappingTree{"a": {"b": {}}}
	registry := easycel.NewRegistry("test")
	if err := registry.RegisterVariable("tree", tree); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterFunction("depth", func(tree MappingTree) int {
		depth := 0
		for len(tree) != 0 {
			depth++
			for _, tree = range tree {
			}
		}
		return depth
	}); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{`"b" in tree.a`, `size(tree.a.b) == 0`, `depth(tree) == 2`, `depth(tree.a) == 1`} {
		program, err := env.Program(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, _, err := program.Eval(map[string]any{"tree": tree})
		if err != nil || got != types.True {
			t.Errorf("%s = %v, %v, want true", src, got, err)
		}
	}
}
