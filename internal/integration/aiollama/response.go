package aiollama

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// ChatResponse is the non-streamed /api/chat response.
type ChatResponse struct {
	Model           string      `json:"model"`
	Message         ChatMessage `json:"message"`
	Done            bool        `json:"done"`
	DoneReason      string      `json:"done_reason"`
	PromptEvalCount int         `json:"prompt_eval_count"`
	EvalCount       int         `json:"eval_count"`
}

// AnalysisEnvelope is the structured AI output. It is displayed locally with
// limitations; recommendations are read-only verification checks, never
// mutations, and AI output never replaces local results.
type AnalysisEnvelope struct {
	Observed        []string `json:"observed"`
	Inference       []string `json:"inference"`
	Hypotheses      []string `json:"hypotheses"`
	Recommendations []string `json:"recommendations"`
	Confidence      string   `json:"confidence"`
	Limitations     []string `json:"limitations"`
}

// DecodeChatResponse parses the response body. It never downgrades to free text:
// a malformed body is an incompatibility error.
func DecodeChatResponse(body []byte) (ChatResponse, error) {
	var response ChatResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return ChatResponse{}, fmt.Errorf("%w: malformed chat response", ErrIncompatible)
	}
	return response, nil
}

// TestCode extracts the synthetic challenge code from a test response.
func (response ChatResponse) TestCode() (string, error) {
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(response.Message.Content), &payload); err != nil {
		return "", fmt.Errorf("%w: malformed test output", ErrIncompatible)
	}
	return payload.Code, nil
}

// Analysis parses the structured analysis envelope from the message content.
func (response ChatResponse) Analysis() (AnalysisEnvelope, error) {
	var envelope AnalysisEnvelope
	if err := json.Unmarshal([]byte(response.Message.Content), &envelope); err != nil {
		return AnalysisEnvelope{}, fmt.Errorf("%w: malformed analysis output", ErrIncompatible)
	}
	return envelope, nil
}

// NormalizeStatus maps an HTTP status to a distinct typed error. Authentication
// (401/403), rate limit (429) and a deactivated/missing model (404) are separate
// categories; other failures are incompatibility, never free text.
func NormalizeStatus(status int) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrAuth
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusNotFound:
		return ErrModelDeactivated
	default:
		return fmt.Errorf("%w: status %d", ErrIncompatible, status)
	}
}

// NormalizeDoneReason maps the generation stop reason. A refusal is distinct
// from a length/quota stop; neither is downgraded to free text.
func NormalizeDoneReason(reason string) error {
	switch reason {
	case "", "stop":
		return nil
	case "refusal":
		return ErrRefusal
	case "length":
		return ErrQuota
	default:
		return fmt.Errorf("%w: done_reason %q", ErrIncompatible, reason)
	}
}
