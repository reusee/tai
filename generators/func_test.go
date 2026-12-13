package generators

import (
	"fmt"
	"strings"
	"testing"
)

var FuncNow = &Function{
	Decl: FuncDecl{
		Name:        "now",
		Description: "get current time",
		Params: Vars{
			{
				Name:        "timezone",
				Type:        TypeString,
				Description: "timezone",
			},
		},
	},
}

func TestMakeFunc(t *testing.T) {
	// simple function
	add := func(a, b int) int { return a + b }
	f, err := MakeFunc("add", add)
	if err != nil {
		t.Fatal(err)
	}
	if f.Decl.Name != "add" {
		t.Fatalf("got %v", f.Decl.Name)
	}
	if len(f.Decl.Params) != 2 {
		t.Fatalf("expected 2 params, got %d", len(f.Decl.Params))
	}
	if f.Decl.Params[0].Name != "arg0" || f.Decl.Params[0].Type != TypeInteger {
		t.Errorf("param0: %+v", f.Decl.Params[0])
	}
	// call
	res, err := f.Func(map[string]any{"arg0": 1, "arg1": 2})
	if err != nil {
		t.Fatal(err)
	}
	if res["result0"] != 3 {
		t.Errorf("unexpected result: %v", res)
	}

	// function with error return
	div := func(a, b int) (int, error) {
		if b == 0 {
			return 0, fmt.Errorf("division by zero")
		}
		return a / b, nil
	}
	f, err = MakeFunc("div", div)
	if err != nil {
		t.Fatal(err)
	}
	// call success
	res, err = f.Func(map[string]any{"arg0": 6, "arg1": 2})
	if err != nil {
		t.Fatal(err)
	}
	if res["result0"] != 3 {
		t.Errorf("unexpected result: %v", res)
	}
	// call error
	_, err = f.Func(map[string]any{"arg0": 1, "arg1": 0})
	if err == nil || err.Error() != "division by zero" {
		t.Errorf("expected division error, got %v", err)
	}

	// function with struct
	type point struct{ X, Y int }
	dist := func(p point) int { return p.X*p.X + p.Y*p.Y }
	f, err = MakeFunc("dist", dist)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Decl.Params) != 1 {
		t.Fatal("expected 1 param")
	}
	param := f.Decl.Params[0]
	if param.Type != TypeObject {
		t.Errorf("expected TypeObject, got %v", param.Type)
	}
	if len(param.Properties) != 2 {
		t.Errorf("expected 2 properties, got %d", len(param.Properties))
	}
	res, err = f.Func(map[string]any{"arg0": map[string]any{"X": 3, "Y": 4}})
	if err != nil {
		t.Fatal(err)
	}
	if res["result0"] != 25 {
		t.Errorf("unexpected result: %v", res)
	}

	// function with pointer
	inc := func(x *int) *int {
		if x == nil {
			y := 1
			return &y
		}
		y := *x + 1
		return &y
	}
	f, err = MakeFunc("inc", inc)
	if err != nil {
		t.Fatal(err)
	}
	res, err = f.Func(map[string]any{"arg0": 5})
	if err != nil {
		t.Fatal(err)
	}
	if ptr, ok := res["result0"].(*int); !ok || *ptr != 6 {
		t.Errorf("unexpected result: %v", res)
	}

	// missing required arg
	f, err = MakeFunc("add", add)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Func(map[string]any{"arg0": 1})
	if err == nil || !strings.Contains(err.Error(), "missing argument") {
		t.Errorf("expected missing argument error, got %v", err)
	}
}

func TestMakeFuncJSONTags(t *testing.T) {
	type params struct {
		DisplayName string `json:"display_name,omitempty"`
		Internal    string `json:"-"`
	}
	f, err := MakeFunc("display", func(p params) string { return p.DisplayName })
	if err != nil {
		t.Fatal(err)
	}
	properties := f.Decl.Params[0].Properties
	if len(properties) != 1 || properties[0].Name != "display_name" {
		t.Fatalf("declared properties do not follow JSON tags: %+v", properties)
	}
	result, err := f.Func(map[string]any{
		"arg0": map[string]any{"display_name": "visible"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result["result0"] != "visible" {
		t.Fatalf("got %v, want result0=visible", result)
	}
}

func TestMakeFuncOptionalAndVariadicCalls(t *testing.T) {
	t.Run("omitted pointer argument", func(t *testing.T) {
		f, err := MakeFunc("isNil", func(v *int) bool { return v == nil })
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.Func(map[string]any{})
		if err != nil {
			t.Fatalf("omitted optional pointer argument failed: %v", err)
		}
		if got["result0"] != true {
			t.Fatalf("got %v, want a nil pointer argument", got)
		}
	})

	t.Run("variadic argument", func(t *testing.T) {
		f, err := MakeFunc("sum", func(values ...int) int {
			total := 0
			for _, value := range values {
				total += value
			}
			return total
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("variadic call panicked: %v", recovered)
			}
		}()
		got, err := f.Func(map[string]any{"arg0": []int{1, 2, 3}})
		if err != nil {
			t.Fatal(err)
		}
		if got["result0"] != 6 {
			t.Fatalf("got %v, want result0=6", got)
		}
	})

	t.Run("omitted variadic argument", func(t *testing.T) {
		f, err := MakeFunc("sum", func(values ...int) int {
			total := 0
			for _, value := range values {
				total += value
			}
			return total
		})
		if err != nil {
			t.Fatal(err)
		}
		if !f.Decl.Params[0].Optional {
			t.Fatal("a variadic parameter must be optional in the function declaration")
		}
		got, err := f.Func(map[string]any{})
		if err != nil {
			t.Fatalf("omitted variadic argument failed: %v", err)
		}
		if got["result0"] != 0 {
			t.Fatalf("got %v, want result0=0", got)
		}
	})
}

func TestMakeFuncPassesNilPointer(t *testing.T) {
	f, err := MakeFunc("is_nil", func(p *int) bool { return p == nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.Func(map[string]any{"arg0": nil})
	if err != nil {
		t.Fatal(err)
	}
	if result["result0"] != true {
		t.Fatalf("nil argument produced %#v; want a nil pointer", result["result0"])
	}
}

func TestMakeFuncRejectsNilFunction(t *testing.T) {
	var typedNil func()
	for _, fn := range []any{nil, typedNil} {
		if _, err := MakeFunc("invalid", fn); err == nil {
			t.Errorf("MakeFunc(%T) returned no error", fn)
		}
	}
}
