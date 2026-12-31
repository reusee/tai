package generators

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/logs"
	"github.com/reusee/tai/nets"
	"google.golang.org/genai"
)

const TheoryOfGeminiResponseContent = `
A Gemini response candidate carries the model's content, and a streamed
chunk may present that content incompletely: the role may be absent, and a
part may carry no convertible payload — an empty thought, a thought
signature alone, unknown metadata. The role of response content is always
model, so an absent role is filled with model. A content that converts to
no part is dropped rather than recorded: recording it would either break
the state invariant that every content carries a role or add a content
unit with no information that inflates partial-output detection.

An OpenAI-compatible response message has the same two hazards: the
provider may omit the role, and the message may convert to no part. The
same rule applies to it: fill an absent role with model and drop a
content that converts to no part.
`

func isTerminalFinishReason(reason genai.FinishReason) bool {
	switch reason {
	case genai.FinishReasonSafety,
		genai.FinishReasonRecitation,
		genai.FinishReasonBlocklist,
		genai.FinishReasonProhibitedContent,
		genai.FinishReasonSPII,
		genai.FinishReasonMalformedFunctionCall:
		return true
	}
	return false
}

type Gemini struct {
	spec            Spec
	GetClient       dscope.Inject[GetGeminiClient]
	APIKey          dscope.Inject[GoogleAPIKey]
	Counter         dscope.Inject[GeminiTokenCounter]
	Logger          dscope.Inject[logs.Logger]
	Effort          dscope.Inject[EffortFlag]
	TemperatureFlag dscope.Inject[TemperatureFlag]
	Debug           dscope.Inject[DebugGemini]
	FuncDecls       dscope.Inject[FuncDecls]
	EventRecorder   dscope.Inject[EventRecorder]
	Retrier         dscope.Inject[Retrier]
}

var _ Generator = Gemini{}

func (g Gemini) Spec() Spec {
	return g.spec
}

// recordEvent records an API-level event (api_error) in the
// scope's generators.EventSink: the per-scope EventSink is the default
// EventRecorder, injected as a dscope dependency when the generator is
// constructed, and the generation loop drains the sink after each round,
// recording every buffered event as a session-tree event node. See
// generators.TheoryOfEventRecorder.
func (g Gemini) recordEvent(typ string, detail string) {
	if rec := g.EventRecorder(); rec != nil && rec.Enabled() {
		rec.Event(typ, detail)
	}
}

func (g Gemini) CountTokens(text string) (int, error) {
	return g.Counter()(g.spec.Model)(text)
}

func (g Gemini) Generate(ctx context.Context, state State, options *GenerateOptions) (ret State, err error) {
	var client *genai.Client
	if g.spec.NoProxy != nil && *g.spec.NoProxy {
		key := firstNonZero(
			g.spec.APIKey,
			string(g.APIKey()),
		)
		directClient := &http.Client{
			Transport: &http.Transport{
				DialContext: (&net.Dialer{}).DialContext,
			},
		}
		client, err = genai.NewClient(ctx, &genai.ClientConfig{
			APIKey:     key,
			Backend:    genai.BackendGeminiAPI,
			HTTPClient: directClient,
		})
		if err != nil {
			g.Logger().WarnContext(ctx, "creating direct gemini client failed",
				"error", err,
			)
			return ret, err
		}
		g.Logger().InfoContext(ctx, "using direct gemini client",
			"reason", "no_proxy",
			"api_key_set", key != "",
		)
	} else {
		client, err = g.GetClient()(ctx, g.spec.APIKey)
		if err != nil {
			g.Logger().WarnContext(ctx, "creating gemini client failed",
				"error", err,
			)
			return ret, err
		}
		g.Logger().InfoContext(ctx, "using shared gemini client")
	}

	ret = state

	var maxOutputTokens int32
	if g.spec.MaxGenerateTokens != nil {
		max := int32(*g.spec.MaxGenerateTokens)
		maxOutputTokens = max
	}
	if options != nil && options.MaxGenerateTokens != nil {
		n := int32(*options.MaxGenerateTokens)
		if maxOutputTokens == 0 || n < maxOutputTokens {
			maxOutputTokens = n
		}
	}

	thinkingConfig := &genai.ThinkingConfig{
		IncludeThoughts: true,
	}
	if g.spec.MaxThinkingTokens != nil {
		budget := int32(*g.spec.MaxThinkingTokens)
		thinkingConfig.ThinkingBudget = &budget
	} else {
		reasoningEffort := g.spec.ReasoningEffort
		if flagEffort := string(g.Effort()); flagEffort != "" {
			if flagEffort != reasoningEffort {
				g.Logger().WarnContext(ctx, "effort override",
					"spec_effort", reasoningEffort,
					"actual_effort", flagEffort,
				)
			}
			reasoningEffort = flagEffort
		}
		if reasoningEffort != "" {
			thinkingConfig.ThinkingLevel = genai.ThinkingLevel(reasoningEffort)
		} else {
			var maxThinkingTokens *int32
			if maxOutputTokens != 0 {
				maxThinking := maxOutputTokens / 4
				maxThinkingTokens = &maxThinking
			}
			if maxThinkingTokens != nil {
				thinkingConfig.ThinkingBudget = maxThinkingTokens
			}
		}
	}

	var thinkingBudget int32
	if thinkingConfig.ThinkingBudget != nil {
		thinkingBudget = *thinkingConfig.ThinkingBudget
	}

	var tools []*genai.Tool
	var toolConfig *genai.ToolConfig
	if g.spec.DisableTools == nil || !*g.spec.DisableTools {
		var allFuncs []FuncDecl
		for fn := range ret.Functions() {
			allFuncs = append(allFuncs, fn.Decl)
		}
		allFuncs = append(allFuncs, g.FuncDecls()...)
		sort.SliceStable(allFuncs, func(i, j int) bool {
			return allFuncs[i].Name < allFuncs[j].Name
		})
		var funcDecls []*genai.FunctionDeclaration
		for _, fn := range allFuncs {
			funcDecls = append(funcDecls, fn.ToGemini())
		}
		if (g.spec.DisableSearch == nil || !*g.spec.DisableSearch) && len(funcDecls) == 0 {
			tools = append(tools, &genai.Tool{
				GoogleSearch: &genai.GoogleSearch{},
			})
		}
		if len(funcDecls) > 0 {
			tools = append(tools, &genai.Tool{
				FunctionDeclarations: funcDecls,
			})
			toolConfig = &genai.ToolConfig{
				FunctionCallingConfig: &genai.FunctionCallingConfig{
					Mode: genai.FunctionCallingConfigModeAuto,
				},
			}
		}
		g.Logger().InfoContext(ctx, "gemini tools collected",
			"functions", len(allFuncs),
			"tools", len(tools),
		)
	}

	safetySettings := []*genai.SafetySetting{
		{
			Category:  genai.HarmCategoryHateSpeech,
			Threshold: genai.HarmBlockThresholdBlockNone,
		},
		{
			Category:  genai.HarmCategorySexuallyExplicit,
			Threshold: genai.HarmBlockThresholdBlockNone,
		},
		{
			Category:  genai.HarmCategoryDangerousContent,
			Threshold: genai.HarmBlockThresholdBlockNone,
		},
		{
			Category:  genai.HarmCategoryHarassment,
			Threshold: genai.HarmBlockThresholdBlockNone,
		},
	}

	var contents []*genai.Content
	for content := range ret.Contents() {
		if content.Role == RoleLog || content.Role == RoleSystem {
			continue
		}
		role := string(content.Role)
		if role == string(RoleAssistant) {
			role = string(RoleModel)
		} else if role == string(RoleTool) {
			role = "function"
		}
		pbContent := &genai.Content{
			Role: role,
		}
		for _, part := range content.Parts {
			if thought, isThought := part.(Thought); isThought {
				if g.spec.PreservedThinking != nil && *g.spec.PreservedThinking && len(thought) > 0 {
					pbContent.Parts = append(pbContent.Parts, &genai.Part{
						Text:    string(thought),
						Thought: true,
					})
				}
				continue
			}
			if pbPart := partToGemini(part); pbPart != nil {
				pbContent.Parts = append(pbContent.Parts, pbPart)
			}
		}
		if len(pbContent.Parts) > 0 {
			contents = append(contents, pbContent)
		}
	}

	temperature := float32(0)
	if g.spec.Temperature != nil {
		temperature = float32(*g.spec.Temperature)
	}
	if flag := g.TemperatureFlag(); flag.Value != nil {
		if g.spec.Temperature == nil || *flag.Value != *g.spec.Temperature {
			g.Logger().WarnContext(ctx, "temperature override",
				"spec_temperature", g.spec.Temperature,
				"actual_temperature", *flag.Value,
			)
		}
		temperature = *flag.Value
	}

	serviceTier := genai.ServiceTier(g.spec.ServiceTier)
	if serviceTier == "" {
		serviceTier = genai.ServiceTierStandard
	}

	config := &genai.GenerateContentConfig{
		MaxOutputTokens: maxOutputTokens,
		Temperature:     &temperature,
		ThinkingConfig:  thinkingConfig,
		SafetySettings:  safetySettings,
		Tools:           tools,
		ToolConfig:      toolConfig,
		ServiceTier:     serviceTier,
	}
	if sysPrompt := ret.SystemPrompt(); sysPrompt != "" {
		config.SystemInstruction = &genai.Content{
			Parts: []*genai.Part{
				{Text: sysPrompt},
			},
		}
	}

	if options != nil && options.ResponseSchema != nil {
		config.ResponseMIMEType = "application/json"
		config.ResponseSchema = options.ResponseSchema.ToGemini()
	}

	nonStreaming := false
	if options != nil && options.NonStreaming {
		nonStreaming = true
	}

	g.Logger().InfoContext(ctx, "gemini generate start",
		"name", g.spec.Name,
		"model", g.spec.Model,
		"non_streaming", nonStreaming,
		"contents", len(contents),
		"tools", len(tools),
		"max_output_tokens", maxOutputTokens,
		"temperature", temperature,
		"thinking_level", string(thinkingConfig.ThinkingLevel),
		"thinking_budget", thinkingBudget,
		"service_tier", string(serviceTier),
		"system_prompt_len", len(ret.SystemPrompt()),
		"response_schema", config.ResponseSchema != nil,
	)

	ret, err = g.Retrier().Do(ctx, func() (State, error) {

		g.Logger().InfoContext(ctx, "generating",
			"name", g.spec.Name,
			"model", g.spec.Model,
			"effort", g.spec.ReasoningEffort,
			"non_streaming", nonStreaming,
		)

		// Request timing: TotalDuration spans from the attempt start —
		// the sending of the request — to the end of the response,
		// measured for both streaming and non-streaming attempts, so
		// every measured request reports a speed. TimeToFirstToken
		// spans from the attempt start to the arrival of the first
		// output content part (body text or reasoning thought);
		// non-streaming attempts never set firstTokenAt, so no ttft is
		// reported there. See TheoryOfUsageTiming.
		attemptStarted := time.Now()
		var firstTokenAt time.Time
		finalizeUsage := func(usage *Usage) {
			if usage == nil {
				return
			}
			usage.TotalDuration = time.Since(attemptStarted)
			if !firstTokenAt.IsZero() {
				usage.TimeToFirstToken = firstTokenAt.Sub(attemptStarted)
			}
		}

		newState := ret
		hasContent := false
		var terminalReason string
		var lastUsage *Usage

		handleResponse := func(resp *genai.GenerateContentResponse) error {
			if g.Debug() {
				g.Logger().InfoContext(ctx, "gemini response",
					"details", resp,
				)
			}

			if metadata := resp.UsageMetadata; metadata != nil {
				lastUsage = &Usage{
					Prompt: struct {
						TokenCount       int
						TokenCountCached int
					}{
						TokenCount:       int(metadata.PromptTokenCount),
						TokenCountCached: int(metadata.CachedContentTokenCount),
					},
					Candidates: struct {
						TokenCount int
					}{
						TokenCount: int(metadata.CandidatesTokenCount),
					},
					Thoughts: struct {
						TokenCount int
					}{
						TokenCount: int(metadata.ThoughtsTokenCount),
					},
				}
			}

			if len(resp.Candidates) == 0 {
				g.Logger().DebugContext(ctx, "gemini response without candidates")
				return nil
			}
			candidate := resp.Candidates[0]

			if isTerminalFinishReason(candidate.FinishReason) {
				terminalReason = string(candidate.FinishReason)
				g.Logger().WarnContext(ctx, "gemini terminal finish reason",
					"model", g.spec.Model,
					"reason", terminalReason,
				)
			}

			if candidate.Content != nil {
				role := Role(candidate.Content.Role)
				if role == "" {
					// A streamed chunk may omit the role, and a response
					// content is always the model's. An empty role breaks
					// the state invariant checked by AppendContent. See
					// TheoryOfGeminiResponseContent.
					role = RoleModel
				}
				newContent := &Content{
					Role: role,
				}
				for _, part := range candidate.Content.Parts {
					if p := PartFromGemini(part); p != nil {
						hasContent = true
						newContent.Parts = append(newContent.Parts, p)
					}
				}
				// A chunk whose parts all convert to nothing carries no
				// output. Append only a content with at least one part,
				// so a metadata-only chunk adds no content unit. See
				// TheoryOfGeminiResponseContent.
				if len(newContent.Parts) > 0 {
					// Record the arrival of the first streamed output content.
					if !nonStreaming && firstTokenAt.IsZero() {
						firstTokenAt = time.Now()
					}
					var err error
					if newState, err = newState.AppendContent(newContent); err != nil {
						g.Logger().WarnContext(ctx, "appending gemini content failed",
							"model", g.spec.Model,
							"role", string(newContent.Role),
							"parts", len(newContent.Parts),
							"error", err,
						)
						return err
					}
				}
			}

			if reason := candidate.FinishReason; reason != "" {
				g.Logger().InfoContext(ctx, "gemini finish reason",
					"model", g.spec.Model,
					"reason", string(reason),
				)
				if lastUsage != nil {
					finalizeUsage(lastUsage)
					g.Logger().InfoContext(ctx, "gemini usage",
						"model", g.spec.Model,
						"prompt", lastUsage.Prompt.TokenCount,
						"cached", lastUsage.Prompt.TokenCountCached,
						"completion", lastUsage.Candidates.TokenCount,
						"thoughts", lastUsage.Thoughts.TokenCount,
						"total_duration", lastUsage.TotalDuration,
						"ttft", lastUsage.TimeToFirstToken,
					)
					var err error
					if newState, err = newState.AppendContent(&Content{
						Role:  RoleLog,
						Parts: []Part{*lastUsage},
					}); err != nil {
						g.Logger().WarnContext(ctx, "appending gemini usage failed",
							"model", g.spec.Model,
							"error", err,
						)
						return err
					}
					lastUsage = nil
				}
				var err error
				if newState, err = newState.AppendContent(&Content{
					Role: RoleLog,
					Parts: []Part{
						FinishReason(string(reason)),
					},
				}); err != nil {
					g.Logger().WarnContext(ctx, "appending gemini finish reason failed",
						"model", g.spec.Model,
						"reason", string(reason),
						"error", err,
					)
					return err
				}
			}
			return nil
		}

		if nonStreaming {
			resp, err := client.Models.GenerateContent(ctx, g.spec.Model, contents, config)
			if err != nil {
				g.Logger().WarnContext(ctx, "gemini non-streaming call failed",
					"model", g.spec.Model,
					"error", err,
				)
				g.recordEvent("api_error", fmt.Sprintf("gemini non-streaming API call failed: %v", err))
				return ret, wrap(err)
			}
			g.Logger().InfoContext(ctx, "gemini non-streaming response received",
				"model", g.spec.Model,
				"candidates", len(resp.Candidates),
			)
			if err := handleResponse(resp); err != nil {
				// Return newState (not ret) to preserve partial output
				// appended before the error. See TheoryOfGenerateRetry.
				return newState, err
			}

		} else {
			for msg, err := range client.Models.GenerateContentStream(ctx, g.spec.Model, contents, config) {
				if err != nil {
					if errors.Is(err, io.EOF) {
						break
					}
					g.Logger().WarnContext(ctx, "gemini streaming call failed",
						"model", g.spec.Model,
						"error", err,
					)
					g.recordEvent("api_error", fmt.Sprintf("gemini streaming API call failed: %v", err))
					// Return newState (not ret) to preserve partial output
					// appended before the error. See TheoryOfGenerateRetry.
					return newState, wrap(err)
				}
				if err := handleResponse(msg); err != nil {
					// Return newState (not ret) to preserve partial output
					// appended before the error. See TheoryOfGenerateRetry.
					return newState, err
				}
			}
		}

		if lastUsage != nil {
			finalizeUsage(lastUsage)
			var err error
			if newState, err = newState.AppendContent(&Content{
				Role:  RoleLog,
				Parts: []Part{*lastUsage},
			}); err != nil {
				// Return newState (not ret) to preserve partial output
				// appended before the error. See TheoryOfGenerateRetry.
				g.Logger().WarnContext(ctx, "appending gemini usage failed",
					"model", g.spec.Model,
					"error", err,
				)
				return newState, err
			}
			lastUsage = nil
		}

		if !hasContent {
			if terminalReason != "" {
				g.Logger().WarnContext(ctx, "gemini returned no output",
					"model", g.spec.Model,
					"finish_reason", terminalReason,
				)
				g.recordEvent("api_error", fmt.Sprintf("gemini terminal finish reason: %s", terminalReason))
				return ret, fmt.Errorf("terminal finish reason: %s", terminalReason)
			}
			g.Logger().WarnContext(ctx, "gemini returned no output",
				"model", g.spec.Model,
			)
			g.recordEvent("api_error", "gemini returned no output")
			// no output
			return ret, fmt.Errorf("no output")
		}

		return newState, nil
	})
	if err != nil {
		g.Logger().WarnContext(ctx, "gemini generate failed",
			"model", g.spec.Model,
			"error", err,
		)
		return ret, err
	}

	if ret, err = ret.Flush(); err != nil {
		g.Logger().WarnContext(ctx, "flushing gemini state failed",
			"error", err,
		)
		return ret, err
	}

	g.Logger().InfoContext(ctx, "gemini generate done",
		"model", g.spec.Model,
		"content_count", CountContents(ret),
	)

	return ret, nil
}

const TheoryOfRetry = `
Retry with exponential backoff handles transient API failures — rate limits,
server errors, and transport faults (see TheoryOfTransientTransportErrors) —
by waiting progressively longer between attempts. Every generator
implementation wraps its API call in Retrier.Do (see TheoryOfGenerateRetry),
so one retry mechanism serves every provider and no outer layer retries a
request again. After exhausting all retries, ErrRetryable is stripped from
the returned error, so an exhausted failure is not classified as retryable a
second time.

Retrier carries this logic as a Go 1.27 generic method: Do is generic over
the result type, so one dscope-provided value serves every caller, and
callers pass only the runtime values (context and the function). The initial
backoff duration belongs to the Retrier value: the scope provider sets a
meaningful delay, while a hand-built value without one retries without
waiting — the shape tests want. Callers may override the initial backoff at
the call site.

A retried call whose result is a generator state discards the failed
attempt: Do rolls the file store bound to the returned state back to that
state's version before the next attempt, so a change block the failed
attempt applied while streaming does not leak into the retry (see
changes.TheoryOfFileStoreBinding).
`

// Retrier carries the retry dependencies — the logger and the interaction
// event recorder — and the initial backoff duration, bound from the dscope
// scope at provider resolution time. Its Do method is generic over the
// result type, so the same retry logic serves every caller; every generator
// implementation wraps its API call in Do. Callers pass only the runtime
// values. See TheoryOfRetry.
type Retrier struct {
	logger         logs.Logger
	eventRecorder  EventRecorder
	initialBackoff time.Duration
}

// Retrier provider: binds the logger and the interaction event recorder from
// the dscope scope, with a one-second initial backoff for production
// retries. See TheoryOfRetry and TheoryOfEventRecorder.
func (Module) Retrier(
	logger logs.Logger,
	eventRecorder EventRecorder,
) Retrier {
	return Retrier{
		logger:         logger,
		eventRecorder:  eventRecorder,
		initialBackoff: time.Second,
	}
}

// Do runs fn with retry and exponential backoff. The result type is
// inferred from fn, so the method is called without explicit
// instantiation. After exhausting all retries, ErrRetryable is stripped
// from the returned error. When the result is a generator state, the
// failed attempt is discarded: the file store bound to that state is
// rolled back before the next attempt. See TheoryOfRetry and
// changes.TheoryOfFileStoreBinding.
func (r Retrier) Do[T any](
	ctx context.Context,
	fn func() (T, error),
	backoff ...time.Duration,
) (ret T, err error) {
	const maxRetries = 10
	initialBackoff := r.initialBackoff
	if len(backoff) > 0 {
		initialBackoff = backoff[0]
	}

	for i := range maxRetries {
		attempt := i + 1
		r.logger.InfoContext(ctx, "retry attempt",
			"attempt", attempt,
			"max_attempts", maxRetries,
			"initial_backoff", initialBackoff,
		)
		ret, err = fn()
		if err == nil {
			r.logger.InfoContext(ctx, "retry attempt succeeded",
				"attempt", attempt,
				"max_attempts", maxRetries,
			)
			return
		}
		if isRetryable(err) {
			// The failed attempt's state is discarded: the next attempt
			// runs again from the original input state. Roll the file
			// store bound to the returned state back to that state's
			// version, so a change block the failed attempt applied
			// while streaming is dropped instead of being re-applied by
			// the retry. A result that is not a generator state (any
			// other caller) leaves this a no-op. See TheoryOfRetry and
			// changes.TheoryOfFileStoreBinding.
			if state, ok := any(ret).(State); ok {
				rollbackBoundFileStore(state)
			}
			delay := initialBackoff * time.Duration(1<<i)
			r.logger.WarnContext(ctx, "retry",
				"attempt", attempt,
				"max_attempts", maxRetries,
				"delay", delay,
				"error", err,
			)
			// Each retryable API error is recorded so the interaction
			// transcript shows the raw API errors even when a later
			// attempt succeeds. The recorder is bound at provider
			// resolution. See generators.TheoryOfEventRecorder.
			if r.eventRecorder != nil && r.eventRecorder.Enabled() {
				r.eventRecorder.Event("api_error", fmt.Sprintf("retryable API error (attempt %d/%d): %v", attempt, maxRetries, err))
			}
			select {
			case <-ctx.Done():
				r.logger.WarnContext(ctx, "retry aborted",
					"attempt", attempt,
					"error", ctx.Err(),
				)
				err = ctx.Err()
				return
			case <-time.After(delay):
			}
			continue
		}
		r.logger.InfoContext(ctx, "non-retryable error",
			"attempt", attempt,
			"error", err,
		)
		return ret, err
	}

	// All retries exhausted. Strip ErrRetryable from the returned error, so
	// an exhausted failure is not classified as retryable a second time.
	// See TheoryOfRetry.
	if errors.Is(err, ErrRetryable) {
		r.logger.WarnContext(ctx, "retries exhausted",
			"attempts", maxRetries,
			"error", err,
		)
		if r.eventRecorder != nil && r.eventRecorder.Enabled() {
			r.eventRecorder.Event("api_error", fmt.Sprintf("API retry exhausted after %d attempts: %v", maxRetries, err))
		}
		err = fmt.Errorf("retry exhausted after %d attempts: %v", maxRetries, err)
	}
	return
}

func isRetryable(err error) bool {
	if errors.Is(err, ErrRetryable) {
		return true
	}
	var apiErr *genai.APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == 429 || apiErr.Code == 503 || apiErr.Code == 500 {
			return true
		}
	}
	if isTransientTransportError(err) {
		return true
	}
	return false
}

type GetGeminiClient = func(ctx context.Context, key string) (*genai.Client, error)

func (Module) GetGeminiClient(
	httpClient nets.HTTPClient,
	apiKey GoogleAPIKey,
) GetGeminiClient {
	var clients sync.Map // key -> *genai.Client
	return func(ctx context.Context, key string) (*genai.Client, error) {
		key = firstNonZero(
			key,
			string(apiKey),
		)

		if v, ok := clients.Load(key); ok {
			return v.(*genai.Client), nil
		}

		client, err := genai.NewClient(ctx, &genai.ClientConfig{
			APIKey:     key,
			Backend:    genai.BackendGeminiAPI,
			HTTPClient: httpClient.Client,
		})
		if err != nil {
			return nil, err
		}

		v, _ := clients.LoadOrStore(key, client)
		return v.(*genai.Client), nil
	}
}

type NewGemini func(spec Spec) Gemini

func (Module) NewGemini(
	inject dscope.InjectStruct,
) NewGemini {
	return func(spec Spec) Gemini {
		ret := Gemini{
			spec: spec,
		}
		inject(&ret)
		return ret
	}
}
