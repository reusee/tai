package generators

import (
	"fmt"
	"maps"
	"strings"

	"cuelang.org/go/cue"
	"github.com/reusee/tai/configs"
)

const TheoryOfModelRedirect = `
A model redirect maps one model name to another at resolution time. The map is
a lookup consulted at every resolution step — on the requested name, on an
alias target, and on a configured redirect target — and before the built-in
shortcuts, so the source need not exist as a configured generator and the
command line overrides a configuration file's redirect for the same path.
Repeated rules accumulate, so one invocation redirects several names. The
argument splits at its last colon, so a source may carry one, as the ollama
shorthand does, while a target cannot. A target is otherwise a model name in
its own right: a spec path — a leading "/" is insignificant — or a built-in
shortcut. Rules chain, and a chain that revisits a name is a cycle reported as
a model resolution error.

The rules come from two sources that fill one table: the model_redirects config
path, which persists a rule for every command, and the -model-redirect flag,
which sets a rule for one invocation. Both normalize a path the same way, and a
flag rule replaces a config rule for the same source, because configs.Load runs
before flags.Parse. Config files accumulate: a source configured in two files
keeps the rule of the more local file. See TheoryOfConfigFlagParity and
configs.TheoryOfConfigPathPrecedence.
`

// ModelRedirects maps a model name to the name resolution continues at.
// Configuration files fill it from the model_redirects path, and the
// -model-redirect flag adds to it; an empty map leaves resolution unchanged.
// See TheoryOfModelRedirect.
type ModelRedirects map[string]string

func (m ModelRedirects) Keys() map[string]string {
	return map[string]string{
		"-model-redirect": "Redirect a model name to another model name, overriding the configured redirect. Format: SRC:DST. Repeat the flag to add more rules",
	}
}

func (m ModelRedirects) Handle(key string, args []string) (newDef any, remainArgs []string, err error) {
	if len(args) == 0 {
		return nil, nil, fmt.Errorf("expecting a SRC:DST argument, got empty")
	}
	arg := args[0]
	// The split takes the last colon, so a source name may itself carry
	// one, as the ollama shorthand does.
	i := strings.LastIndex(arg, ":")
	if i < 0 {
		return nil, nil, fmt.Errorf("bad model redirect %q: expecting SRC:DST", arg)
	}
	src := normalizeModelPath(arg[:i])
	dst := normalizeModelPath(arg[i+1:])
	if src == "" {
		return nil, nil, fmt.Errorf("bad model redirect %q: empty source name", arg)
	}
	if dst == "" {
		return nil, nil, fmt.Errorf("bad model redirect %q: empty target name", arg)
	}
	ret := maps.Clone(m)
	if ret == nil {
		ret = make(ModelRedirects)
	}
	ret[src] = dst
	return &ret, args[1:], nil
}

var _ configs.Config = ModelRedirects(nil)

func (m ModelRedirects) ConfigPaths() []string {
	return []string{"model_redirects"}
}

func normalizeModelPath(path string) string {
	return strings.TrimPrefix(strings.TrimSpace(path), "/")
}

func (m ModelRedirects) HandleConfig(path string, values []*cue.Value) (any, error) {
	ret := maps.Clone(m)
	if ret == nil {
		ret = make(ModelRedirects)
	}
	// Values arrive in loader root order, most local root first, so a rule
	// in a more local file wins over the same source in a more global one.
	// See configs.TheoryOfConfigPathPrecedence.
	for _, v := range values {
		iter, err := v.Fields()
		if err != nil {
			return nil, err
		}
		for iter.Next() {
			src := normalizeModelPath(iter.Selector().Unquoted())
			var dst string
			if err := iter.Value().Decode(&dst); err != nil {
				return nil, err
			}
			dst = normalizeModelPath(dst)
			if src == "" || dst == "" {
				return nil, fmt.Errorf("model redirects config %q: source and target must be non-empty", path)
			}
			if _, exists := ret[src]; exists {
				continue
			}
			ret[src] = dst
		}
	}
	return &ret, nil
}

// followModelRedirects applies the redirect rules to one name until no rule
// matches. requested names the model in a reported error; name is the current
// name. Names and targets are normalized so raw maps have the same behavior
// as maps built by the flag and config handlers. The returned process records
// every step taken.
func followModelRedirects(requested, name string, redirects ModelRedirects) (string, []string, error) {
	name = normalizeModelPath(name)
	if len(redirects) == 0 {
		return name, nil, nil
	}
	var process []string
	visited := make(map[string]bool)
	for {
		target, ok := redirects[name]
		if !ok {
			return name, process, nil
		}
		if visited[name] {
			return "", process, &ModelResolutionError{
				Model:   requested,
				Reason:  fmt.Sprintf("model redirect cycle detected: %q was already redirected", name),
				Process: process,
			}
		}
		visited[name] = true
		target = normalizeModelPath(target)
		process = append(process, fmt.Sprintf("model redirect: %q -> %q", name, target))
		name = target
	}
}

// ModelRedirects provides the empty redirect table, so the command-line
// parser finds the flag type in the scope.
func (Module) ModelRedirects() ModelRedirects {
	return nil
}
