package flags

import (
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/reusee/dscope"
)

func TestAssistantModel(t *testing.T) {
	t.Run("Flag", func(t *testing.T) {
		scope := dscope.New(Module{})
		result, err := Parse(scope, []string{"-assistant-model", "gemini-flash"})
		if err != nil {
			t.Fatal(err)
		}
		model := result.Get[AssistantModel]()
		if string(model) != "gemini-flash" {
			t.Fatalf("expected gemini-flash, got %v", model)
		}
	})

	t.Run("FlagOverwritesPrevious", func(t *testing.T) {
		scope := dscope.New(Module{})
		result, err := Parse(scope, []string{"-assistant-model", "gemini-flash", "-assistant-model", "deepseek-chat"})
		if err != nil {
			t.Fatal(err)
		}
		model := result.Get[AssistantModel]()
		if string(model) != "deepseek-chat" {
			t.Fatalf("expected deepseek-chat (last flag wins), got %v", model)
		}
	})

	t.Run("FlagNoArg", func(t *testing.T) {
		scope := dscope.New(Module{})
		if _, err := Parse(scope, []string{"-assistant-model"}); err == nil {
			t.Fatal("expected error for assistant-model with no argument")
		}
	})

	t.Run("Keys", func(t *testing.T) {
		if _, ok := AssistantModel("").Keys()["-assistant-model"]; !ok {
			t.Fatal("-assistant-model flag not registered in Keys()")
		}
	})

	t.Run("Config", func(t *testing.T) {
		ctx := cuecontext.New()

		t.Run("FirstValueWins", func(t *testing.T) {
			v1 := ctx.CompileString(`"project-model"`)
			v2 := ctx.CompileString(`"global-model"`)
			m := AssistantModel("")
			def, err := m.HandleConfig("assistant_model", []*cue.Value{&v1, &v2})
			if err != nil {
				t.Fatal(err)
			}
			ret, ok := def.(*AssistantModel)
			if !ok {
				t.Fatalf("expected *AssistantModel, got %T", def)
			}
			if string(*ret) != "project-model" {
				t.Fatalf("expected project-model (first value wins), got %v", *ret)
			}
		})

		t.Run("EmptyFirstFallsThroughToLaterRoot", func(t *testing.T) {
			v1 := ctx.CompileString(`""`)
			v2 := ctx.CompileString(`"global-model"`)
			m := AssistantModel("")
			def, err := m.HandleConfig("assistant_model", []*cue.Value{&v1, &v2})
			if err != nil {
				t.Fatal(err)
			}
			ret, ok := def.(*AssistantModel)
			if !ok {
				t.Fatalf("expected *AssistantModel, got %T", def)
			}
			if string(*ret) != "global-model" {
				t.Fatalf("expected global-model (empty first value falls through), got %v", *ret)
			}
		})

		t.Run("ListReturnsError", func(t *testing.T) {
			v := ctx.CompileString(`["gemini-flash", "deepseek-chat"]`)
			m := AssistantModel("")
			_, err := m.HandleConfig("assistant_model", []*cue.Value{&v})
			if err == nil {
				t.Fatal("expected error for list value")
			}
		})

		t.Run("EmptyStringReturnsNil", func(t *testing.T) {
			v := ctx.CompileString(`""`)
			m := AssistantModel("")
			def, err := m.HandleConfig("assistant_model", []*cue.Value{&v})
			if err != nil {
				t.Fatal(err)
			}
			if def != nil {
				t.Fatalf("expected nil for empty string, got %v", def)
			}
		})
	})
}
