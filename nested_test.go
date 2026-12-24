package easycel_test

import (
	htmltemplate "html/template"
	"reflect"
	"strings"
	"testing"
	texttemplate "text/template"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/wzshiming/easycel"
)

type nestedCondition struct {
	Type   string    `json:"type"`
	Status string    `json:"status"`
	Time   time.Time `json:"time"`
}

type nestedMeta struct {
	Name string `json:"name"`
}

type nestedWrapped struct {
	Value string
}

type nestedStatus struct {
	Conditions []nestedCondition           `json:"conditions"`
	Array      [1]nestedCondition          `json:"array"`
	Map        map[string]*nestedCondition `json:"map"`
	Pointer    *nestedCondition            `json:"pointer"`
	Lists      [][]nestedCondition         `json:"lists"`
	Inline     struct {
		Name string `json:"name"`
	} `json:"inline"`
	Wrapped nestedWrapped `json:"wrapped"`
}

type nestedObject struct {
	Meta     nestedMeta      `json:"metadata"`
	Status   nestedStatus    `json:"status"`
	Children []*nestedObject `json:"children"`
}

func newNestedObject() nestedObject {
	ready := nestedCondition{Type: "Ready", Status: "True", Time: time.Unix(1, 0)}
	obj := nestedObject{
		Meta: nestedMeta{Name: "parent"},
		Status: nestedStatus{
			Conditions: []nestedCondition{{Type: "Other"}, ready},
			Array:      [1]nestedCondition{ready},
			Map:        map[string]*nestedCondition{"ready": &ready},
			Pointer:    &ready,
			Lists:      [][]nestedCondition{{ready}},
			Wrapped:    nestedWrapped{Value: "wrapped"},
		},
		Children: []*nestedObject{{Meta: nestedMeta{Name: "child"}}},
	}
	obj.Status.Inline.Name = "inline"
	return obj
}

func TestRegisterNestedTypes(t *testing.T) {
	convert := func(w nestedWrapped) types.String { return types.String(w.Value) }
	registrations := map[string]func(*easycel.Registry) []error{
		"conversion last": func(r *easycel.Registry) []error {
			return []error{r.RegisterType(nestedObject{}), r.RegisterConversion(convert)}
		},
		"conversion first": func(r *easycel.Registry) []error {
			return []error{r.RegisterConversion(convert), r.RegisterType(nestedObject{})}
		},
		"types registered again": func(r *easycel.Registry) []error {
			return []error{
				r.RegisterType(nestedCondition{}),
				r.RegisterType(nestedObject{}),
				r.RegisterType(nestedObject{}),
				r.RegisterType(nestedMeta{}),
				r.RegisterConversion(convert),
			}
		},
	}
	srcs := []string{
		`self.metadata.name == "parent"`,
		`self.status.conditions.exists(c, c.type == "Ready" && c.status == "True")`,
		`!self.status.conditions.exists(c, c.type == "Missing")`,
		`self.status.conditions[1].time == timestamp("1970-01-01T00:00:01Z")`,
		`self.status.array[0].type == "Ready"`,
		`self.status.map["ready"].type == "Ready"`,
		`self.status.pointer.type == "Ready"`,
		`self.status.lists[0][0].type == "Ready"`,
		`self.status.inline.name == "inline"`,
		`self.status.wrapped == "wrapped"`,
		`self.children[0].metadata.name == "child"`,
		`easycel_test.nestedCondition{type: "Ready"}.type == "Ready"`,
	}
	for name, register := range registrations {
		t.Run(name, func(t *testing.T) {
			registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
			for _, err := range append(register(registry), registry.RegisterVariable("self", nestedObject{})) {
				if err != nil {
					t.Fatal(err)
				}
			}
			env, err := easycel.NewEnvironment(cel.Lib(registry))
			if err != nil {
				t.Fatal(err)
			}
			for _, src := range srcs {
				program, err := env.Program(src)
				if err != nil {
					t.Errorf("%s: %v", src, err)
					continue
				}
				got, _, err := program.Eval(map[string]any{"self": newNestedObject()})
				if err != nil {
					t.Errorf("%s: %v", src, err)
					continue
				}
				if got != types.True {
					t.Errorf("%s: got %v, want true", src, got)
				}
			}
		})
	}
}

// The name of a type holds the name of its package, not the path, so two types
// can have the same name: text/template and html/template both have a
// template.Template.
func TestRegisterTypeNameConflict(t *testing.T) {
	registry := easycel.NewRegistry("test")
	if err := registry.RegisterType(texttemplate.Template{}); err != nil {
		t.Fatal(err)
	}
	err := registry.RegisterType(htmltemplate.Template{})
	if err == nil {
		t.Fatal("want an error for two types with the same name")
	}
	for _, want := range []string{"text/template.Template", "html/template.Template"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	if err := registry.RegisterType(texttemplate.Template{}); err != nil {
		t.Errorf("registering the first type again: %v", err)
	}
}

// The struct types of fields never fail a registration. A name that different
// nested types have is given to none of them, in any order.
func TestRegisterNestedTypeNameConflict(t *testing.T) {
	type text struct {
		Before nestedMeta
		Text   texttemplate.Template
	}
	type html struct {
		HTML *htmltemplate.Template
	}
	type both struct {
		Text texttemplate.Template
		HTML *htmltemplate.Template
	}
	// CEL can't see the field HTML, which does not count.
	type hidden struct {
		Text texttemplate.Template
		HTML *htmltemplate.Template `easycel:"-"`
	}
	tests := []struct {
		name         string
		types        []any
		wantTemplate bool
	}{
		{name: "one type", types: []any{both{}}},
		{name: "two types", types: []any{text{}, html{}}},
		{name: "two types in the other order", types: []any{html{}, text{}}},
		{name: "hidden field", types: []any{hidden{}}, wantTemplate: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := easycel.NewRegistry("test")
			for _, typ := range tt.types {
				if err := registry.RegisterType(typ); err != nil {
					t.Fatal(err)
				}
				if _, ok := registry.FindStructType(reflect.TypeOf(typ).String()); !ok {
					t.Errorf("%T is not registered", typ)
				}
			}
			if _, ok := registry.FindStructType("template.Template"); ok != tt.wantTemplate {
				t.Errorf("template.Template is registered: %v, want %v", ok, tt.wantTemplate)
			}
			// Both templates have a field of this type.
			if _, ok := registry.FindStructType("parse.Tree"); !ok {
				t.Error("parse.Tree is not registered")
			}
		})
	}
}

// RegisterType gives the name to its type. A nested type with the same name is
// not mistaken for it: its fields can't be selected.
func TestRegisterTypeKeepsName(t *testing.T) {
	type text struct {
		Text texttemplate.Template
	}
	type html struct {
		Name string
		HTML *htmltemplate.Template
	}
	orders := map[string][]any{
		"registered first": {texttemplate.Template{}, text{}, html{}},
		"registered last":  {html{}, text{}, texttemplate.Template{}},
	}
	for name, typs := range orders {
		t.Run(name, func(t *testing.T) {
			registry := easycel.NewRegistry("test")
			for _, typ := range typs {
				if err := registry.RegisterType(typ); err != nil {
					t.Fatal(err)
				}
			}
			for name, val := range map[string]any{"text": text{}, "html": html{}} {
				if err := registry.RegisterVariable(name, val); err != nil {
					t.Fatal(err)
				}
			}
			env, err := easycel.NewEnvironment(cel.Lib(registry))
			if err != nil {
				t.Fatal(err)
			}
			vars := map[string]any{"text": text{}, "html": html{Name: "x"}}
			for _, src := range []string{
				`text.Text.Tree == null`,
				`html.Name == "x"`,
				`html.HTML == null`,
				`!has(html.HTML)`,
			} {
				program, err := env.Program(src)
				if err != nil {
					t.Errorf("%s: %v", src, err)
					continue
				}
				got, _, err := program.Eval(vars)
				if err != nil {
					t.Errorf("%s: %v", src, err)
					continue
				}
				if got != types.True {
					t.Errorf("%s: got %v, want true", src, got)
				}
			}

			_, err = env.Program(`html.HTML.Tree == null`)
			if err == nil {
				t.Fatal("want an error for a field of the type that has the name of a registered type")
			}
			if !strings.Contains(err.Error(), "html/template.Template") {
				t.Errorf("error %q does not name html/template.Template", err)
			}
		})
	}
}

type nestedTree []nestedTree

type nestedTreeMap map[string]nestedTreeMap

type nestedTreePointer []*nestedTreePointer

type nestedRecursive struct {
	Name    string            `json:"name"`
	Tree    nestedTree        `json:"tree"`
	Map     nestedTreeMap     `json:"map"`
	Pointer nestedTreePointer `json:"pointer"`
	Meta    nestedMeta        `json:"metadata"`
}

// CEL has no type for a list or map type that holds itself. A struct with such
// a field can be registered, the field is not visible.
func TestRegisterRecursiveTypes(t *testing.T) {
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	for _, err := range []error{
		registry.RegisterType(nestedRecursive{}),
		registry.RegisterVariable("self", nestedRecursive{}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}

	src := `self.name == "parent" && self.metadata.name == "meta"`
	program, err := env.Program(src)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := program.Eval(map[string]any{
		"self": nestedRecursive{Name: "parent", Tree: nestedTree{{}}, Meta: nestedMeta{Name: "meta"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != types.True {
		t.Errorf("%s: got %v, want true", src, got)
	}

	for _, field := range []string{"tree", "map", "pointer"} {
		src := "size(self." + field + ") == 0"
		if _, err := env.Program(src); err == nil {
			t.Errorf("%s: want an error for a field of a type that holds itself", src)
		}
	}
}

type nestedServer struct {
	Port int `json:"port"`
}

type nestedConfig struct {
	Server  nestedServer   `json:"nestedServer"`
	Servers []nestedServer `json:"servers"`
}

// The struct type of a field must not hide the field. CEL looks for a type with
// the name easycel_test.nestedServer before it reads the field nestedServer of
// the variable easycel_test.
func TestNestedTypeDoesNotHideField(t *testing.T) {
	config := nestedConfig{Server: nestedServer{Port: 80}, Servers: []nestedServer{{Port: 81}}}
	tests := []struct {
		variable string
		srcs     []string
	}{
		{
			variable: "easycel_test",
			srcs: []string{
				`port(easycel_test.nestedServer) == 80`,
				`easycel_test.nestedServer == easycel_test.servers[0] == false`,
				`port(easycel_test.servers[0]) == 81`,
			},
		},
		{
			// No variable has the name of the type, which can be used.
			variable: "self",
			srcs: []string{
				`port(self.nestedServer) == 80`,
				`self.nestedServer.port == 80`,
				`self.servers[0].port == 81`,
				`port(easycel_test.nestedServer{port: 82}) == 82`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.variable, func(t *testing.T) {
			registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
			for _, err := range []error{
				registry.RegisterType(nestedConfig{}),
				registry.RegisterVariable(tt.variable, nestedConfig{}),
				registry.RegisterFunction("port", func(s nestedServer) int { return s.Port }),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			env, err := easycel.NewEnvironment(cel.Lib(registry))
			if err != nil {
				t.Fatal(err)
			}
			for _, src := range tt.srcs {
				program, err := env.Program(src)
				if err != nil {
					t.Errorf("%s: %v", src, err)
					continue
				}
				got, _, err := program.Eval(map[string]any{tt.variable: config})
				if err != nil {
					t.Errorf("%s: %v", src, err)
					continue
				}
				if got != types.True {
					t.Errorf("%s: got %v, want true", src, got)
				}
			}
		})
	}
}

type nestedOpaqueInner struct {
	Value string
}

// Both templates are named template.Template.
type nestedOpaque struct {
	Inner nestedOpaqueInner
	Text  texttemplate.Template
	HTML  *htmltemplate.Template
}

type nestedHasOpaque struct {
	Name    string                    `json:"name"`
	Opaque  nestedOpaque              `json:"opaque"`
	Opaques map[string][]nestedOpaque `json:"opaques"`
}

// CEL gets the result of a conversion and never reads the fields of the type,
// so their types are not registered.
func TestRegisterNestedTypesWithConversion(t *testing.T) {
	convert := func(o nestedOpaque) types.String { return types.String(o.Inner.Value) }
	registrations := map[string]func(*easycel.Registry) []error{
		"conversion last": func(r *easycel.Registry) []error {
			return []error{r.RegisterType(nestedHasOpaque{}), r.RegisterConversion(convert)}
		},
		"conversion first": func(r *easycel.Registry) []error {
			return []error{r.RegisterConversion(convert), r.RegisterType(nestedHasOpaque{})}
		},
	}
	for name, register := range registrations {
		t.Run(name, func(t *testing.T) {
			registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
			for _, err := range append(register(registry), registry.RegisterVariable("self", nestedHasOpaque{})) {
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, typeName := range []string{"easycel_test.nestedOpaque", "easycel_test.nestedOpaqueInner", "parse.Tree"} {
				if _, ok := registry.FindStructType(typeName); ok {
					t.Errorf("%s is registered", typeName)
				}
			}

			env, err := easycel.NewEnvironment(cel.Lib(registry))
			if err != nil {
				t.Fatal(err)
			}
			src := `self.name == "parent" && self.opaque == "inner" && size(self.opaques["a"]) == 1`
			program, err := env.Program(src)
			if err != nil {
				t.Fatal(err)
			}
			opaque := nestedOpaque{Inner: nestedOpaqueInner{Value: "inner"}}
			got, _, err := program.Eval(map[string]any{
				"self": nestedHasOpaque{Name: "parent", Opaque: opaque, Opaques: map[string][]nestedOpaque{"a": {opaque}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got != types.True {
				t.Errorf("%s: got %v, want true", src, got)
			}
		})
	}
}

// The types found for a struct are shared between registries, a registry must
// not see what is registered in another one.
func TestRegisterNestedTypesSeparateRegistries(t *testing.T) {
	first := easycel.NewRegistry("first")
	second := easycel.NewRegistry("second")
	for _, err := range []error{
		first.RegisterType(nestedStatus{}),
		first.RegisterType(nestedMeta{}),
		second.RegisterType(nestedStatus{}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := second.FindStructType("easycel_test.nestedCondition"); !ok {
		t.Error("nestedCondition is not registered in the second registry")
	}
	if _, ok := second.FindStructType("easycel_test.nestedMeta"); ok {
		t.Error("nestedMeta is registered in the second registry")
	}
}

func BenchmarkRegisterType(b *testing.B) {
	b.Run("new registry", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
			if err := registry.RegisterType(nestedObject{}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("same registry", func(b *testing.B) {
		b.ReportAllocs()
		registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
		for i := 0; i < b.N; i++ {
			if err := registry.RegisterType(nestedObject{}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
