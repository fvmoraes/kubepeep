package aiollama

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// simulatedOllama serves the Ollama contract entirely on the loopback. No real
// network egress occurs; the adapter builds/decodes purely and the test drives
// the HTTP contract against this fake.
func simulatedOllama(t *testing.T, chatStatus int, chatBody string, captured *ChatRequest) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.5.7"})
	})
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": DefaultDescriptor.Model}}})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if captured != nil {
			_ = json.Unmarshal(body, captured)
		}
		w.WriteHeader(chatStatus)
		_, _ = w.Write([]byte(chatBody))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func postChat(t *testing.T, server *httptest.Server, request ChatRequest) ([]byte, int) {
	t.Helper()
	body, err := request.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post(server.URL+"/api/chat", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return payload, response.StatusCode
}

func TestSimulatedConnectionChallengeIsSyntheticAndNonStreaming(t *testing.T) {
	t.Parallel()
	var captured ChatRequest
	server := simulatedOllama(t, http.StatusOK, `{"model":"qwen3:8b","message":{"role":"assistant","content":"{\"code\":\"OK\"}"},"done":true,"done_reason":"stop"}`, &captured)
	// The simulated server endpoint must pass the loopback guard.
	if _, err := ParseEndpoint(server.URL); err != nil {
		t.Fatalf("simulated loopback endpoint must be accepted: %v", err)
	}
	request := BuildTestRequest(DefaultDescriptor)
	if request.Stream {
		t.Fatal("the adapter must never stream")
	}
	payload, status := postChat(t, server, request)
	if err := NormalizeStatus(status); err != nil {
		t.Fatal(err)
	}
	if captured.Stream || captured.Model != DefaultDescriptor.Model || captured.Options.NumCtx > DefaultDescriptor.NumCtx {
		t.Fatalf("request must be non-streaming with homologated context: %#v", captured)
	}
	// The challenge carries only the fixed test code, never real data.
	if !strings.Contains(captured.Messages[0].Content, "OK") || strings.Contains(captured.Messages[0].Content, "payments") {
		t.Fatalf("challenge must be synthetic: %#v", captured.Messages)
	}
	response, err := DecodeChatResponse(payload)
	if err != nil {
		t.Fatal(err)
	}
	code, err := response.TestCode()
	if err != nil || code != "OK" {
		t.Fatalf("test code must be OK: %q %v", code, err)
	}
}

func TestSimulatedAnalysisRequestIsAliasOnly(t *testing.T) {
	t.Parallel()
	preview, err := aiexport.BuildPreview([]diagnostic.Finding{
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Deployment", Namespace: "payments", Name: "api", UID: "uid-api"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical},
	})
	if err != nil {
		t.Fatal(err)
	}
	aliasPayload, _ := json.Marshal(preview)
	var captured ChatRequest
	server := simulatedOllama(t, http.StatusOK, `{"model":"qwen3:8b","message":{"role":"assistant","content":"{\"observed\":[\"ReplicasUnavailable\"],\"inference\":[],\"hypotheses\":[],\"recommendations\":[\"GetDeployment\"],\"confidence\":\"low\",\"limitations\":[\"alias-only\"]}"},"done":true,"done_reason":"stop"}`, &captured)
	request := BuildAnalysisRequest(DefaultDescriptor, aliasPayload)
	payload, status := postChat(t, server, request)
	if err := NormalizeStatus(status); err != nil {
		t.Fatal(err)
	}
	// The request body must carry no real identity.
	sent, _ := request.Marshal()
	for _, prohibited := range []string{"payments", "uid-api", "api"} {
		if strings.Contains(string(sent), prohibited) {
			t.Fatalf("analysis request leaked identity %q: %s", prohibited, sent)
		}
	}
	response, err := DecodeChatResponse(payload)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := response.Analysis()
	if err != nil || len(envelope.Observed) != 1 || envelope.Recommendations[0] != "GetDeployment" {
		t.Fatalf("analysis envelope must decode: %#v %v", envelope, err)
	}
}

func TestSimulatedVersionAndTags(t *testing.T) {
	t.Parallel()
	server := simulatedOllama(t, http.StatusOK, `{}`, nil)
	version, err := http.Get(server.URL + "/api/version")
	if err != nil {
		t.Fatal(err)
	}
	defer version.Body.Close()
	var versionBody map[string]string
	_ = json.NewDecoder(version.Body).Decode(&versionBody)
	if versionBody["version"] == "" {
		t.Fatal("version must be reported")
	}
	tags, err := http.Get(server.URL + "/api/tags")
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Body.Close()
	var tagsBody struct {
		Models []map[string]string `json:"models"`
	}
	_ = json.NewDecoder(tags.Body).Decode(&tagsBody)
	if len(tagsBody.Models) != 1 || tagsBody.Models[0]["name"] != DefaultDescriptor.Model {
		t.Fatalf("tags must list the homologated model: %#v", tagsBody.Models)
	}
}

func TestNormalizeStatusDistinctCategories(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusOK, nil},
		{http.StatusUnauthorized, ErrAuth},
		{http.StatusForbidden, ErrAuth},
		{http.StatusTooManyRequests, ErrRateLimited},
		{http.StatusNotFound, ErrModelDeactivated},
		{http.StatusInternalServerError, ErrIncompatible},
	}
	for _, tc := range cases {
		if got := NormalizeStatus(tc.status); !errors.Is(got, tc.want) {
			t.Fatalf("status %d: got %v want %v", tc.status, got, tc.want)
		}
	}
}

func TestNormalizeDoneReasonDistinctCategories(t *testing.T) {
	t.Parallel()
	if err := NormalizeDoneReason("stop"); err != nil {
		t.Fatalf("stop must be nil: %v", err)
	}
	if err := NormalizeDoneReason("refusal"); !errors.Is(err, ErrRefusal) {
		t.Fatalf("refusal must be ErrRefusal: %v", err)
	}
	if err := NormalizeDoneReason("length"); !errors.Is(err, ErrQuota) {
		t.Fatalf("length must be ErrQuota: %v", err)
	}
}

func TestDecodeRejectsMalformedWithoutFreeTextDowngrade(t *testing.T) {
	t.Parallel()
	if _, err := DecodeChatResponse([]byte("not json")); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("malformed body must be ErrIncompatible: %v", err)
	}
	response := ChatResponse{Message: ChatMessage{Content: "free text"}}
	if _, err := response.Analysis(); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("free-text content must not downgrade: %v", err)
	}
}
