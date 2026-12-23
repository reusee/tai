package blocks

import (
	"fmt"
	"slices"
	"strings"

	"cuelang.org/go/cue"

	"github.com/reusee/tai/configs"
)

// TheoryOfShellAllowlist documents the shell command allowlist: its
// permission semantics, its exact matching rule, and its normalization.
const TheoryOfShellAllowlist = `
The shell allowlist lets the user decide which commands the model may
run when the -shell flag is absent. It never narrows the flag: the flag
is a grant of every command, so a session started with it runs any
command the structural validator accepts, whatever the list says. The
list is the permission grant of a session without the flag: shell block
processing is enabled by the list alone, and exactly the listed commands
run. An empty list leaves the shell flag in charge, so an unconfigured
session is unchanged.

An entry matches a command when the two are equal after trimming
surrounding whitespace. Exact matching keeps the list safe to reason
about: a rule language — prefix, glob, argument constraints — matches
commands the user did not intend.

Within a session without the flag, the list narrows what may run and
never widens it: the structural validator still runs on every listed
command. Entries are trimmed, deduplicated, and sorted for both matching
and prompt rendering, so equal configurations produce byte-identical
prompts and the LLM prefix cache survives.
`

var _ configs.Config = AllowedShellCommands(nil)

// AllowedShellCommands lists the shell commands the model may execute
// without the -shell flag, read from the allowed_shell_commands config
// path. A configured list is the user's own decision to let the model run
// the listed commands, so it enables shell block processing by itself
// when the flag is absent; the flag grants every command and the list
// does not narrow it; an empty list leaves the flag in charge. See
// TheoryOfShellAllowlist.
type AllowedShellCommands []string

func (a AllowedShellCommands) ConfigPaths() []string {
	return []string{"allowed_shell_commands"}
}

func (a AllowedShellCommands) HandleConfig(path string, values []*cue.Value) (any, error) {
	ret, err := configs.AppendStringsConfig(a, values)
	if err != nil {
		return nil, err
	}
	v := AllowedShellCommands(ret)
	return &v, nil
}

// cleaned returns the normalized list: entries trimmed, empty entries
// dropped, duplicates removed, and the result sorted. Both matching and
// prompt rendering consume the normalized form, so equal configurations
// behave and render identically. See TheoryOfShellAllowlist.
func (a AllowedShellCommands) cleaned() []string {
	seen := make(map[string]bool, len(a))
	var ret []string
	for _, cmd := range a {
		cmd = strings.TrimSpace(cmd)
		if cmd == "" || seen[cmd] {
			continue
		}
		seen[cmd] = true
		ret = append(ret, cmd)
	}
	slices.Sort(ret)
	return ret
}

// Configured reports whether the list carries at least one usable entry.
func (a AllowedShellCommands) Configured() bool {
	return len(a.cleaned()) > 0
}

// Allows reports whether a command may run: an unconfigured list allows
// every command, and a configured list allows exactly the listed commands.
func (a AllowedShellCommands) Allows(cmd string) bool {
	cleaned := a.cleaned()
	if len(cleaned) == 0 {
		return true
	}
	return slices.Contains(cleaned, strings.TrimSpace(cmd))
}

// ShellEnabled reports whether shell block processing is enabled: the
// shell flag turns it on, and a configured allowlist turns it on by
// itself, because the user who lists commands has already decided to let
// the model run them.
func (a AllowedShellCommands) ShellEnabled(shell bool) bool {
	return shell || a.Configured()
}

// Effective returns the allowlist that governs a session with the given
// shell flag. The flag grants every command, so a session with it carries
// no allowlist and the list never narrows the flag's behavior; without the
// flag the configured list is the only permission grant and is returned
// unchanged, so its commands still run. See TheoryOfShellAllowlist.
func (a AllowedShellCommands) Effective(shell bool) AllowedShellCommands {
	if shell {
		return nil
	}
	return a
}

// rejectionText renders the user content returned when the allowlist
// rejects a command: the command, the reason, and every command that may
// run, so the model corrects itself without a discovery round. It ends
// with a blank line so consecutive output units stay paragraph-separated;
// see generators.TheoryOfContentUnitSeparation.
func (a AllowedShellCommands) rejectionText(cmd string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb,
		"Shell command rejected: %s\n\nError: the command is not in the configured command allowlist. Allowed commands:\n",
		cmd,
	)
	for _, allowed := range a.cleaned() {
		sb.WriteString("  - ")
		sb.WriteString(allowed)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")
	return sb.String()
}

// AllowedShellCommands provides the default: no allowlist, so the shell
// flag alone decides and any command passing the structural filter runs.
// configs.Load forks the configured value over it. See
// TheoryOfShellAllowlist.
func (Module) AllowedShellCommands() AllowedShellCommands {
	return nil
}

const shellPromptHead = `
Shell Block Kind:

Use the "shell" kind to execute shell commands and receive the output as part of the next generation round. Use shell blocks to run tests, run builds, check the build status, and verify changes autonomously.

**Rules:**
- Use shell blocks to run tests, run builds, check the build status, or verify changes.
- Do NOT use shell blocks to read files or source code: an ingest block reads a file, and a dedicated source kind, when the session provides one, reads a symbol declaration. A reader such as cat, head, tail, sed, awk, or grep prints raw text and spends a round on work those kinds do better, and file discovery belongs to the ingest glob tag rather than to find or ls.
- The command is executed with ` + "`" + `sh -c` + "`" + ` in the project root directory.
- Both stdout and stderr are captured and returned as user content in the next round.
- The command runs to completion: no duration limit is enforced, so a long command such as a full test suite is fine.
- The optional op parameter selects how the command relates to the round, and the optional task parameter names a background task:
    - op=run (the default; a shell block without an op runs this way): the command executes and its output returns in the next round.
    - op=background: the command starts in the background, and the block returns its task number immediately. Start several long independent commands this way — a full build, a test suite, a vet run — so they run concurrently while you keep working; starting a task costs no round.
    - op=output&task=N: waits for task N and returns its status and output.
    - op=kill&task=N: terminates task N.
- Do NOT collect a task (op=output) in the same round that started it: the collection waits for the task to finish, which serializes the round that op=background exists to avoid. Collect tasks in a later round, after doing independent work.
- Collect or kill every background task you started before the session ends (op=output or op=kill): after the run no round remains in which to read its output.
- Shell output is NOT available in the current response: it is returned as user content only at the start of the NEXT round, after ALL shell blocks in the response have been executed. A background task's output arrives only when a later output block collects it, never in the round that started it.
- You MAY emit multiple shell blocks in one response, but only when their commands are independent of one another: no shell block can use the output of another shell block from the same response.
- Do NOT emit change blocks or ingest blocks whose content depends on the shell output: the results have not arrived yet, so emitting them before the results arrive creates pointless loops.
- After the last shell block's closing line, emit the summary block IMMEDIATELY, then end the response and wait for the results.
- Never end a response on a shell block, and never stop at its closing line: stopping there omits the mandatory summary block, the response is treated as incomplete, and it is discarded and retried — its blocks are discarded, so the commands are never executed unless re-emitted.
- When the results arrive as user content in the next round (formatted as "Shell command: <command>" followed by the output), read them before emitting anything else. If another command is needed, emit a new shell block in that round and wait for its results in the following round.
`

const shellStructuralRules = `  - A command must be valid sh syntax; a command that fails to parse is rejected.
  - A command line contains only simple commands joined by |, |&, && or ||. Every other shell construct is rejected: compound commands (if, while, until, for, select, case), subshells, blocks, function definitions, arithmetic commands, test clauses, the time and let clauses, declaration builtins (declare, local, export, readonly, typeset, nameref), and the coproc clause.
  - Output redirection is rejected in every form: >, >>, <>, >&, >|, >>|, &>, &>>, &>|, &>>|. A file-descriptor merge such as 2>&1 is an output redirection and is rejected too, so do not silence or merge stderr. Input redirection (<, <<, <<-, <<<, <&) is allowed, and a > inside quotes is a literal. Write files with change blocks instead.
  - A command must not be empty; a bare variable assignment without a command is rejected. An assignment may only prefix a command.
  - Deleting the filesystem root, a top-level system directory (e.g. /usr, /etc, /home), the whole current directory, or the home directory is rejected, e.g. rm -rf /, rm -rf /*, rm -rf *, rm -rf ~, rm -rf $HOME. Repeated glob stars are rejected too: a trailing /** has the same whole-directory effect as /*, as in rm -rf /usr/** or rm -rf $HOME/**. Delete named files or directories instead.
  - Background execution (&), coprocesses, and disown are rejected: their output cannot be captured. Use op=background instead; it captures the output and returns a task number.
  - Nested commands are checked by the same rules: command substitution, process substitution, heredoc bodies, arithmetic expansion, parameter expansion, and brace expansion are all inspected, so a blocked command hidden inside one of them is still rejected.
`

const shellAnyProgramPolicy = "**Security policy**: Any program may run, but a command that breaks the structural rules below is rejected before execution, with an error that names the broken rule:\n" + shellStructuralRules

const shellPromptTail = `- If a command is rejected, the error message will be returned as user content. Adjust the command and try again.
- Shell output triggers a new generation round so the model can act on the results.
`

// ShellBlockPrompt returns the shell block system prompt for the given
// allowlist: an unconfigured list yields the default prompt, and a
// configured list yields the allowlist policy, which names every command
// the model may run and keeps the structural rules. A session started
// with the -shell flag passes an empty list here, because the flag grants
// every command and the list must not narrow it. The prompt teaches the
// policy the executor enforces, so the model neither discovers the list
// by rejection rounds nor emits blocked commands from habit. See
// TheoryOfShellAllowlist.
func ShellBlockPrompt(allowed AllowedShellCommands) string {
	if !allowed.Configured() {
		return ShellBlockSystemPrompt
	}
	return shellPromptHead + shellAllowedPolicy(allowed) + shellPromptTail
}

// shellAllowedPolicy renders the security-policy section of a session
// with a configured allowlist: the listed commands, and the structural
// rules that still apply to every one of them.
func shellAllowedPolicy(allowed AllowedShellCommands) string {
	var sb strings.Builder
	sb.WriteString("**Security policy**: The user configured a command allowlist. Only these commands may run, each of them matched as a whole:\n")
	for _, cmd := range allowed.cleaned() {
		sb.WriteString("  - ")
		sb.WriteString(cmd)
		sb.WriteString("\n")
	}
	sb.WriteString("Every other command is rejected before execution. The structural rules still apply to every listed command:\n")
	sb.WriteString(shellStructuralRules)
	return sb.String()
}
