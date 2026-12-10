# tai

## Install

```
go install github.com/reusee/tai/cmd/tai@latest
```

## Commands

| Command | Description |
|---------|-------------|
| `tai` | Default command. Inside a Go module it generates Go code; outside one it generates changes for arbitrary text files |
| `tai ai` | Interactive chat session with a persistent per-model user profile |
| `tai next` | Answer a task from the assembled context. Text output only; no file changes |
| `tai patch` | Apply the change blocks in `.AI` to the working tree, without calling a model |
| `tai ping` | Test whether a model is reachable and passes its protocol's capability test |
| `tai record` | List, show, and analyze recorded interaction sessions |

Subcommands and flags may appear in any order. Every argument is either a flag, a subcommand name, a fixed-prompt word, or the argument of `chat`.

## Examples

Chat with the model:

```
tai ai -model gemini-pro
```

Ask a question about a file:

```
tai next -model gemini-pro -file main.go chat "explain the nil pointer dereference in the init function"
```

Modify code with the default command:

```
tai -model gemini-pro -file internal/handler.go -file internal/handler_test.go \
    chat "add input validation to the CreateUser handler"
```

Interactive session with shell access:

```
tai ai -model gemini-pro -shell
```

Pipe input instead of quoting it:

```
git diff | tai next -stdin -model gemini-pro chat "review this patch"
```

Generate changes without applying them, review them, then apply:

```
tai -no-apply -model gemini-pro chat "add input validation to the CreateUser handler" > .AI
tai patch
```

Test a model:

```
tai ping -model gemini-pro
```

Record sessions, then review them:

```
tai -record -model gemini-pro chat "fix the failing test"
tai record
tai record -session 3
tai record -analyze -session 3
```

## Chat messages and fixed prompts

| Argument | Description |
|----------|-------------|
| `chat <text>` | Append one chat message. Quote the text; only one argument is consumed |
| `-stdin` | Append the content of standard input as a chat message. Nothing is read when standard input is a terminal |
| `clean` | Append the code cleanup prompt |
| `align` | Append the theory-versus-implementation alignment check prompt |
| `distill` | Append the theory distillation prompt |
| `fix` | Append the bug-finding and fixing prompt |

The fixed-prompt words take no argument and may be combined with `chat` in any order.

## Flags

### Model selection

| Flag | Description |
|------|-------------|
| `-model <name>` | Model used for generation |
| `-model-redirect <src>:<dst>` | Redirect a model name to another model name, overriding a `model_redirects` rule or a generator's `redirect` for the same source. The source need not be a configured generator. The argument splits at its last colon, so a source may carry one, as `ollama:<model>` does. Repeat the flag to add rules |
| `-fast-model <name>` | Model used for summarization and lightweight tasks |
| `-handoff-model <name>` | Model used for handoff. Falls back to the fast model, then the default model |
| `-decision-model <name>` | Model that judges the session task: whether it is a programming task and whether it is read-only |
| `-review-model <name>` | Model that a goal review loop runs on. Repeat the flag to list several; they run in rotation |
| `-effort <level>` | Reasoning effort level, for example `low`, `medium`, `high` |
| `-temperature <float>` | Generation temperature, for example `0.0` to `2.0` |
| `-max-init-tokens <n>` | Cap on the initial input token budget. A generator's own `max_init_tokens` takes precedence |
| `-confidential` | Accept only generators whose configuration sets `zero_data_retention: true` |
| `-azure-endpoint <url>`, `-azure-api-version <version>` | Azure OpenAI endpoint and API version |
| `-openrouter-endpoint <url>` | OpenRouter API endpoint |

A model name is one of: a generator name or alias from your configuration, a variant path such as `parent/child`, the built-in shortcut `flash` (alias `gemini-flash`) or `gemini` (aliases `pro`, `gemini-pro`), or the Ollama shorthand `ollama:<model>`.

### Output

| Flag | Description |
|------|-------------|
| `-thoughts` / `-no-thoughts` | Show or hide model reasoning thoughts |
| `-summarize-thoughts` / `-st` | Replace accumulated reasoning thoughts with periodic summaries |
| `-summary-language <lang>` | Language of summary block items, for example `zh` or `en` |
| `-thoughts-summarize-language <lang>` | Language of thought summaries |
| `-tui` | Force the terminal UI |
| `-cli` | Use the plain command-line output and disable the terminal UI |
| `-help`, `--help`, `-h` | Print the available flags |

### Behavior

| Flag | Description |
|------|-------------|
| `-apply` / `-no-apply` | Apply change blocks to the working tree during generation. On by default |
| `-shell` / `-no-shell` | Enable shell command execution. The flag grants every command; `allowed_shell_commands` applies only without it |
| `-no-memory` / `-no-mem` | Disable user profile memory persistence (`ai` command) |
| `-record` / `-no-record` | Record interaction sessions for later analysis |
| `-repl` | Start the Starlark debug REPL instead of a generation run (Go module default command) |

### Context

| Flag | Description |
|------|-------------|
| `-file <path-or-glob>` | Add a file to the context |
| `-match <regex>` / `-include` | Include files whose path matches the regular expression |
| `-ignore <pattern>` / `-skip` / `-exclude` | Exclude a file or pattern from the context |
| `-focus <text>` | Add a focus directive to the prompt |
| `-pdf` | Include PDF files in the context |

### Go projects

| Flag | Description |
|------|-------------|
| `-pkg <pattern>` / `-load` | Add a package loading pattern. The first explicit pattern replaces the default `./...`; later patterns accumulate |
| `-ctx <pattern>` / `-dep` | Add a package to the context. The default visibility rules decide how much of it appears |
| `-doc <package-path>` | Add the documentation of a package to the context |
| `-all-src` | Include the full source of focus packages, tests included, instead of documentation |
| `-no-tests` | Leave test files out of the context |
| `-load-dir <dir>` | Root directory for loading Go packages. Defaults to the working directory |
| `-show-token-counts` | Print the token count of each included file |

### record subcommand

| Flag | Description |
|------|-------------|
| `-session <id>` | Show one session's transcript. With `-analyze`, analyze that session instead |
| `-analyze` | Send the session transcript to the model and print an improvement analysis. Without `-session`, the most recent session is analyzed |
| `-limit <n>` | Number of sessions the plain listing prints. Defaults to 10; `0` or a negative value lists every session |

A session is recorded only when the recorded run enables recording with `-record`. The `record` subcommand reads the session database without it.

In a terminal, `tai record` and `tai record -session <id>` open the record browser instead of printing text. The browser lists every record, opens one to browse its session tree, and searches keywords with `/`. `tai record -analyze` keeps the generation UI, because the analysis streams model output.

### Logging and diagnostics

| Flag | Description |
|------|-------------|
| `-log-debug`, `-log-info`, `-log-warn`, `-log-error` | Set the log level. The default is `info` |
| `-proxy <url>` | Proxy for network requests, for example `socks5://127.0.0.1:1080` |
| `-debug-gotools` | Debug logging for the Go tools module |
| `-debug-anytexts` | Debug logging for the text-file module |
| `-debug-codes` | Debug logging for the pipeline module |
| `-debug-gemini`, `-debug-openai` | Debug logging for one provider |
| `-tap-openai` | Open a Starlark REPL tap for the OpenAI provider |

## Configuration

`tai` reads CUE configuration from `tai.cue` or `.tai.cue` in the working directory, at the root of the Go module, in the user config directory, and in `/etc`. Command-line flags override configuration values. For a single value the most local file wins; list values merge additively across files.

```cue
model: "gemini-pro"

generators: [
    {
        name:  "gemini"
        type:  "gemini"
        model: "models/gemini-pro-latest"
    },
    {
        name:  "deepseek"
        type:  "deepseek"
        model: "deepseek-chat"
    },
]
```

Each generator entry has a `name`, which is the value you pass to `-model`, a `type`, which selects the provider, and provider settings. Provider families: `gemini`, `openai`, `deepseek`, `huoshan`, `baidu`, `tencent`, `aliyun`, `zhipu`, `vercel`, `nvidia`, `azure`, `bedrock`, `openrouter`, `ollama`, `opencode-go`, `systemone`, `decisions`.

Fields of a generator entry:

| Field | Description |
|-------|-------------|
| `type` | Provider family |
| `model` | Provider model name |
| `base_url` | API endpoint |
| `api_key` | API key for this generator |
| `family` | Model family name without version information |
| `max_tokens` | Context window size |
| `max_generate_tokens` | Maximum number of generated tokens |
| `max_thinking_tokens` | Maximum number of reasoning tokens |
| `max_init_tokens` | Initial input token budget for this generator; overrides the global value |
| `temperature` | Output randomness |
| `reasoning_effort` | Reasoning effort level |
| `service_tier` | Provider service tier |
| `aliases` | Alternative names for the generator |
| `variants` | Nested entries that inherit this entry's fields and are selected by their own `name` |
| `redirect` | Continue resolution at another path. A relative path appends to the current path; a path starting with `/` resolves from the root |
| `random_redirect` | Like `redirect`, but picks one entry of the list at random; use it to balance load across endpoints |
| `provider` | Routing preferences forwarded to OpenRouter, such as `order`, `only`, `ignore`, and `max_price` |
| `disable_search` | Disable the provider's search capability |
| `disable_tools` | Disable tool declarations for this generator |
| `preserved_thinking` | Send reasoning thoughts back to the model in later requests |
| `zero_data_retention` | Declare that the provider retains no input or output data; required in confidential mode |
| `no_proxy` | Bypass the proxy for this generator |
| `is_azure`, `api_version` | Azure request formatting and API version |
| `is_open_router` | OpenRouter request formatting |
| `extra_arguments` | Provider-specific parameters |

A nested entry carries its own `name` and inherits every field it does not set, so a family shares the endpoint and key while each variant sets only its model:

```cue
generators: [
    {
        name:    "claude"
        type:    "openrouter"
        api_key: "..."
        variants: [
            {name: "sonnet", model: "anthropic/claude-sonnet-4"},
            {name: "opus",   model: "anthropic/claude-opus-4"},
        ]
    },
]
```

### Model redirects

The top-level `model_redirects` key holds the same rules as the `-model-redirect` flag, so one configuration serves every command:

```cue
model_redirects: {
    "main":     "/qwen/35b/or"
    "/qwen/or": "/qwen/35b/or"
}
```

Sources and targets are model paths, and a leading `/` is insignificant. A rule from a more local file wins over the same source in a more global one. A `-model-redirect` rule overrides a configured rule for the same source.
### API keys

API keys are configuration and environment only; they are not command-line flags.

| Configuration key | Environment variable |
|-------------------|----------------------|
| `google_api_key` | `GOOGLE_API_KEY` |
| `deepseek_api_key` | `DEEPSEEK_API_KEY` |
| `huoshan_api_key` | `HUOSHAN_API_KEY` |
| `baidu_api_key` | `BAIDU_API_KEY` |
| `tencent_api_key` | `TENCENT_API_KEY` |
| `aliyun_api_key` | `ALIYUN_API_KEY` |
| `zhipu_api_key` | `ZHIPU_API_KEY` |
| `vercel_api_key` | `VERCEL_API_KEY` |
| `nvidia_api_key` | `NVIDIA_API_KEY` |
| `azure_api_key` | `AZURE_API_KEY` |
| `aws_bedrock_api_key` | `AWS_BEDROCK_API_KEY` |
| `open_router_api_key`, `openrouter_api_key` | `OPEN_ROUTER_API_KEY`, `OPENROUTER_API_KEY` |
| `opencode_go_api_key` | `OPENCODE_GO_API_KEY` |

The `systemone` provider takes its key from the `TYPESAFE_API_KEY` environment variable.

### Common configuration keys

```cue
model: "gemini-pro"
max_init_tokens: 128000
temperature: 0.7
effort: "high"
apply: true
shell: false
thoughts: true
summarize_thoughts: false
summary_language: "zh"
log_level: "info"
no_memory: false
extra_system_prompt: "Answer in Chinese."
family_extra_system_prompt: {"gemini": "Answer concisely."}
ignore: ["vendor/", "*.pb.go"]
files: ["internal/handler.go"]
focus: ["error handling"]
match_patterns: ["internal/.*\\.go"]
record: true
confidential_mode: false
review_models: ["gemini-pro"]
proxy_addr: "socks5://127.0.0.1:1080"

go: {
    load_dir: "."
    load_patterns: ["./..."]
    context_patterns: ["github.com/reusee/tai/pipeline"]
    doc_patterns: ["github.com/reusee/dscope"]
    hidden: ["github.com/example/internal/..."]
    no_tests: false
    all_src: false
    show_token_counts: false
    envs: ["GOFLAGS=-mod=mod"]
    extra_system_prompt: "Prefer table-driven tests."
    family_extra_system_prompt: {"gemini": "Use table-driven tests."}
}
```

A model selection can be overridden for one command under `cmd_ai`, the configuration name of the `ai` command:

```cue
cmd_ai: {
    model: "gemini-pro"
    fast_model: "flash"
}
```

### Shell command allowlist

`allowed_shell_commands` names the shell commands the model may run. Listing commands enables shell execution by itself and restricts execution to the listed commands when `-shell` is absent, each matched as a whole. The `-shell` flag grants every command, so with the flag the list has no effect:

```cue
allowed_shell_commands: ["git status", "go test ./...", "ls -la"]
```

An empty list leaves the `-shell` flag in charge.

### Terminal UI colors

Colors accept a W3C color name such as `red` or a hex value such as `#ff0000`. An empty background paints no background; an empty foreground keeps the built-in default.

```cue
tui: {
    tab_unfocused_bg: "#1a1a1a"
    tab_focused_bg: "#333333"
    label_fg: "white"
    focus_label_fg: "#00ff00"
    unseen_dot_color: "#d23b3b"
    input_focused_fg: "white"
    input_unfocused_fg: "gray"
    tree_colors: [
        {type: "event::usage", color: "blue"},
        {type: "error", color: "red"},
        {author: "user", color: "yellow"},
    ]
}
```

A `tree_colors` rule colors the Tree tab's node lines. Every non-empty field of a rule must match the node: `author` matches the node's author, and `type` matches the node's full structured type such as `event::usage` or its name segment such as `usage`. Rules are tried in order, and no match keeps the default foreground.

## Terminal UI

When stdout is a terminal, every generation command runs in a terminal UI. The Tree tab shows the session tree, the Output tab shows model output, the Logs tab shows log records, and the Plan tab appears while the current loop carries a plan.

| Key | Action |
|-----|--------|
| `1`, `2`, `3`, `4` | Toggle the tab at that position in the layout |
| `Tab` | Focus the next expanded tab |
| `s` | Switch between side-by-side and stacked layout |
| `v` | Cycle the Tree tab's projection |
| `c` | Collapse the focused tab's nodes, or the Output tab's sections |
| `[`, `]` | Jump to the previous or next output section |
| `↑`, `↓`, `PageUp`, `PageDown`, `Home`, `End` | Scroll the focused tab |
| `Enter` | Toggle the last expandable tree node |
| `m` | Turn mouse reporting on or off |
| `?` | Show or hide the key help |
| `q`, `Ctrl-C` | Quit; press a second time to confirm |

In `ai` and `next`, the bottom row of the Output tab is the chat input. Click the row to focus the input, type, and press `Enter` to submit while the model waits. `Esc` or `Ctrl-C` releases the keyboard without closing the session, and a click on the submit glyph at the input's right end sends the typed line.

The record browser uses a single tab and the same scroll, `v`, `c`, `?`, and `q` keys. `Enter` opens the selected record. `/` opens a keyword bar, whose `Enter` runs the search; `Esc` closes the bar or steps back one view level, and `r` reloads the record list.

When stdout is redirected to another program or a file, for example `tai next | tee .AI`, the default is plain command-line output, because the UI would write to the terminal and a piped consumer would receive nothing. Use `-tui` to force the terminal UI and `-cli` to force plain output.
