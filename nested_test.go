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

func TestRegisterTypeNameConflict(t *testing.T) {
	// Both types are named template.Template.
	type conflict struct {
		Before nestedMeta
		Text   texttemplate.Template
		HTML   *htmltemplate.Template
	}
	registry := easycel.NewRegistry("test")
	err := registry.RegisterType(conflict{})
	if err == nil {
		t.Fatal("want an error for two types with the same name")
	}
	for _, want := range []string{"text/template.Template", "html/template.Template"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	for _, typ := range []reflect.Type{reflect.TypeOf(conflict{}), reflect.TypeOf(nestedMeta{})} {
		if _, ok := registry.FindStructType(typ.String()); ok {
			t.Errorf("%v is registered after an error", typ)
		}
	}

	// The types also conflict if they are registered separately.
	registry = easycel.NewRegistry("test")
	if err := registry.RegisterType(texttemplate.Template{}); err != nil {
		t.Fatal(err)
	}
	type html struct {
		Before nestedMeta
		HTML   *htmltemplate.Template
	}
	if err := registry.RegisterType(html{}); err == nil {
		t.Fatal("want an error for a type with the name of a registered type")
	}
	if _, ok := registry.FindStructType(reflect.TypeOf(html{}).String()); ok {
		t.Error("the type is registered after an error")
	}

	// A field that CEL can't see does not count.
	type hidden struct {
		Text texttemplate.Template
		HTML *htmltemplate.Template `easycel:"-"`
	}
	registry = easycel.NewRegistry("test")
	if err := registry.RegisterType(hidden{}); err != nil {
		t.Fatal(err)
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
