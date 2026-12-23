package generators

import (
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/reusee/dscope"
	"github.com/reusee/tai/flags"
)

func TestModelRedirectsHandle(t *testing.T) {
	newDef, remain, err := ModelRedirects(nil).Handle("-model-redirect", []string{"main:/qwen/35b/or", "chat", "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if len(remain) != 2 || remain[0] != "chat" {
		t.Fatalf("unexpected remaining args: %v", remain)
	}
	redirects := *(newDef.(*ModelRedirects))
	if redirects["main"] != "qwen/35b/or" {
		t.Fatalf("unexpected redirect table: %v", redirects)
	}

	newDef, _, err = redirects.Handle("-model-redirect", []string{"/qwen/or:/qwen/35b/or"})
	if err != nil {
		t.Fatal(err)
	}
	redirects = *(newDef.(*ModelRedirects))
	if len(redirects) != 2 {
		t.Fatalf("repeated flag did not accumulate: %v", redirects)
	}
	if redirects["qwen/or"] != "qwen/35b/or" {
		t.Fatalf("leading slash not normalized: %v", redirects)
	}

	newDef, _, err = redirects.Handle("-model-redirect", []string{"ollama:llama3:/qwen/or"})
	if err != nil {
		t.Fatal(err)
	}
	redirects = *(newDef.(*ModelRedirects))
	if redirects["ollama:llama3"] != "qwen/or" {
		t.Fatalf("colon inside the source name not preserved: %v", redirects)
	}

	for _, arg := range []string{"main", "", ":/target", "main:"} {
		if _, _, err := ModelRedirects(nil).Handle("-model-redirect", []string{arg}); err == nil {
			t.Errorf("expected an error for %q", arg)
		}
	}
	if _, _, err := ModelRedirects(nil).Handle("-model-redirect", nil); err == nil {
		t.Error("expected an error for a missing argument")
	}
}

func TestResolveSpecModelRedirect(t *testing.T) {
	roots := []Spec{
		{
			Name:     "main",
			Type:     "gemini",
			Aliases:  []string{"default"},
			Redirect: "/old",
		},
		{
			Name:  "old",
			Type:  "openai",
			Model: "old-model",
		},
		{
			Name: "qwen",
			Type: "openai",
			Variants: []Spec{
				{Name: "or", Model: "qwen-or"},
			},
		},
	}

	t.Run("overrides configured redirect", func(t *testing.T) {
		s, err := resolveSpec("main", roots, ModelRedirects{"main": "qwen/or"})
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "qwen/or" || s.Model != "qwen-or" {
			t.Fatalf("unexpected spec: %+v", s)
		}
	})

	t.Run("path source overrides a variant", func(t *testing.T) {
		s, err := resolveSpec("/qwen/or", roots, ModelRedirects{"qwen/or": "old"})
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "old" || s.Model != "old-model" {
			t.Fatalf("unexpected spec: %+v", s)
		}
	})

	t.Run("alias target is redirected too", func(t *testing.T) {
		s, err := resolveSpec("default", roots, ModelRedirects{"main": "qwen/or"})
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "qwen/or" || s.Model != "qwen-or" {
			t.Fatalf("alias target skipped the redirect: %+v", s)
		}
	})

	t.Run("chain", func(t *testing.T) {
		s, err := resolveSpec("main", roots, ModelRedirects{
			"main":   "middle",
			"middle": "old",
		})
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "old" || s.Model != "old-model" {
			t.Fatalf("unexpected spec: %+v", s)
		}
	})

	t.Run("cycle", func(t *testing.T) {
		_, err := resolveSpec("main", roots, ModelRedirects{
			"main":   "middle",
			"middle": "main",
		})
		if err == nil {
			t.Fatal("expected a cycle error")
		}
		if !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("unrelated rule leaves resolution unchanged", func(t *testing.T) {
		s, err := resolveSpec("qwen/or", roots, ModelRedirects{"main": "old"})
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "qwen/or" || s.Model != "qwen-or" {
			t.Fatalf("unexpected spec: %+v", s)
		}
	})

	t.Run("no redirects", func(t *testing.T) {
		s, err := resolveSpec("main", roots)
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "old" || s.Model != "old-model" {
			t.Fatalf("unexpected spec: %+v", s)
		}
	})
}

func TestFollowModelRedirects(t *testing.T) {
	redirects := ModelRedirects{
		"main": "qwen/or",
	}
	name, steps, err := followModelRedirects("main", "/main", redirects)
	if err != nil {
		t.Fatal(err)
	}
	if name != "qwen/or" {
		t.Fatalf("unexpected name: %q", name)
	}
	if len(steps) != 1 {
		t.Fatalf("unexpected process: %v", steps)
	}

	if name, steps, err := followModelRedirects("x", "x", redirects); err != nil || name != "x" || len(steps) != 0 {
		t.Fatalf("unrelated name changed: %q %v %v", name, steps, err)
	}

	if _, _, err := followModelRedirects("main", "main", ModelRedirects{"main": "b", "b": "main"}); err == nil {
		t.Fatal("expected a cycle error")
	}
}

func TestFollowModelRedirectsNormalizesTargets(t *testing.T) {
	if _, _, err := followModelRedirects("main", "main", ModelRedirects{"main": "/main"}); err == nil {
		t.Fatal("expected a cycle after normalizing the redirect target")
	}
	name, _, err := followModelRedirects("x", "/x", ModelRedirects{"x": "/y"})
	if err != nil || name != "y" {
		t.Fatalf("followModelRedirects() = %q, %v; want %q", name, err, "y")
	}
}

func TestModelRedirectFlagRegistered(t *testing.T) {
	// The module provider registers the flag type for flags.Parse without
	// building the whole generator module graph. dscope accepts a function
	// or a pointer definition, so the map value itself is not a definition.
	scope, err := flags.Parse(dscope.New(Module{}.ModelRedirects), []string{
		"-model-redirect", "main:/qwen/35b/or",
		"-model-redirect", "/qwen/or:/qwen/35b/or",
	})
	if err != nil {
		t.Fatal(err)
	}
	redirects := scope.Get[ModelRedirects]()
	if got := redirects["main"]; got != "qwen/35b/or" {
		t.Fatalf("unexpected redirect for main: %q", got)
	}
	if got := redirects["qwen/or"]; got != "qwen/35b/or" {
		t.Fatalf("unexpected redirect for qwen/or: %q", got)
	}
	if len(redirects) != 2 {
		t.Fatalf("unexpected redirect count: %d, map: %v", len(redirects), redirects)
	}
}

func TestModelRedirectsConfig(t *testing.T) {
	configValue := func(cueSource string) *cue.Value {
		v := cuecontext.New().CompileString(cueSource)
		structValue := v.LookupPath(cue.ParsePath("model_redirects"))
		return &structValue
	}

	// Rules from several config files accumulate, and a leading slash is
	// insignificant on either side of a rule.
	def, err := ModelRedirects(nil).HandleConfig("model_redirects", []*cue.Value{
		configValue(`model_redirects: {"/qwen/or": "/qwen/35b/or"}`),
		configValue(`model_redirects: {"main": "/qwen/or"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	redirects := *(def.(*ModelRedirects))
	if redirects["main"] != "qwen/or" {
		t.Fatalf("unexpected rule for main: %v", redirects)
	}
	if redirects["qwen/or"] != "qwen/35b/or" {
		t.Fatalf("unexpected rule for qwen/or: %v", redirects)
	}

	// A more local file wins over a more global one for the same source.
	def, err = ModelRedirects(nil).HandleConfig("model_redirects", []*cue.Value{
		configValue(`model_redirects: {"main": "/qwen/or"}`),
		configValue(`model_redirects: {"main": "/qwen/35b/or"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	redirects = *(def.(*ModelRedirects))
	if redirects["main"] != "qwen/or" {
		t.Fatalf("the more local rule did not win: %v", redirects)
	}

	// The flag overrides a configured rule for the same source, because
	// flags.Parse runs after configs.Load and Handle starts from the
	// configured table.
	configured := ModelRedirects{"main": "qwen/or", "qwen/or": "qwen/35b/or"}
	def, _, err = configured.Handle("-model-redirect", []string{"main:gemini"})
	if err != nil {
		t.Fatal(err)
	}
	redirects = *(def.(*ModelRedirects))
	if redirects["main"] != "gemini" {
		t.Fatalf("the flag did not override the configured rule: %v", redirects)
	}
	if redirects["qwen/or"] != "qwen/35b/or" {
		t.Fatalf("an unrelated configured rule was lost: %v", redirects)
	}

	// An empty side is a configuration fault.
	if _, err := ModelRedirects(nil).HandleConfig("model_redirects", []*cue.Value{
		configValue(`model_redirects: {"main": "/"}`),
	}); err == nil {
		t.Error("expected an error for an empty target")
	}
}
