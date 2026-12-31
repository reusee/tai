package generators

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/debugs"
	"github.com/reusee/tai/logs"
	"github.com/reusee/tai/nets"
)

type OpenAI struct {
	spec   Spec
	apiKey string
	client nets.HTTPClient

	Count                dscope.Inject[BPETokenCounter]
	TokenCounterOverride TokenCounter
	Logger               dscope.Inject[logs.Logger]
	Tap                  dscope.Inject[debugs.Tap]
	Effort               dscope.Inject[EffortFlag]
	TemperatureFlag      dscope.Inject[TemperatureFlag]
	Debug                dscope.Inject[DebugOpenAI]
	TapFlag              dscope.Inject[TapOpenAI]
	FuncDecls            dscope.Inject[FuncDecls]
	EventRecorder        dscope.Inject[EventRecorder]
	Retrier              dscope.Inject[Retrier]
}

var _ Generator = new(OpenAI)

func (o *OpenAI) Spec() Spec {
	return o.spec
}

// recordEvent records an API-level event (api_error) in the
// scope's generators.EventSink: the per-scope EventSink is the default
// EventRecorder, injected as a dscope dependency when the generator is
// constructed, and the generation loop drains the sink after each round,
// recording every buffered event as a session-tree event node. See
// generators.TheoryOfEventRecorder.
func (o *OpenAI) recordEvent(typ string, detail string) {
	if rec := o.EventRecorder(); rec != nil && rec.Enabled() {
		rec.Event(typ, detail)
	}
}

func (o *OpenAI) CountTokens(text string) (int, error) {
	if o.TokenCounterOverride != nil {
		return o.TokenCounterOverride(text)
	}
	return o.Count()(text)
}

func (o *OpenAI) Generate(ctx context.Context, state State, options *GenerateOptions) (ret State, err error) {
	ret = state

	o.Logger().InfoContext(ctx, "openai generate start",
		"name", o.spec.Name,
		"model", o.spec.Model,
		"base_url", o.spec.BaseURL,
		"api_key_set", o.apiKey != "",
	)

	preservedThinking := o.spec.PreservedThinking != nil && *o.spec.PreservedThinking
	messages, err := stateToOpenAIMessages(ret, preservedThinking)
	if err != nil {
		o.Logger().WarnContext(ctx, "building openai messages failed",
			"model", o.spec.Model,
			"error", err,
		)
		return nil, err
	}
	o.Logger().InfoContext(ctx, "openai messages built",
		"model", o.spec.Model,
		"messages", len(messages),
		"preserved_thinking", preservedThinking,
	)

	var tools []Tool

	if o.spec.DisableTools == nil || !*o.spec.DisableTools {
		// Collect all function declarations from state and config into a single
		// slice, then sort globally by name. Global sorting maximizes prefix
		// cache reuse: adding a function from any source inserts it at its
		// natural alphabetical position, shifting only the functions that follow.
		// See TheoryOfPrefixCaching for rationale.
		var allFuncs []FuncDecl
		for fn := range ret.Functions() {
			allFuncs = append(allFuncs, fn.Decl)
		}
		allFuncs = append(allFuncs, o.FuncDecls()...)
		sort.SliceStable(allFuncs, func(i, j int) bool {
			return allFuncs[i].Name < allFuncs[j].Name
		})
		for _, fn := range allFuncs {
			tools = append(tools, fn.ToOpenAI())
		}
		o.Logger().InfoContext(ctx, "openai tools collected",
			"functions", len(allFuncs),
			"tools", len(tools),
		)
	} else {
		o.Logger().InfoContext(ctx, "openai tools disabled")
	}

	// Use pointer types so that nil (not specified) is omitted from the
	// request JSON, while an explicit 0 is still encoded.
	var temperature *float32
	if o.spec.Temperature != nil {
		t := *o.spec.Temperature
		temperature = &t
	}
	if flag := o.TemperatureFlag(); flag.Value != nil {
		if o.spec.Temperature == nil || *flag.Value != *o.spec.Temperature {
			o.Logger().WarnContext(ctx, "temperature override",
				"spec_temperature", o.spec.Temperature,
				"actual_temperature", *flag.Value,
			)
		}
		temperature = flag.Value
	}

	if o.Debug() {
		jsonText, err := json.Marshal(messages)
		if err != nil {
			return nil, err
		}
		o.Logger().InfoContext(ctx, "open ai messages to send",
			"messages", jsonText,
		)
	}

	if o.TapFlag() {
		o.Tap()(ctx, "before CreateChatCompletionStream", map[string]any{
			"messages": messages,
			"spec":     o.spec,
			"tools":    tools,
		})
	}

	nonStreaming := false
	if options != nil && options.NonStreaming {
		nonStreaming = true
	}

	o.Logger().InfoContext(ctx, "generating",
		"name", o.spec.Name,
		"model", o.spec.Model,
		"effort", o.spec.ReasoningEffort,
		"non_streaming", nonStreaming,
	)

	// Use pointer type so that nil (not specified) is omitted from the
	// request JSON, while an explicit 0 is still encoded.
	var maxCompletionTokens *int
	if o.spec.MaxGenerateTokens != nil {
		n := *o.spec.MaxGenerateTokens
		maxCompletionTokens = &n
	}
	if options != nil && options.MaxGenerateTokens != nil {
		n := *options.MaxGenerateTokens
		if maxCompletionTokens == nil || n < *maxCompletionTokens {
			maxCompletionTokens = &n
		}
	}

	req := ChatCompletionRequest{
		Model:               o.spec.Model,
		Messages:            messages,
		Stream:              !nonStreaming,
		MaxCompletionTokens: maxCompletionTokens,
		Temperature:         temperature,
	}
	if o.spec.Provider != nil {
		req.Provider = o.spec.Provider
	}
	if preservedThinking {
		// Forward the preserved-thinking flag to the chat template so the
		// server keeps reasoning content across turns. See TheoryOfSpec.
		req.ChatTemplateKwargs = map[string]any{"preserve_thinking": true}
	}
	reasoningEffort := o.spec.ReasoningEffort
	if flagEffort := string(o.Effort()); flagEffort != "" {
		if flagEffort != reasoningEffort {
			o.Logger().WarnContext(ctx, "effort override",
				"spec_effort", reasoningEffort,
				"actual_effort", flagEffort,
			)
		}
		reasoningEffort = flagEffort
	}
	if reasoningEffort != "" {
		req.ReasoningEffort = reasoningEffort
	}

	if !nonStreaming {
		req.StreamOptions = &StreamOptions{IncludeUsage: true}
	}

	if o.spec.DisableTools == nil || !*o.spec.DisableTools {
		req.Tools = tools
	}

	if o.spec.IsOpenRouter != nil && *o.spec.IsOpenRouter && (req.ReasoningEffort != "" || o.spec.MaxThinkingTokens != nil) {
		req.Reasoning = &Reasoning{}
		if req.ReasoningEffort != "" {
			req.Reasoning.Effort = req.ReasoningEffort
			req.ReasoningEffort = ""
		}
		if o.spec.MaxThinkingTokens != nil {
			req.Reasoning.MaxTokens = *o.spec.MaxThinkingTokens
		}
	}

	if options != nil && options.ResponseSchema != nil {
		req.ResponseFormat = &ResponseFormat{
			Type: "json_schema",
			JSONSchema: &JSONSchema{
				Name:   "response",
				Strict: true,
				Schema: options.ResponseSchema.ToOpenAI(),
			},
		}
	}

	var temperatureValue float32
	if temperature != nil {
		temperatureValue = *temperature
	}
	var maxCompletionTokensValue int
	if maxCompletionTokens != nil {
		maxCompletionTokensValue = *maxCompletionTokens
	}
	o.Logger().InfoContext(ctx, "openai request parameters",
		"model", o.spec.Model,
		"stream", !nonStreaming,
		"messages", len(req.Messages),
		"tools", len(req.Tools),
		"max_completion_tokens", maxCompletionTokensValue,
		"max_completion_tokens_set", maxCompletionTokens != nil,
		"temperature", temperatureValue,
		"temperature_set", temperature != nil,
		"reasoning_effort", req.ReasoningEffort,
		"open_router_reasoning", req.Reasoning != nil,
		"provider", req.Provider != nil,
		"response_format", req.ResponseFormat != nil,
		"preserved_thinking", preservedThinking,
	)

	bodyBytes, err := json.Marshal(req)
	if err != nil {
		o.Logger().WarnContext(ctx, "marshalling openai request failed",
			"model", o.spec.Model,
			"error", err,
		)
		return nil, err
	}
	o.Logger().InfoContext(ctx, "openai request built",
		"model", o.spec.Model,
		"body_bytes", len(bodyBytes),
	)

	// Trim a trailing slash from BaseURL so both "http://host" and
	// "http://host/" produce the same request path. A trailing slash
	// would otherwise yield "//chat/completions", which many providers
	// reject. The trim is applied once here so both URL branches below
	// share it.
	baseURL := strings.TrimSuffix(o.spec.BaseURL, "/")

	url := baseURL + "/chat/completions"
	if o.spec.IsAzure != nil && *o.spec.IsAzure {
		url = fmt.Sprintf("%s/openai/deployments/%s/chat/completions?api-version=%s",
			baseURL,
			o.spec.Model,
			o.spec.APIVersion,
		)
	}

	// Select HTTP client based on NoProxy flag
	client := o.client
	if o.spec.NoProxy != nil && *o.spec.NoProxy {
		client = nets.HTTPClient{
			Client: &http.Client{
				Transport: &http.Transport{
					DialContext: (&net.Dialer{}).DialContext,
				},
			},
		}
	}

	// Each attempt builds its own request with a fresh body reader: the
	// reader is consumed by one send, so a retry needs a new one.
	// Retrier.Do retries the transient faults the shared classification
	// recognizes; the generate phase itself does not retry. See
	// TheoryOfRetry and TheoryOfGenerateRetry.
	ret, err = o.Retrier().Do(ctx, func() (newState State, err error) {
		newState = ret

		httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
		if err != nil {
			o.Logger().WarnContext(ctx, "creating openai http request failed",
				"model", o.spec.Model,
				"url", url,
				"error", err,
			)
			return newState, err
		}
		if o.spec.IsAzure != nil && *o.spec.IsAzure {
			httpReq.Header.Set("api-key", o.apiKey)
		} else {
			httpReq.Header.Set("Authorization", "Bearer "+o.apiKey)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if !nonStreaming {
			httpReq.Header.Set("Accept", "text/event-stream")
		}

		o.Logger().InfoContext(ctx, "sending openai request",
			"model", o.spec.Model,
			"url", url,
			"stream", !nonStreaming,
			"no_proxy", o.spec.NoProxy != nil && *o.spec.NoProxy,
			"azure", o.spec.IsAzure != nil && *o.spec.IsAzure,
			"body_bytes", len(bodyBytes),
		)

		// Request timing: TotalDuration spans from sending the request to
		// the end of the response, measured for both streaming and
		// non-streaming requests, so every measured request reports a
		// speed. TimeToFirstToken spans from sending the request to the
		// arrival of the first streamed output content part (body text or
		// reasoning thought); the non-streaming path never calls
		// markFirstToken, so no ttft is reported there.
		// See TheoryOfUsageTiming.
		requestStarted := time.Now()
		var firstTokenAt time.Time
		markFirstToken := func(contents []*Content) {
			if firstTokenAt.IsZero() {
				for _, content := range contents {
					if content != nil && len(content.Parts) > 0 {
						firstTokenAt = time.Now()
						break
					}
				}
			}
		}
		finalizeUsage := func(usage *Usage) {
			if usage == nil {
				return
			}
			usage.TotalDuration = time.Since(requestStarted)
			if !firstTokenAt.IsZero() {
				usage.TimeToFirstToken = firstTokenAt.Sub(requestStarted)
			}
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			o.Logger().WarnContext(ctx, "openai request failed",
				"model", o.spec.Model,
				"url", url,
				"error", err,
			)
			o.recordEvent("api_error", fmt.Sprintf("openai request failed: %v", err))
			return newState, OpenAIError{
				Err:     err,
				Request: req,
			}
		}
		defer resp.Body.Close()

		o.Logger().InfoContext(ctx, "openai response status",
			"model", o.spec.Model,
			"status", resp.StatusCode,
			"status_text", resp.Status,
			"content_type", resp.Header.Get("Content-Type"),
		)

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			statusMsg := fmt.Sprintf("openai http status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			o.Logger().WarnContext(ctx, "openai http status",
				"model", o.spec.Model,
				"status", resp.StatusCode,
				"body", strings.TrimSpace(string(body)),
			)
			var errResp ErrorResponse
			// Check both unmarshal failure and nil Error field: some providers
			// return valid JSON without an "error" field (e.g. {"message": "..."}),
			// which would leave errResp.Error nil and cause a panic on the next
			// line when setting HTTPStatusCode.
			if err := json.Unmarshal(body, &errResp); err != nil || errResp.Error == nil {
				err := fmt.Errorf("bad status: %d, body: %s", resp.StatusCode, string(body))
				o.recordEvent("api_error", statusMsg)
				if resp.StatusCode == http.StatusTooManyRequests {
					return newState, errors.Join(err, ErrRetryable)
				}
				return newState, OpenAIError{
					Err:     err,
					Request: req,
				}
			}

			errResp.Error.HTTPStatusCode = resp.StatusCode
			o.recordEvent("api_error", statusMsg)
			if resp.StatusCode == http.StatusTooManyRequests {
				return newState, errors.Join(errResp.Error, ErrRetryable)
			}
			return newState, OpenAIError{
				Err:     errResp.Error,
				Request: req,
			}
		}

		var lastUsage *OpenAIUsage
		handleUsage := func(u *OpenAIUsage) {
			if u != nil {
				lastUsage = u
			}
		}
		emitUsage := func() error {
			if lastUsage == nil {
				return nil
			}
			var usage Usage
			usage.Prompt.TokenCount = lastUsage.PromptTokens
			if lastUsage.PromptTokensDetails != nil {
				usage.Prompt.TokenCountCached = lastUsage.PromptTokensDetails.CachedTokens
			}
			usage.Candidates.TokenCount = lastUsage.CompletionTokens
			if lastUsage.CompletionTokensDetails != nil {
				usage.Candidates.TokenCount -= lastUsage.CompletionTokensDetails.ReasoningTokens
				usage.Thoughts.TokenCount = lastUsage.CompletionTokensDetails.ReasoningTokens
			}
			finalizeUsage(&usage)
			o.Logger().InfoContext(ctx, "openai usage",
				"model", o.spec.Model,
				"prompt", usage.Prompt.TokenCount,
				"cached", usage.Prompt.TokenCountCached,
				"completion", usage.Candidates.TokenCount,
				"thoughts", usage.Thoughts.TokenCount,
				"total_duration", usage.TotalDuration,
				"ttft", usage.TimeToFirstToken,
			)
			var err error
			if newState, err = newState.AppendContent(&Content{
				Role:  RoleLog,
				Parts: []Part{usage},
			}); err != nil {
				return err
			}
			lastUsage = nil
			return nil
		}

		if nonStreaming {
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				o.Logger().WarnContext(ctx, "reading openai non-streaming response failed",
					"model", o.spec.Model,
					"error", err,
				)
				o.recordEvent("api_error", fmt.Sprintf("openai non-streaming response read failed: %v", err))
				return newState, err
			}
			o.Logger().InfoContext(ctx, "openai non-streaming response received",
				"model", o.spec.Model,
				"body_bytes", len(body),
			)
			if o.Debug() {
				o.Logger().InfoContext(ctx, "OpenAI response",
					"body", string(body),
				)
			}
			var response ChatCompletionResponse
			if err := json.Unmarshal(body, &response); err != nil {
				o.Logger().WarnContext(ctx, "unmarshalling openai non-streaming response failed",
					"model", o.spec.Model,
					"error", err,
				)
				o.recordEvent("api_error", fmt.Sprintf("openai non-streaming unmarshal failed: %v", err))
				return newState, err
			}
			o.Logger().InfoContext(ctx, "openai non-streaming response parsed",
				"model", o.spec.Model,
				"choices", len(response.Choices),
				"usage", response.Usage != nil,
			)

			if response.Usage != nil {
				handleUsage(response.Usage)
				if err := emitUsage(); err != nil {
					return newState, err
				}
			}

			if len(response.Choices) > 0 {
				choice := response.Choices[0]
				msg := choice.Message
				role := Role(msg.Role)
				if role == "" || role == RoleAssistant {
					// An OpenAI-compatible provider may omit the role of a
					// choice message, and a response message is always the
					// model's. An empty role would break the state invariant
					// checked by AppendContent. See
					// TheoryOfGeminiResponseContent.
					role = RoleModel
				}
				content := &Content{
					Role: role,
				}
				reasoningContent := msg.ReasoningContent
				if reasoningContent == "" {
					reasoningContent = msg.Reasoning
				}
				if reasoningContent != "" {
					content.Parts = append(content.Parts, Thought(reasoningContent))
				}
				if contentStr, ok := msg.Content.(string); ok && contentStr != "" {
					content.Parts = append(content.Parts, Text(contentStr))
				}
				for _, call := range msg.ToolCalls {
					var arguments map[string]any
					if call.Function.Arguments != "" {
						if err := json.Unmarshal([]byte(call.Function.Arguments), &arguments); err != nil {
							o.Logger().WarnContext(ctx, "unmarshalling openai tool call arguments failed",
								"model", o.spec.Model,
								"call", call.Function.Name,
								"error", err,
							)
							o.recordEvent("api_error", fmt.Sprintf("openai tool call arguments unmarshal failed: %v", err))
							return newState, err
						}
					}
					content.Parts = append(content.Parts, FuncCall{
						ID:        call.ID,
						Name:      call.Function.Name,
						Arguments: arguments,
					})
				}
				// A message that converts to no part carries no output; drop
				// it rather than record an empty content unit. See
				// TheoryOfGeminiResponseContent.
				if len(content.Parts) > 0 {
					if newState, err = newState.AppendContent(content); err != nil {
						o.Logger().WarnContext(ctx, "appending openai content failed",
							"model", o.spec.Model,
							"role", string(content.Role),
							"parts", len(content.Parts),
							"error", err,
						)
						return newState, err
					}
				}

				if choice.FinishReason != "" {
					o.Logger().InfoContext(ctx, "openai finish reason",
						"model", o.spec.Model,
						"reason", choice.FinishReason,
					)
					if newState, err = newState.AppendContent(&Content{
						Role: RoleLog,
						Parts: []Part{
							FinishReason(choice.FinishReason),
						},
					}); err != nil {
						return newState, err
					}
					if choice.FinishReason == "error" {
						o.Logger().WarnContext(ctx, "openai finish reason error",
							"model", o.spec.Model,
							"reason", choice.FinishReason,
						)
						o.recordEvent("api_error", fmt.Sprintf("openai finish reason: %s", choice.FinishReason))
						return newState, errors.New(string(choice.FinishReason))
					}
				}
			}

		} else {
			parser := new(OpenAIParser)
			o.Logger().InfoContext(ctx, "openai streaming started",
				"model", o.spec.Model,
			)
			finish := func() error {
				if contents, err := parser.End(); err != nil {
					o.Logger().WarnContext(ctx, "openai stream parse end failed",
						"model", o.spec.Model,
						"error", err,
					)
					o.recordEvent("api_error", fmt.Sprintf("openai stream parse failed: %v", err))
					return err
				} else {
					markFirstToken(contents)
					for _, content := range contents {
						if o.Debug() {
							o.Logger().InfoContext(ctx, "OpenAI content",
								"details", content,
							)
						}
						if newState, err = newState.AppendContent(content); err != nil {
							return err
						}
					}
				}
				return nil
			}

			scanner := bufio.NewScanner(resp.Body)
			scanner.Buffer(nil, 1<<20)
			for scanner.Scan() {
				line := scanner.Text()
				if line == "" {
					continue
				}

				if strings.HasPrefix(line, "data: [DONE]") {
					o.Logger().DebugContext(ctx, "openai stream done marker received",
						"model", o.spec.Model,
					)
					break
				}

				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				data := line[6:]

				var streamResp ChatCompletionStreamResponse
				if err := json.Unmarshal([]byte(data), &streamResp); err != nil {
					o.Logger().WarnContext(ctx, "unmarshalling openai stream response failed",
						"model", o.spec.Model,
						"error", err,
					)
					o.recordEvent("api_error", fmt.Sprintf("openai stream unmarshal failed: %v", err))
					return newState, fmt.Errorf("error unmarshalling stream response: %w", err)
				}

				if o.Debug() {
					o.Logger().InfoContext(ctx, "OpenAI response",
						"details", streamResp,
					)
				}

				handleUsage(streamResp.Usage)

				if len(streamResp.Choices) == 0 {
					continue
				}

				newContents, err := parser.Input(streamResp.Choices[0].Delta)
				if err != nil {
					o.Logger().WarnContext(ctx, "parsing openai stream delta failed",
						"model", o.spec.Model,
						"error", err,
					)
					o.recordEvent("api_error", fmt.Sprintf("openai stream parse failed: %v", err))
					return newState, err
				}

				markFirstToken(newContents)

				for _, content := range newContents {
					if o.Debug() {
						o.Logger().InfoContext(ctx, "OpenAI content",
							"details", content,
						)
					}
					// Return newState to preserve partial state accumulated
					// during streaming. Returning nil would discard content
					// from previous successful AppendContent calls, losing
					// all streamed content received before the error.
					if newState, err = newState.AppendContent(content); err != nil {
						o.Logger().WarnContext(ctx, "appending openai content failed",
							"model", o.spec.Model,
							"error", err,
						)
						return newState, err
					}
				}

				if reason := streamResp.Choices[0].FinishReason; reason != "" {
					o.Logger().InfoContext(ctx, "openai finish reason",
						"model", o.spec.Model,
						"reason", reason,
					)
					if err := finish(); err != nil {
						return newState, err
					}
					if err := emitUsage(); err != nil {
						return newState, err
					}
					if newState, err = newState.AppendContent(&Content{
						Role: RoleLog,
						Parts: []Part{
							FinishReason(reason),
						},
					}); err != nil {
						return newState, err
					}
					if reason == "error" {
						o.Logger().WarnContext(ctx, "openai finish reason error",
							"model", o.spec.Model,
							"reason", reason,
						)
						o.recordEvent("api_error", fmt.Sprintf("openai finish reason: %s", reason))
						return newState, errors.New(string(reason))
					}
				}

			}
			if err := scanner.Err(); err != nil {
				o.Logger().WarnContext(ctx, "reading openai stream failed",
					"model", o.spec.Model,
					"error", err,
				)
				o.recordEvent("api_error", fmt.Sprintf("openai stream read failed: %v", err))
				return newState, fmt.Errorf("error reading stream: %w", err)
			}

			if err := finish(); err != nil {
				return newState, err
			}
			if err := emitUsage(); err != nil {
				return newState, err
			}
		}

		return newState, nil
	})
	if err != nil {
		return ret, err
	}

	if ret, err = ret.Flush(); err != nil {
		o.Logger().WarnContext(ctx, "flushing openai state failed",
			"model", o.spec.Model,
			"error", err,
		)
		return ret, err
	}

	o.Logger().InfoContext(ctx, "openai generate done",
		"model", o.spec.Model,
		"content_count", CountContents(ret),
	)

	return ret, nil
}

func stateToOpenAIMessages(state State, preservedThinking bool) (messages []ChatCompletionMessage, err error) {
	if state.SystemPrompt() != "" {
		messages = append(messages, ChatCompletionMessage{
			Role:    string(RoleSystem),
			Content: state.SystemPrompt(),
		})
	}

	addText := func(role, text string) {
		if len(messages) > 0 && messages[len(messages)-1].Role == role {
			last := &messages[len(messages)-1]
			switch c := last.Content.(type) {
			case string:
				last.Content = c + text
			case []ChatMessagePart:
				last.Content = append(c, ChatMessagePart{
					Type: "text",
					Text: text,
				})
			case nil:
				last.Content = text
			default:
				panic("unexpected content type")
			}
		} else {
			messages = append(messages, ChatCompletionMessage{
				Role:    role,
				Content: text,
			})
		}
	}

	addMultiContentPart := func(role string, part ChatMessagePart) {
		if len(messages) > 0 && messages[len(messages)-1].Role == role && len(messages[len(messages)-1].ToolCalls) == 0 {
			last := &messages[len(messages)-1]
			switch c := last.Content.(type) {
			case string:
				last.Content = []ChatMessagePart{
					{Type: "text", Text: c},
					part,
				}
			case []ChatMessagePart:
				last.Content = append(c, part)
			case nil:
				last.Content = []ChatMessagePart{part}
			default:
				panic("unexpected content type")
			}
		} else {
			messages = append(messages, ChatCompletionMessage{
				Role:    role,
				Content: []ChatMessagePart{part},
			})
		}
	}

	for content := range state.Contents() {
		// Skip log and system content to prevent internal metadata (Usage,
		// FinishReason, Error) from being sent to the API. This also preserves
		// prefix cache stability: log messages interspersed with conversation
		// messages would shift the position of cached content.
		if content.Role == RoleLog || content.Role == RoleSystem {
			continue
		}
		role := string(content.Role)
		if role == string(RoleModel) {
			role = string(RoleAssistant)
		}
		for _, part := range content.Parts {
			switch part := part.(type) {
			case Text:
				if len(part) == 0 {
					continue
				}
				addText(role, string(part))
			case Thought:
				// Thoughts are only sent to the server when PreservedThinking
				// is enabled. By default, reasoning content is stripped from
				// outgoing requests to avoid sending it back to the model.
				if !preservedThinking {
					continue
				}
				if role == string(RoleAssistant) {
					if len(messages) > 0 && messages[len(messages)-1].Role == role {
						messages[len(messages)-1].ReasoningContent += string(part)
					} else {
						messages = append(messages, ChatCompletionMessage{
							Role:             role,
							ReasoningContent: string(part),
						})
					}
				}
			case FileURL:
				if len(part) == 0 {
					continue
				}
				imgPart := ChatMessagePart{
					Type: "image_url",
					ImageURL: &ChatMessageImageURL{
						URL: string(part),
					},
				}
				addMultiContentPart(role, imgPart)
			case FileContent:
				if isTextMIMEType(part.MimeType) {
					addText(role, string(part.Content))
					continue
				}
				dataURL := fmt.Sprintf("data:%s;base64,%s",
					part.MimeType,
					base64.StdEncoding.EncodeToString(part.Content),
				)
				msgPart := ChatMessagePart{
					Type: "image_url",
					ImageURL: &ChatMessageImageURL{
						URL: dataURL,
					},
				}
				addMultiContentPart(role, msgPart)
			case FuncCall:
				argsBytes, err := json.Marshal(part.Arguments)
				if err != nil {
					return nil, err
				}
				toolCall := ToolCall{
					ID:   part.ID,
					Type: "function",
					Function: FunctionCall{
						Name:      part.Name,
						Arguments: string(argsBytes),
					},
				}
				if len(messages) > 0 && messages[len(messages)-1].Role == "assistant" {
					messages[len(messages)-1].ToolCalls = append(messages[len(messages)-1].ToolCalls, toolCall)
				} else {
					messages = append(messages, ChatCompletionMessage{
						Role:      "assistant",
						ToolCalls: []ToolCall{toolCall},
					})
				}
			case CallResult:
				resultsBytes, err := json.Marshal(part.Results)
				if err != nil {
					return nil, err
				}
				messages = append(messages, ChatCompletionMessage{
					Role:       "tool",
					ToolCallID: part.ID,
					Content:    string(resultsBytes),
				})
			}
		}
	}

	return
}

type NewOpenAI func(spec Spec, apiKey string) *OpenAI

func (Module) NewOpenAI(
	inject dscope.InjectStruct,
	client nets.HTTPClient,
) NewOpenAI {
	return func(spec Spec, apiKey string) *OpenAI {
		ret := &OpenAI{
			spec:   spec,
			client: client,
			apiKey: apiKey,
		}
		inject(&ret)
		return ret
	}
}

type ChatCompletionRequest struct {
	Model               string                  `json:"model"`
	Messages            []ChatCompletionMessage `json:"messages"`
	Stream              bool                    `json:"stream"`
	StreamOptions       *StreamOptions          `json:"stream_options,omitempty"`
	ReasoningEffort     string                  `json:"reasoning_effort,omitempty"`
	Reasoning           *Reasoning              `json:"reasoning,omitempty"`
	MaxCompletionTokens *int                    `json:"max_completion_tokens,omitempty"`
	Temperature         *float32                `json:"temperature,omitempty"`
	Tools               []Tool                  `json:"tools,omitempty"`
	Provider            *Provider               `json:"provider,omitempty"`
	ResponseFormat      *ResponseFormat         `json:"response_format,omitempty"`
	// ChatTemplateKwargs carries provider-specific chat template
	// variables, such as preserve_thinking. It is omitted when unset.
	// See TheoryOfSpec.
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
}

type ResponseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *JSONSchema `json:"json_schema,omitempty"`
}

type JSONSchema struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Strict      bool   `json:"strict,omitempty"`
	Schema      any    `json:"schema"`
}

type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

type Reasoning struct {
	Effort    string `json:"effort,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Exclude   bool   `json:"exclude,omitempty"`
	Enabled   bool   `json:"enabled,omitempty"`
}

type ChatCompletionMessage struct {
	Role             string     `json:"role"`
	Content          any        `json:"content,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	Reasoning        string     `json:"reasoning,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

// UnmarshalJSON normalizes the message content: array content parts
// (e.g., [{"type":"text","text":"..."}]) are reduced to a single text
// string so consumers can treat Content uniformly as a string. Some
// providers return content parts in non-streaming responses; without
// this normalization the text output would be silently dropped.
func (m *ChatCompletionMessage) UnmarshalJSON(data []byte) error {
	type alias ChatCompletionMessage
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*m = ChatCompletionMessage(a)
	if content, ok := m.Content.([]any); ok {
		var sb strings.Builder
		for _, item := range content {
			if part, ok := item.(map[string]any); ok {
				if typ, _ := part["type"].(string); typ == "text" {
					if text, _ := part["text"].(string); text != "" {
						sb.WriteString(text)
					}
				}
			}
		}
		if sb.Len() > 0 {
			m.Content = sb.String()
		} else {
			m.Content = nil
		}
	}
	return nil
}

type ChatMessagePart struct {
	Type     string               `json:"type"`
	Text     string               `json:"text,omitempty"`
	ImageURL *ChatMessageImageURL `json:"image_url,omitempty"`
}

type ChatMessageImageURL struct {
	URL string `json:"url"`
}

type Tool struct {
	Type     string              `json:"type"`
	Function *FunctionDefinition `json:"function,omitempty"`
}

type FunctionDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Strict      bool   `json:"strict,omitempty"`
	Parameters  any    `json:"parameters"`
}

type ToolCall struct {
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type ChatCompletionStreamResponse struct {
	Choices []ChatCompletionStreamChoice `json:"choices"`
	Usage   *OpenAIUsage                 `json:"usage,omitempty"`
}

type ChatCompletionResponse struct {
	Choices []ChatCompletionChoice `json:"choices"`
	Usage   *OpenAIUsage           `json:"usage,omitempty"`
}

type ChatCompletionChoice struct {
	Message      ChatCompletionMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type OpenAIUsage struct {
	PromptTokens            int                      `json:"prompt_tokens"`
	CompletionTokens        int                      `json:"completion_tokens"`
	TotalTokens             int                      `json:"total_tokens"`
	PromptTokensDetails     *PromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *CompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

type ChatCompletionStreamChoice struct {
	Delta        ChatCompletionStreamChoiceDelta `json:"delta"`
	FinishReason string                          `json:"finish_reason"`
}

type ChatCompletionStreamChoiceDelta struct {
	Content          string     `json:"content,omitempty"`
	Role             string     `json:"role,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	Reasoning        string     `json:"reasoning,omitempty"`
}

type ErrorResponse struct {
	Error *APIError `json:"error,omitempty"`
}

type APIError struct {
	Code           any     `json:"code,omitempty"`
	Message        string  `json:"message,omitempty"`
	Param          *string `json:"param,omitempty"`
	Type           string  `json:"type,omitempty"`
	HTTPStatusCode int     `json:"-"`
}

type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type CompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

func (e *APIError) Error() string {
	return e.Message
}
