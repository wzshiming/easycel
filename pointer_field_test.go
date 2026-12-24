package easycel_test

import (
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"

	"github.com/wzshiming/easycel"
)

type PointerFieldsInner struct {
	Name string `json:"name"`
}

type PointerFields struct {
	Str   *string             `json:"str"`
	Int   *int                `json:"int"`
	Small *int8               `json:"small"`
	Inner *PointerFieldsInner `json:"inner"`
	Deep  **string            `json:"deep"`
}

func TestPointerFieldIsSetInStructLiteral(t *testing.T) {
	registry := easycel.NewRegistry("test", easycel.WithTagName("json"))
	if err := registry.RegisterType(PointerFields{}); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterType(PointerFieldsInner{}); err != nil {
		t.Fatal(err)
	}
	env, err := easycel.NewEnvironment(cel.Lib(registry))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{
		`easycel_test.PointerFields{str: "s"}.str == "s"`,
		`easycel_test.PointerFields{int: 1}.int == 1`,
		`easycel_test.PointerFields{small: 1}.small == 1`,
		`easycel_test.PointerFields{inner: easycel_test.PointerFieldsInner{name: "n"}}.inner.name == "n"`,
		`easycel_test.PointerFields{deep: "d"}.deep == "d"`,
		`easycel_test.PointerFields{str: null}.str == null`,
		`!has(easycel_test.PointerFields{str: null}.str)`,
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
