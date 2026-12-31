package generators

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/nets"
)

// flakyTransport fails the first round trip with a closed connection and
// delegates every later one, so the generator's retry of a transport fault
// is observable.
type flakyTransport struct {
	transport http.RoundTripper
	calls     int
}

func (t *flakyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.calls++
	if t.calls == 1 {
		return nil, net.ErrClosed
	}
	return t.transport.RoundTrip(req)
}

// TestOpenAIRetriesTransientTransportError is the reproduction of the
// dropped-connection failure: a closed connection is transient, so the
// Retrier inside the generator sends the request again instead of ending
// the run. See TheoryOfGenerateRetry and TheoryOfTransientTransportErrors.
func TestOpenAIRetriesTransientTransportError(t *testing.T) {
	response := ChatCompletionResponse{
		Choices: []ChatCompletionChoice{
			{
				Message:      ChatCompletionMessage{Role: "assistant", Content: "ok"},
				FinishReason: "stop",
			},
		},
	}
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer server.Close()

	transport := &flakyTransport{transport: server.Client().Transport}

	newOpenAI := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() nets.HTTPClient {
			return nets.HTTPClient{Client: &http.Client{Transport: transport}}
		},
		// Retry without real-time delay. See TheoryOfRetry.
		func() Retrier {
			return Retrier{logger: discardLogger()}
		},
	).Get[NewOpenAI]()
	disableTools := true
	openai := newOpenAI(Spec{
		BaseURL:      server.URL,
		Model:        "test-model",
		DisableTools: &disableTools,
	}, "test-key")

	state := NewPrompts("", []*Content{
		{Role: RoleUser, Parts: []Part{Text("hi")}},
	})
	if _, err := openai.Generate(context.Background(), state, &GenerateOptions{
		NonStreaming: true,
	}); err != nil {
		t.Fatalf("a transient transport fault ended generation: %v", err)
	}
	if transport.calls != 2 {
		t.Fatalf("transport ran %d time(s), want 2", transport.calls)
	}
}
