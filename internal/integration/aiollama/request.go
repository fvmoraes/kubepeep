package aiollama

import (
	"encoding/json"
	"fmt"
)

// ChatMessage is one Ollama chat message.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatOptions are the typed generation options. num_ctx is validated against the
// homologated window before send (an insufficient context truncates silently).
type ChatOptions struct {
	NumCtx      int     `json:"num_ctx"`
	NumPredict  int     `json:"num_predict"`
	Temperature float64 `json:"temperature"`
}

// ChatRequest is the pure /api/chat request body. Stream is always false: the
// adapter never streams, and capability in the API does not enable streaming.
type ChatRequest struct {
	Model    string          `json:"model"`
	Messages []ChatMessage   `json:"messages"`
	Stream   bool            `json:"stream"`
	Format   json.RawMessage `json:"format,omitempty"`
	Options  ChatOptions     `json:"options"`
}

// testSchema is the fixed structured-output schema for the synthetic connection
// challenge. It classifies the test code OK and nothing else.
var testSchema = json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`)

// analysisSchema is the structured-output schema for the alias-only analysis
// envelope. The model separates observed facts, inference, hypotheses and
// read-only recommendations; it never produces free-form actions.
var analysisSchema = json.RawMessage(`{"type":"object","properties":{"observed":{"type":"array","items":{"type":"string"}},"inference":{"type":"array","items":{"type":"string"}},"hypotheses":{"type":"array","items":{"type":"string"}},"recommendations":{"type":"array","items":{"type":"string"}},"confidence":{"type":"string"},"limitations":{"type":"array","items":{"type":"string"}}},"required":["observed","inference","hypotheses","recommendations","confidence","limitations"]}`)

// BuildTestRequest builds the synthetic connection challenge. It sends only a
// fixed test code (OK), never selection, cluster, aliases, hostname or real
// data. Output is short and the cost is bounded by the descriptor.
func BuildTestRequest(descriptor Descriptor) ChatRequest {
	return ChatRequest{
		Model:    descriptor.Model,
		Messages: []ChatMessage{{Role: "user", Content: `Classify the test code OK. Respond with {"code":"OK"}.`}},
		Stream:   false,
		Format:   testSchema,
		Options:  ChatOptions{NumCtx: descriptor.NumCtx, NumPredict: 16, Temperature: 0},
	}
}

// BuildAnalysisRequest builds the analysis request from an already alias-only
// export payload (aiexport.Preview marshaled). The payload carries no real
// identity; the adapter never marshals a Kubernetes object. The system prompt
// constrains the model to the structured envelope and read-only recommendations.
func BuildAnalysisRequest(descriptor Descriptor, aliasOnlyPayload []byte) ChatRequest {
	return ChatRequest{
		Model: descriptor.Model,
		Messages: []ChatMessage{
			{Role: "system", Content: "You analyze minimized Kubernetes diagnostic findings represented only by ephemeral aliases and known codes. Separate observed facts, inference, hypotheses and read-only verification recommendations. Never invent identities, never propose mutations, never output free-form actions. Respond only with the structured JSON envelope."},
			{Role: "user", Content: string(aliasOnlyPayload)},
		},
		Stream:  false,
		Format:  analysisSchema,
		Options: ChatOptions{NumCtx: descriptor.NumCtx, NumPredict: descriptor.MaxOutputTokens, Temperature: 0},
	}
}

// Marshal serializes the request body. It is pure.
func (request ChatRequest) Marshal() ([]byte, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("aiollama: marshal request: %w", err)
	}
	return body, nil
}
