package generators

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/nets"
	"google.golang.org/genai"
)

func TestGemini(t *testing.T) {
	t.Skip()
	testGenerator(t, func(
		newGemini NewGemini,
	) Generator {
		generator := newGemini(Spec{
			Model:             "models/gemini-flash-latest",
			MaxTokens:         1 * M,
			MaxGenerateTokens: new(64 * K),
			Temperature:       new(float32(0.1)),
			DisableSearch:     new(true),
		})
		return generator
	})
}

func TestGeminiListModels(t *testing.T) {
	t.Skip()
	scope := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() nets.ProxyAddr {
			return nets.ProxyAddr(os.Getenv("TAI_TEST_PROXY"))
		},
	)
	httpClient := scope.Get[nets.HTTPClient]()
	apiKey := scope.Get[GoogleAPIKey]()
	ctx := t.Context()

	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:     string(apiKey),
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: httpClient.Client,
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.Models.List(ctx, &genai.ListModelsConfig{
		PageSize: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range resp.Items {
		_ = model
	}
}

type geminiMockTransport struct {
	body string
}

func (t *geminiMockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
		},
		Body: io.NopCloser(strings.NewReader(t.body)),
	}, nil
}

func TestGeminiStreamingPreservesPartialState(t *testing.T) {
	// Create mock SSE responses in Gemini format. Each data line is a
	// GenerateContentResponse JSON object with a candidate containing text.
	chunk1, _ := json.Marshal(map[string]any{
		"candidates": []map[string]any{
			{
				"content": map[string]any{
					"role": "model",
					"parts": []map[string]any{
						{"text": strings.Repeat("a", 100)},
					},
				},
			},
		},
	})
	chunk2, _ := json.Marshal(map[string]any{
		"candidates": []map[string]any{
			{
				"content": map[string]any{
					"role": "model",
					"parts": []map[string]any{
						{"text": strings.Repeat("b", 100)},
					},
				},
			},
		},
	})
	sseBody := fmt.Sprintf("data: %s\n\ndata: %s\n\n", chunk1, chunk2)

	mockTransport := &geminiMockTransport{body: sseBody}

	newGemini := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() nets.HTTPClient {
			return nets.HTTPClient{
				Client: &http.Client{Transport: mockTransport},
			}
		},
	).Get[NewGemini]()
	baseState := NewPrompts("", []*Content{
		{Role: RoleUser, Parts: []Part{Text("hi")}},
	})

	// errorAfterNState returns a new instance on each successful
	// AppendContent, preserving State immutability. maxCalls=1 allows
	// the first chunk's content to be appended; the second chunk's
	// AppendContent fails. The first chunk's content is in the returned
	// state when the error occurs.
	failingState := &errorAfterNState{
		State:    baseState,
		maxCalls: 1,
	}

	inputCount := CountContents(failingState)
	disableSearch := true
	disableTools := true
	gemini := newGemini(Spec{
		Model:         "test-model",
		APIKey:        "test-key",
		DisableSearch: &disableSearch,
		DisableTools:  &disableTools,
	})

	ret, err := gemini.Generate(context.Background(), failingState, nil)
	if err == nil {
		t.Fatal("expected error from failing AppendContent")
	}
	if ret == nil {
		t.Fatal("expected partial state to be preserved on error, got nil")
	}
	retCount := CountContents(ret)
	if retCount <= inputCount {
		t.Fatalf("expected partial state to have more content than input (%d > %d)", retCount, inputCount)
	}
	if got := CountContents(failingState); got != inputCount {
		t.Fatalf("Generate mutated the input state: %d contents, want %d", got, inputCount)
	}
}

func TestGeminiResponseContentWithoutRoleOrParts(t *testing.T) {
	helloChunk, _ := json.Marshal(map[string]any{
		"candidates": []map[string]any{
			{
				"content": map[string]any{
					"role": "model",
					"parts": []map[string]any{
						{"text": "hello"},
					},
				},
			},
		},
	})
	// A chunk whose content carries neither role nor parts; before the fix
	// it panicked in AppendContent with "empty role: &{Role: Parts: []}".
	emptyContentChunk := `{"candidates":[{"content":{}}]}`
	// A chunk that omits role but carries text; before the fix it panicked
	// with an empty role.
	rolelessChunk, _ := json.Marshal(map[string]any{
		"candidates": []map[string]any{
			{
				"content": map[string]any{
					"parts": []map[string]any{
						{"text": " world"},
					},
				},
			},
		},
	})
	// A thought chunk with no text carries only a thought signature.
	thoughtOnlyChunk := `{"candidates":[{"content":{"parts":[{"thought":true,"thoughtSignature":"c2ln"}]}}]}`
	finishChunk := `{"candidates":[{"finishReason":"STOP"}]}`
	sseBody := fmt.Sprintf(
		"data: %s\n\ndata: %s\n\ndata: %s\n\ndata: %s\n\ndata: %s\n\n",
		helloChunk,
		emptyContentChunk,
		rolelessChunk,
		thoughtOnlyChunk,
		finishChunk,
	)

	newGemini := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() nets.HTTPClient {
			return nets.HTTPClient{
				Client: &http.Client{Transport: &geminiMockTransport{body: sseBody}},
			}
		},
	).Get[NewGemini]()
	baseState := NewPrompts("", []*Content{
		{Role: RoleUser, Parts: []Part{Text("hi")}},
	})
	disableSearch := true
	disableTools := true
	gemini := newGemini(Spec{
		Model:         "test-model",
		APIKey:        "test-key",
		DisableSearch: &disableSearch,
		DisableTools:  &disableTools,
	})

	ret, err := gemini.Generate(context.Background(), baseState, nil)
	if err != nil {
		t.Fatal(err)
	}

	var text strings.Builder
	var modelContents int
	for content := range ret.Contents() {
		if content.Role == "" {
			t.Fatalf("content with empty role: %+v", content)
		}
		if content.Role != RoleModel {
			continue
		}
		modelContents++
		for _, part := range content.Parts {
			switch part := part.(type) {
			case Text:
				text.WriteString(string(part))
			case Thought:
				t.Fatalf("appended a thought part from a thought-only chunk: %+v", content)
			}
		}
	}
	if got := text.String(); got != "hello world" {
		t.Fatalf("got text %q, want %q", got, "hello world")
	}
	if modelContents != 1 {
		t.Fatalf("got %d model contents, want 1", modelContents)
	}
}
