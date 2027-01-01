package pipeline

import (
	"context"
	"os"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/changes"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/flags"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/gotools"
	"github.com/reusee/tai/nets"
	"github.com/reusee/tai/pathutil"
	"github.com/reusee/tai/pipeline/codetypes"
	"github.com/reusee/tai/records"
	"github.com/reusee/tai/selfprompts"
)

const TheoryOfCodesComponents = `
CodesComponents is a distinct named type embedding components.ComponentSet so that
dscope resolves it independently from other modules' ComponentSet providers (e.g.,
the ai command's AIComponents).

The pipeline reuses components.CommonComponents for the shell and continue
component kinds: it prepends its codes-specific components (change, go-test,
go-src, ingest, query-record, assistant, response) and appends the common shell and
continue components, the self-prompt kind component, the disabled-blocks
notice (conditional), summary, read-only files (prompt-only), skeleton files
(prompt-only), hidden packages (prompt-only, conditional), and extra system
prompt (prompt-only), with the prompt-only self-prompt content component last.

The unified block format prompt (blocks.BlockFormatSystemPrompt) is included
as the first prompt-only component: every block-using component set must carry
it, and the kind prompts describe only their kind-specific semantics without
restating the heredoc format. See blocks.TheoryOfBlockFormatGeneral.

The session tree is taught by a prompt-only component placed right after
the block-format one (SessionTreeSystemPrompt); the fixed model-node
placement of every block node, the required parent and name parameters of
response blocks, and the program-validated naming are owned by
TheoryOfSessionTree and are not repeated here. The response component
follows the ingest component; declaring its kind registers it in KnownKinds.

The change component's inclusion is a task decision: the component stays in
the set unless the decision model explicitly answers the read-only criterion
yes, so only a task that inspects, explains, or reviews files without changing
them omits the change block format. Every other task keeps the component — a
false read-only answer would withhold the deliverable, while a false
not-read-only answer costs tokens only — and a failed or skipped judgment
keeps it too. The omission holds under every apply setting: a read-only task
emits no change block under -no-apply either, so the format leaves the prompt
and change joins the disabled-blocks notice below, telling the model the
format is unavailable instead of leaving its blocks silently ignored (see
TheoryOfTaskDecision). Under -no-apply a writable task keeps the prompt only,
because the blocks are the deliverable of a dry run the user reviews; change
is not listed as disabled there. See components.TheoryOfDisabledBlocks.

Shell processing is enabled by the shell flag or by a configured command
allowlist, which is the user's own decision to let the model run the listed
commands (see blocks.TheoryOfShellAllowlist). When neither switch enables
it, the set carries the disabled-blocks notice for shell
(components.DisabledBlocksComponent), so the model is explicitly told that
shell blocks are unavailable instead of finding the shell slot silent.
See components.TheoryOfDisabledBlocks.

The go-test component runs Go tests after change blocks are applied and
feeds the output back as Parts that trigger the next generation; the
always-return-output rationale lives in gotools.TheoryOfGoTestBlocks and
is not repeated here. The go-test component is placed after change so
tests run against the updated source, and before summary so test output
is available for the next generation.

The go-src component resolves go-src block symbols — Go symbol names, one
per line — through gotools.ResolveGoSymbols, appended as user content for
the next generation. Like ingest it is read-only context fetching, but
unconditional: symbol resolution reuses the packages the loader already
fetched, so it is always available in the codes pipeline. The go-src
prompt teaches its division of labor with ingest; the division is owned
by gotools.TheoryOfGoSrcBlocks and is not repeated here.

The ingest component carries the session's language-server handler. blocks
parses the lsp tag language-neutrally and defines the LSPHandler contract,
and gotools provides the gopls-backed handler (see gotools.TheoryOfGopls).
The Go-specific lsp tag documentation (gotools.LSPIngestTagSystemPrompt) is
appended to the ingest prompt only when the handler is attached, keeping the
base ingest prompt language-neutral. A nil handler keeps the section out of
the prompt entirely; an lsp tag emitted in such a session returns an
explicit unavailability error part rather than being silently ignored,
touching the disabled-blocks philosophy (see
components.TheoryOfDisabledBlocks).

The query-record component answers the model's read-only SQLite SELECT
queries over the recorded interaction sessions — one statement per block,
evaluated over sessions, tree_ops, and record_trees — and feeds the generic
column and row result back as user content for the next generation. It is
read-only context fetching like go-src and ingest, so it also declares a
per-block Compute; the schema, JSONB shape, and result rendering are
records.TheoryOfRecordQuery's.

The assistant component is the conditional one: it joins the set only when an
assistant model is configured (flags.AssistantModel), because an unset
model would teach a kind the loop cannot run. A configured model lets the
session's model ask one-shot questions to a second model that compensates
the world knowledge a small main model lacks; the response text, thoughts
excluded, returns as user content. The one-shot request semantics are
TheoryOfAssistantBlocks's and are not repeated here.

Parse-time prefetch: the go-src, ingest, query-record, and assistant
components declare
side-effect-free per-block Compute functions, so the generation loop starts
each block's resolution, fetch, or query in a background goroutine as soon as
the block is parsed during streaming, overlapping the remainder of the
generation; after the response ends the component consumes the prefetched
outcomes in block order. See components.TheoryOfReadOnlyPrefetch.

The continue component stays in the common set: continue blocks remain the
model's way of prompting the next round's user input.

The self-prompt pair follows the same split. The kind component
(selfprompts.NewComponent) sits after the common shell and continue
components and before the disabled-blocks notice and the summary component;
it applies one round's batch to .tai/self-prompt in the tai dir — the nearest
go.mod directory, else the git worktree root, else the working directory (see
pathutil.TheoryOfTaiDir) — the directives the model maintains for its future
sessions; the prompt-only content component
(selfprompts.NewContentComponent) is appended last, after the extra prompts,
so a changed entry never shifts the sections above it in the LLM prefix
cache. The entries are read at component construction, which the goal runner
performs once per loop, so a batch applied in one loop reaches the next
loop's system prompt and never the running loop's. The write names a
constant path, not model output, so it reaches the state file directly
rather than through the session's filesystem root; the container layer is
told the tai dir so the sandbox permits the write from a subdirectory. A dry
run — -no-apply, or a task the decision model judged read-only — validates
the batch and reports it without writing, so a run that must not touch the
working tree changes nothing; the kind stays available in every session, so
it needs no disabled-blocks entry.
See selfprompts.TheoryOfSelfPrompt.

Read-only files, skeleton files, and hidden packages are prompt-only
Components: they contribute system prompt sections without defining a
block kind or processing blocks. The skeleton-files section
teaches the "begin of skeleton of file" marker contract (SkeletonFilesSystemPrompt
is itself the theory text for the consumption rules and is not repeated here)
and is included unconditionally: the gotools module-root listing always renders
skeletons, so the rule must be present in every codes session even when
per-file skeletons are disabled (see anytexts.TheoryOfContextSkeleton). The
hidden-packages notice (gotools.HiddenPackagesSystemPrompt, from the
go.hidden configuration) appears only when at least one pattern is
configured; it lists the hidden import-path patterns so the model neither
fetches their symbols nor reads their files. See
gotools.TheoryOfHiddenPackages.

ExtraSystemPrompt is also a prompt-only Component, and the Go-specific
entries are gated on the session: the codes pipeline serves both
auto-detected default commands, so the Go-only configuration
(go.extra_system_prompt and go.family_extra_system_prompt) is appended
only when the session's parts provider is gotools.PartsProvider; the
non-Go any_text command, whose provider is anytexts.PartsProvider, never
carries them. The provider is the same fact the default-command
detection selects on, resolved from the scope the command forked, so it
is the gate and no separate value must be kept in sync with it. The
components carry no reminder text of their own; the late reminder role
belongs to the system prompt restate (see TheoryOfComponents in the
components package).

The generation loop checks for the summary block to distinguish a normally
ended attempt from truncated or non-conforming output: no other block kind
completes an attempt, so an attempt carrying component-triggering blocks
without a summary block is retried with feedback naming the missing summary
(see TheoryOfLoops). The stop-and-wait kinds' summary-wording and sequence
rules are owned by blocks.TheoryOfSummaryBlocks and are not repeated here.
`

// computeGoSrcBlock computes the user-content parts of one go-src
// block without side effects: the block's symbols are resolved to
// declaration source, prefixed by a brief header. An empty body feeds
// back a usage hint instead of a silent no-op, so the model can
// correct the format in the next round; the feedback ends with a blank
// line so consecutive parts stay paragraph-separated (see
// generators.TheoryOfContentUnitSeparation). The per-block shape is
// what makes the resolution prefetchable at parse time. See
// gotools.TheoryOfGoSrcBlocks and components.TheoryOfReadOnlyPrefetch.
func computeGoSrcBlock(
	ctx context.Context,
	block blocks.Block,
	resolveGoSymbols gotools.ResolveGoSymbols,
) ([]generators.Part, error) {
	symbols := gotools.ParseGoSrcSymbols([]blocks.Block{block})
	if len(symbols) == 0 {
		return []generators.Part{
			generators.Text("The go-src block body was empty; list one Go symbol per line (plain names or TypeName.MethodName).\n\n"),
		}, nil
	}
	parts, err := resolveGoSymbols(symbols)
	if err != nil {
		return nil, err
	}
	// A brief header tells the model why the source appeared in the
	// next generation's user content.
	return append([]generators.Part{generators.Text(
		"[Requested source of the go-src symbols]\n\n")}, parts...), nil
}

const TheoryOfFamilyExtraSystemPrompt = `
Family-specific extra system prompts extend the generic extra_system_prompt
mechanism with prompts keyed by the model family. The top-level
family_extra_system_prompt applies to every generation command (codes, ai,
next); the go.family_extra_system_prompt applies only to Go sessions — the
codes generation pipeline serves both auto-detected default commands, and
the Go-only entries are appended only when the session's parts provider is
gotools.PartsProvider, so the non-Go any_text command is excluded —
mirroring the split between
extra_system_prompt and go.extra_system_prompt. Prompts are selected by the
family of the resolved default generator (generators.Spec.Family) and are
appended as prompt-only components after the generic extra prompts, so a
family-specific prompt refines or extends the generic instructions without
replacing them. The family is resolved through the generators.ModelFamily
provider, which derives the family from the resolved default generator, so
no customization is needed.
`

// CodesComponents is the component set type for the codes pipeline. It embeds
// components.ComponentSet as an anonymous struct field so that dscope can
// resolve it independently from other modules' ComponentSet providers.
// See TheoryOfCodesComponents.
type CodesComponents struct {
	components.ComponentSet
}

// NewIngestComponent returns the ingest block component shared by every
// session that processes ingest blocks: the codes pipeline's
// CodesComponents and the ai command's AIComponents. The component teaches
// the kind through blocks.IngestBlockSystemPrompt — appending the
// Go-specific lsp tag documentation when a language-server handler is
// attached — and its Compute computes one block's parts through
// blocks.FetchIngestBlock without side effects, so the generation loop
// prefetches it at parse time; its Process consumes the prefetched
// outcomes in block order, falling back to a synchronous compute when no
// future exists, and delivers the collected parts through
// ProcessResult.Parts: ProcessComponents collects them into the round's
// combined parts, which the generation loop appends as user content
// exactly once, and the session tree's block-result nodes carry the
// fetched content, so the Tree tab shows what an ingest block fetched.
// An ingest block whose fetches yielded no parts still signals the round
// through the unchanged state. A nil handler keeps the lsp section out
// of the prompt; an emitted lsp tag then returns an explicit
// unavailability error part instead of being silently ignored. The
// caller's RunOptions must carry the filesystem root and the HTTP client
// the component's file, fetch, and arXiv tags need. See
// TheoryOfCodesComponents, blocks.TheoryOfIngestBlocks,
// cmd/tai.TheoryOfAIComponents, and components.TheoryOfReadOnlyPrefetch.
func NewIngestComponent(lspHandler blocks.LSPHandler) components.Component {
	ingestPrompt := blocks.IngestBlockSystemPrompt
	if lspHandler != nil {
		ingestPrompt += gotools.LSPIngestTagSystemPrompt
	}
	computeOne := func(
		ctx context.Context,
		block blocks.Block,
		root *os.Root,
		httpClient nets.HTTPClient,
	) ([]generators.Part, error) {
		return blocks.FetchIngestBlock(block, ctx, root, httpClient, lspHandler)
	}
	return components.Component{
		Kind:          "ingest",
		PromptSection: ingestPrompt,
		Compute:       computeOne,
		Process: func(ctx context.Context, pctx *components.ProcessContext) components.ProcessResult {
			parts, err := components.ConsumePrefetchedBlockParts(ctx, pctx,
				func(ctx context.Context, block blocks.Block) ([]generators.Part, error) {
					return computeOne(ctx, block, pctx.Root, pctx.HttpClient)
				})
			if err != nil {
				return components.ProcessResult{Err: err}
			}
			// Parts delivery: returning the parts through
			// ProcessResult.Parts lets ProcessComponents collect them
			// into ComponentOutput.Parts, so the block-result nodes
			// carry the same parts, and lets the generation loop
			// append them as user content exactly once — setting State
			// here as well would append the parts twice. See
			// TheoryOfSessionTree.
			if len(parts) > 0 {
				return components.ProcessResult{Parts: parts}
			}
			// An ingest block whose fetches yielded no parts still
			// signals the round: the unchanged state is non-nil, so
			// ProcessComponents counts the processing as triggered.
			return components.ProcessResult{State: pctx.State}
		},
	}
}

func (Module) CodesComponents(
	partsProvider codetypes.PartsProvider,
	extra flags.ExtraSystemPrompt,
	goExtra gotools.ExtraSystemPrompt,
	familyExtra flags.FamilyExtraSystemPrompt,
	goFamilyExtra gotools.FamilyExtraSystemPrompt,
	modelFamily generators.ModelFamily,
	apply flags.Apply,
	readOnlyTask ReadOnlyTask,
	summaryLanguage flags.SummaryLanguage,
	flagShell flags.Shell,
	allowedShellCommands blocks.AllowedShellCommands,
	applyChangeBlocks changes.ApplyChangeBlocks,
	resolveGoSymbols gotools.ResolveGoSymbols,
	hiddenPatterns gotools.HiddenPatterns,
	lspHandler blocks.LSPHandler,
	queryRecord records.QueryRecord,
	assistantModel flags.AssistantModel,
	getAssistantGenerator GetAssistantGenerator,
	taiDir pathutil.TaiDir,
) CodesComponents {
	// The Go-specific extra prompts apply only to Go sessions. The codes
	// pipeline serves both auto-detected default commands: go_module
	// forks the Go parts provider, any_text forks the anytexts provider.
	// The session's provider is the gate — it is the same fact the
	// default-command detection selects on, resolved from the scope the
	// command forked, so no separate value must be kept in sync with it.
	// See TheoryOfCodesComponents.
	isGoSession := false
	if _, ok := partsProvider.(gotools.PartsProvider); ok {
		isGoSession = true
	}

	var comps components.ComponentSet

	// The unified block format prompt is the first prompt-only component:
	// it teaches the heredoc-delimited block format that every kind prompt
	// below assumes. Kind prompts describe only their kind-specific
	// semantics without restating the format. See
	// blocks.TheoryOfBlockFormatGeneral.
	comps = append(comps, components.Component{
		PromptSection: blocks.BlockFormatSystemPrompt,
	})

	// Session tree teaching: every block node hangs under the model node
	// that emitted it, so the header parent parameter only matters to the
	// response kind; every round's feedback closes with the tree outline,
	// and node names are program-validated — a duplicate name or unknown
	// parent discards the whole block batch and is fed back as a System
	// note. See TheoryOfSessionTree.
	comps = append(comps, components.Component{
		PromptSection: SessionTreeSystemPrompt,
	})

	// Change component: the change block format and the processing that
	// applies the blocks when apply is on. The component stays in the set
	// only when the task decision did not answer the read-only criterion
	// yes: a task that inspects, explains, or reviews files without
	// changing them omits the format under every apply setting, because it
	// would pay for a format whose blocks it never emits, and the kind is
	// announced through the disabled-blocks notice below instead. A failed
	// or skipped judgment fails open and keeps the component. Under
	// -no-apply a writable task keeps the prompt and loses only the
	// processing: the emitted blocks are the deliverable of a dry run the
	// user reviews. See TheoryOfCodesComponents and TheoryOfTaskDecision.
	if !bool(readOnlyTask) {
		changeComponent := components.Component{
			Kind:          "change",
			PromptSection: changes.ChangeBlockPrompt,
		}
		if bool(apply) {
			changeComponent.Process = func(ctx context.Context, pctx *components.ProcessContext) components.ProcessResult {
				err := applyChangeBlocks(pctx.Blocks, pctx.Root)
				return components.ProcessResult{Err: err}
			}
		}
		comps = append(comps, changeComponent)
	}

	// Go-test component: run Go tests after change blocks are applied.
	// Test output is always fed back to the model as Parts, triggering
	// a new generation regardless of whether tests pass or fail: the model
	// needs the results to decide whether to continue, and withholding
	// output on pass causes the system to exit prematurely when the model
	// intended to proceed. Placed after change so tests run against
	// updated source, and before summary so test output is available for
	// the next generation.
	// See TheoryOfCodesComponents and gotools.TheoryOfGoTestBlocks.
	comps = append(comps, components.Component{
		Kind:          "go-test",
		PromptSection: gotools.GoTestBlockSystemPrompt,
		Process: func(ctx context.Context, pctx *components.ProcessContext) components.ProcessResult {
			parts, err := gotools.ProcessGoTestBlocks(pctx.Blocks, ctx)
			return components.ProcessResult{
				Parts: parts,
				Err:   err,
			}
		},
	})

	// Go-src component: resolves go-src block symbols to declaration
	// source. Read-only and unconditional: symbol resolution reuses the
	// packages the loader already fetched, so it is always available in
	// the codes pipeline. Placed with ingest before shell and continue
	// so fetched context is available for the next generation. Compute
	// resolves one block's symbols without side effects, so the
	// generation loop prefetches the resolution at parse time. See
	// computeGoSrcBlock, gotools.TheoryOfGoSrcBlocks, and
	// components.TheoryOfReadOnlyPrefetch.
	comps = append(comps, components.Component{
		Kind:          "go-src",
		PromptSection: gotools.GoSrcBlockSystemPrompt,
		Compute: func(ctx context.Context, block blocks.Block, root *os.Root, httpClient nets.HTTPClient) ([]generators.Part, error) {
			return computeGoSrcBlock(ctx, block, resolveGoSymbols)
		},
		Process: func(ctx context.Context, pctx *components.ProcessContext) components.ProcessResult {
			parts, err := components.ConsumePrefetchedBlockParts(ctx, pctx,
				func(ctx context.Context, block blocks.Block) ([]generators.Part, error) {
					return computeGoSrcBlock(ctx, block, resolveGoSymbols)
				})
			return components.ProcessResult{Parts: parts, Err: err}
		},
	})

	// Ingest component: always enabled — dynamic context has no toggle; the
	// model may request additional files and network resources
	// mid-generation in every codes session. Processed before
	// shell/continue so fetched context is available for the next
	// generation. The shared constructor attaches the session's
	// language-server handler and appends its Go-specific lsp tag
	// documentation when one resolves. See NewIngestComponent,
	// blocks.TheoryOfIngestBlocks, and TheoryOfCodesComponents.
	comps = append(comps, NewIngestComponent(lspHandler))

	// Query-record component: answers the model's read-only SQLite SELECT
	// statements over sessions, tree_ops, and record_trees — one statement
	// per block — and feeds the generic result back as user content for the
	// next generation. Read-only context fetching like go-src and ingest,
	// so the generation loop prefetches the query at parse time. The schema,
	// JSONB shape, and result rendering are records.TheoryOfRecordQuery's.
	// See TheoryOfCodesComponents and components.TheoryOfReadOnlyPrefetch.
	comps = append(comps, NewQueryRecordComponent(queryRecord))

	// Assistant component: the model asks one-shot questions to the
	// configured assistant model — a second model that compensates the
	// world knowledge a small main model lacks — and the response text,
	// thoughts excluded, arrives as user content for the next round.
	// Present only when an assistant model is configured: an unset model
	// leaves the kind, its prompt section, and its processing out of the
	// session entirely. Read-only context fetching like query-record, so
	// the generation loop prefetches the request at parse time. See
	// TheoryOfAssistantBlocks and components.TheoryOfReadOnlyPrefetch.
	if assistantModel != "" {
		comps = append(comps, NewAssistantComponent(getAssistantGenerator))
	}

	// Named response nodes: the model names the node via parent/name
	// header parameters and the component writes it; declaring the kind
	// registers it in KnownKinds. See TheoryOfSessionTree.
	comps = append(comps, ResponseComponent())

	// Common components: shell and continue. Reused from
	// components.CommonComponents so that shell and continue
	// configuration is shared across all generation commands. Shell
	// processing is enabled by the shell flag or by a configured command
	// allowlist, which is the user's own decision to let the model run the
	// listed commands; the component carries the matching policy prompt.
	// The continue component stays available: continue blocks
	// remain the model's way of prompting the next round's user input.
	// See TheoryOfCommonComponents and blocks.TheoryOfShellAllowlist.
	comps = append(comps, components.CommonComponents(bool(flagShell), allowedShellCommands)...)

	// Self-prompt component: the model edits the directive map at
	// .tai/self-prompt in the tai dir, which the content component at the
	// end of this set renders into the system prompt. A dry run validates
	// the batch and reports it without writing: -no-apply must leave the
	// tree untouched, and a task the decision model judged read-only must
	// not write either. See selfprompts.TheoryOfSelfPrompt.
	dryRun := !bool(apply) || bool(readOnlyTask)
	comps = append(comps, selfprompts.NewComponent(taiDir, dryRun))

	// Disabled-blocks notice: shell without the flag and without a
	// configured allowlist, and change for a task the decision model
	// explicitly judged read-only, are announced explicitly instead of
	// leaving their slots silent. A model that emits an unavailable kind
	// from habit would have it silently ignored while implying an action
	// that never happened. Under -no-apply a writable task keeps the change
	// prompt above and change is not listed as disabled: the blocks are the
	// deliverable of a dry run. Self-prompt needs no entry: it stays
	// available in every session and reports a dry run instead of writing.
	// See components.TheoryOfDisabledBlocks and TheoryOfCodesComponents.
	var disabled []string
	if !allowedShellCommands.ShellEnabled(bool(flagShell)) {
		disabled = append(disabled, "shell")
	}
	if bool(readOnlyTask) {
		disabled = append(disabled, "change")
	}
	if len(disabled) > 0 {
		comps = append(comps, components.DisabledBlocksComponent(disabled...))
	}

	// Summary component: processed in runGeneration for completion
	// detection and attempt statistics, not in the main component loop.
	// A configured summary language (flags.SummaryLanguage) appends the
	// language instruction to the summary block prompt so the model
	// writes the bullet items in that language; an empty language leaves
	// the prompt unchanged, preserving the LLM prefix cache.
	// See TheoryOfCodesComponents and blocks.TheoryOfSummaryBlocks.
	summaryPrompt := blocks.SummaryBlockSystemPrompt
	if summaryLanguage != "" {
		summaryPrompt += blocks.SummaryLanguageInstruction(string(summaryLanguage))
	}
	comps = append(comps, components.Component{
		Kind:          "summary",
		PromptSection: summaryPrompt,
	})

	// Read-only files: prompt-only component, no block kind.
	comps = append(comps, components.Component{
		PromptSection: ReadOnlyFilesSystemPrompt,
	})

	// Skeleton files: prompt-only component, no block kind. Included
	// unconditionally: the gotools module-root listing always renders
	// skeletons, so the marker rule must be present in every codes
	// session even when per-file skeletons are disabled. See
	// TheoryOfCodesComponents and anytexts.TheoryOfContextSkeleton.
	comps = append(comps, components.Component{
		PromptSection: SkeletonFilesSystemPrompt,
	})

	// Hidden packages: prompt-only component listing the go.hidden
	// import-path patterns. Visible code may still reference a hidden
	// package's import path, so without the notice the model could
	// discover the package and burn generations on go-src and ingest
	// blocks that the hide renders futile. The notice appears only when
	// at least one pattern is configured. See gotools.TheoryOfHiddenPackages.
	if section := gotools.HiddenPackagesSystemPrompt(hiddenPatterns); section != "" {
		comps = append(comps, components.Component{
			PromptSection: section,
		})
	}

	// Extra system prompt from configuration: prompt-only Component.
	// Each entry is added as a separate prompt-only Component so that
	// multiple config sources are all included.
	// Unified under the Component framework so all prompt contributions
	// are assembled through comps.PromptSections(). See TheoryOfCodesComponents.
	for _, prompt := range extra {
		if prompt != "" {
			comps = append(comps, components.Component{
				PromptSection: prompt,
			})
		}
	}

	// Go-specific extra system prompt from configuration
	// (go.extra_system_prompt): prompt-only Component, appended after the
	// top-level extra prompts, and gated on the Go session: the non-Go
	// any_text command's session never carries Go-specific instructions.
	// See gotools.ExtraSystemPrompt.
	if isGoSession {
		for _, prompt := range goExtra {
			if prompt != "" {
				comps = append(comps, components.Component{
					PromptSection: prompt,
				})
			}
		}
	}

	// Family-specific extra system prompts: top-level prompts keyed by
	// the model family; when the family matches a key, the corresponding
	// prompts are appended as prompt-only components after the generic
	// extra prompts. The Go-specific family prompts are gated on the Go
	// session like the go extra prompts above. See
	// TheoryOfFamilyExtraSystemPrompt.
	for _, prompt := range familyExtra[string(modelFamily)] {
		if prompt != "" {
			comps = append(comps, components.Component{
				PromptSection: prompt,
			})
		}
	}
	if isGoSession {
		for _, prompt := range goFamilyExtra[string(modelFamily)] {
			if prompt != "" {
				comps = append(comps, components.Component{
					PromptSection: prompt,
				})
			}
		}
	}

	// Self-prompt content: the model's own directives, appended last so
	// every section above stays byte-identical across sessions and stays
	// in the LLM prefix cache when an entry changes. The file is read
	// here, at component construction — once per goal loop — so a batch
	// this loop applies becomes visible in the next loop and never in a
	// later attempt of the running loop. See
	// selfprompts.TheoryOfSelfPrompt.
	comps = append(comps, selfprompts.NewContentComponent(taiDir))

	return CodesComponents{comps}
}
