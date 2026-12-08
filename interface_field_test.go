package easycel_test

import (
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"

	"github.com/wzshiming/easycel"
)

type InterfaceFields struct {
	Any   any            `json:"any"`
	Dict  map[string]any `json:"dict"`
	Items []any          `json:"items"`
	Ptr   *any           `json:"ptr"`
	Err   error          `json:"err"`
}

func TestInterfaceFieldsAreDyn(t *testing.T) {
	ptr := any("p")
	v := InterfaceFields{Any: "x", Dict: map[string]any{"k": 1}, Items: []any{"a"}, Ptr: &ptr}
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
	for _, src := range []string{
		`v.any == "x"`,
		`v.dict.k == 1`,
		`v.items[0] == "a"`,
		`v.ptr == "p"`,
		`v.err == null`,
		`easycel_test.InterfaceFields{any: 1}.any == 1`,
	} {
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
