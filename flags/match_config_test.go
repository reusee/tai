package flags

import (
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
)

func TestMatchConfigRejectsInvalidPattern(t *testing.T) {
	tests := []struct {
		path   string
		source string
	}{
		{path: "match", source: `"["`},
		{path: "match_patterns", source: `["["]`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			value := cuecontext.New().CompileString(tt.source)
			if err := value.Err(); err != nil {
				t.Fatal(err)
			}
			if _, err := (Match{}).HandleConfig(tt.path, []*cue.Value{&value}); err == nil {
				t.Fatal("an invalid configured match regular expression must return an error")
			}
		})
	}
}
