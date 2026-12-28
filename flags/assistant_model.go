package flags

import (
	"fmt"

	"cuelang.org/go/cue"
	"github.com/reusee/tai/apps"
	"github.com/reusee/tai/configs"
)

var _ configs.Config = AssistantModel("")
var _ configs.DynamicPathsConfig = AssistantModel("")
var _ Flag = AssistantModel("")

// AssistantModel is the model that answers assistant block requests. The
// value is selected by the -assistant-model flag or the assistant_model
// config path. An empty value leaves the assistant block kind out of the
// session entirely: no prompt section teaches the kind and no processor
// handles it. See pipeline.TheoryOfAssistantBlocks.
type AssistantModel string

func (Module) AssistantModel() (ret AssistantModel) {
	return
}

func (m AssistantModel) Keys() map[string]string {
	return map[string]string{
		"-assistant-model": "Set the model that answers assistant block requests; empty disables the assistant block kind",
	}
}

func (m AssistantModel) Handle(key string, args []string) (newDef any, remainArgs []string, err error) {
	if len(args) == 0 {
		return nil, nil, fmt.Errorf("expecting string argument, got empty")
	}
	ret := AssistantModel(args[0])
	return &ret, args[1:], nil
}

func (m AssistantModel) ConfigPaths() []string {
	return nil
}

func (m AssistantModel) ConfigPathsFunc() any {
	return func(
		appName apps.Name,
	) []string {
		if appName != "" {
			return []string{
				"assistant_model_name",
				"assistant_model",
				string(appName) + ".assistant_model_name",
				string(appName) + ".assistant_model",
			}
		}
		return []string{
			"assistant_model_name",
			"assistant_model",
		}
	}
}

func (m AssistantModel) HandleConfig(path string, values []*cue.Value) (any, error) {
	// Values arrive in loader root order, most local root first, so the
	// first non-empty value wins: a project-level config overrides
	// personal and system defaults, and an explicitly empty string counts
	// as unset. The value is a single string, never a list.
	for _, v := range values {
		if v.Kind() != cue.StringKind {
			return nil, fmt.Errorf("assistant model config %q: expecting string, got %v", path, v.Kind())
		}
		var s string
		if err := v.Decode(&s); err != nil {
			return nil, err
		}
		if s != "" {
			ret := AssistantModel(s)
			return &ret, nil
		}
	}
	return nil, nil
}
