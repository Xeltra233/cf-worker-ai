package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

func writeCrossProtocolChatCompletion(response http.ResponseWriter) {
	_ = json.NewEncoder(response).Encode(map[string]any{
		"id": "private-upstream-chat-id", "model": testFullModel,
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]string{
				"role": "assistant", "content": "gateway-ok",
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]int{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
	})
}

func writeCrossProtocolChatStream(response http.ResponseWriter, split bool) {
	response.Header().Set("Content-Type", "text/event-stream")
	events := []any{
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "gateway-"}, "finish_reason": nil}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "stream-ok"}, "finish_reason": nil}}},
		map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}},
		map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 3, "total_tokens": 7}},
	}
	flusher := response.(http.Flusher)
	for _, event := range events {
		data, _ := json.Marshal(event)
		var encoded strings.Builder
		_ = sse.Encode(&encoded, sse.Event{Data: string(data)})
		fragment := encoded.String()
		if split && len(fragment) > 3 {
			first := len(fragment) / 3
			second := (len(fragment) * 2) / 3
			_, _ = io.WriteString(response, fragment[:first])
			flusher.Flush()
			_, _ = io.WriteString(response, fragment[first:second])
			flusher.Flush()
			_, _ = io.WriteString(response, fragment[second:])
			flusher.Flush()
		} else {
			_, _ = io.WriteString(response, fragment)
			flusher.Flush()
		}
	}
	_ = sse.Encode(response, sse.Event{Done: true})
	flusher.Flush()
}

func TestCrossProtocolPublicEndpointAndUpstreamPathMatrix(t *testing.T) {
	var catalogCalls atomic.Int64
	var chatCalls atomic.Int64
	var nativeResponsesCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/ai/models/search"):
			catalogCalls.Add(1)
			writeTestCatalog(response, testFullModel)
		case strings.HasSuffix(request.URL.Path, "/ai/v1/responses"):
			nativeResponsesCalls.Add(1)
			var upstream map[string]any
			if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
				t.Errorf("decode native Responses request: %v", err)
				return
			}
			if upstream["model"] != testFullModel || upstream["stream"] != false {
				t.Errorf("native Responses request = %#v", upstream)
			}
			output := []any{map[string]any{
				"id": "msg_cross_protocol", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "gateway-ok", "annotations": []any{}}},
			}}
			_ = json.NewEncoder(response).Encode(nativeResponseBody(
				"completed",
				output,
				map[string]int{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5},
			))
		case strings.HasSuffix(request.URL.Path, "/ai/v1/chat/completions"):
			chatCalls.Add(1)
			var upstream map[string]any
			if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
				t.Errorf("decode Chat request: %v", err)
				return
			}
			if upstream["model"] != testFullModel {
				t.Errorf("Chat model = %#v", upstream["model"])
			}
			if streaming, _ := upstream["stream"].(bool); streaming {
				writeCrossProtocolChatStream(response, true)
				return
			}
			writeCrossProtocolChatCompletion(response)
		default:
			t.Errorf("unexpected upstream path %q", request.URL.Path)
			response.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	type endpointCase struct {
		name       string
		method     string
		target     string
		headers    http.Header
		body       string
		wantStatus int
		wantMarker string
		forbidDone bool
	}
	cases := []endpointCase{
		{name: "health", method: http.MethodGet, target: "/health", wantStatus: http.StatusOK, wantMarker: `"status":"ok"`},
		{name: "models", method: http.MethodGet, target: "/v1/models", headers: openAIRequestHeaders(), wantStatus: http.StatusOK, wantMarker: `"id":"live-model"`},
		{name: "legacy completions", method: http.MethodPost, target: "/v1/completions", headers: openAIRequestHeaders(), body: `{"model":"live-model","prompt":"hello"}`, wantStatus: http.StatusOK, wantMarker: `"object":"text_completion"`},
		{name: "chat completions", method: http.MethodPost, target: "/v1/chat/completions", headers: openAIRequestHeaders(), body: `{"model":"live-model","messages":[{"role":"user","content":"hello"}]}`, wantStatus: http.StatusOK, wantMarker: `"object":"chat.completion"`},
		{name: "responses native", method: http.MethodPost, target: "/v1/responses", headers: openAIRequestHeaders(), body: `{"model":"live-model","input":"hello"}`, wantStatus: http.StatusOK, wantMarker: `"object":"response"`},
		{name: "anthropic messages", method: http.MethodPost, target: "/v1/messages", headers: anthropicRequestHeaders(), body: `{"model":"live-model","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`, wantStatus: http.StatusOK, wantMarker: `"type":"message"`},
		{name: "gemini generate", method: http.MethodPost, target: "/v1beta/models/live-model:generateContent", headers: geminiRequestHeaders(), body: validGeminiBody(), wantStatus: http.StatusOK, wantMarker: `"modelVersion":"live-model"`},
		{name: "gemini stream", method: http.MethodPost, target: "/v1beta/models/live-model:streamGenerateContent?alt=sse", headers: geminiRequestHeaders(), body: validGeminiBody(), wantStatus: http.StatusOK, wantMarker: `"modelVersion":"live-model"`, forbidDone: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var body io.Reader
			if test.body != "" {
				body = strings.NewReader(test.body)
			}
			result := performRequest(handler, test.method, "https://gateway.example"+test.target, test.headers, body)
			if result.Code != test.wantStatus || !strings.Contains(result.Body.String(), test.wantMarker) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
			if test.forbidDone && strings.Contains(result.Body.String(), "[DONE]") {
				t.Fatalf("Gemini response exposed OpenAI terminator: %q", result.Body.String())
			}
			for _, forbidden := range []string{testFullModel, testAPIToken, "private-upstream-chat-id"} {
				if strings.Contains(result.Body.String(), forbidden) {
					t.Fatalf("response leaked %q: %q", forbidden, result.Body.String())
				}
			}
			if result.Header().Get("X-Request-Id") == "" {
				t.Fatal("missing request ID")
			}
		})
	}
	if catalogCalls.Load() != 7 {
		t.Fatalf("catalog calls = %d, want 7", catalogCalls.Load())
	}
	if chatCalls.Load() != 5 {
		t.Fatalf("Chat upstream calls = %d, want 5", chatCalls.Load())
	}
	if nativeResponsesCalls.Load() != 1 {
		t.Fatalf("native Responses calls = %d, want 1", nativeResponsesCalls.Load())
	}
}

func TestCrossProtocolConcurrentFragmentedStreams(t *testing.T) {
	var catalogCalls atomic.Int64
	var streamCalls atomic.Int64
	var active atomic.Int64
	var maximumActive atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			catalogCalls.Add(1)
			writeTestCatalog(response, testFullModel)
			return
		}
		if !strings.HasSuffix(request.URL.Path, "/ai/v1/chat/completions") {
			t.Errorf("unexpected stream path %q", request.URL.Path)
			response.WriteHeader(http.StatusNotFound)
			return
		}
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Errorf("decode stream request: %v", err)
			return
		}
		if upstream["model"] != testFullModel || upstream["stream"] != true {
			t.Errorf("stream upstream request = %#v", upstream)
		}
		streamCalls.Add(1)
		current := active.Add(1)
		defer active.Add(-1)
		for {
			previous := maximumActive.Load()
			if current <= previous || maximumActive.CompareAndSwap(previous, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		writeCrossProtocolChatStream(response, true)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	type streamCase struct {
		name    string
		target  string
		headers http.Header
		body    string
		marker  string
	}
	cases := []streamCase{
		{
			name: "openai chat", target: "/v1/chat/completions", headers: openAIRequestHeaders(),
			body:   `{"model":"live-model","messages":[{"role":"user","content":"hello"}],"stream":true}`,
			marker: `"object":"chat.completion.chunk"`,
		},
		{
			name: "responses translated", target: "/v1/responses", headers: openAIRequestHeaders(),
			body:   `{"model":"live-model","input":"hello","tools":[{"type":"function","name":"noop","parameters":{"type":"object"}}],"stream":true}`,
			marker: "response.output_text.delta",
		},
		{
			name: "anthropic", target: "/v1/messages", headers: anthropicRequestHeaders(),
			body:   `{"model":"live-model","max_tokens":32,"messages":[{"role":"user","content":"hello"}],"stream":true}`,
			marker: "event: message_stop",
		},
		{
			name: "gemini", target: "/v1beta/models/live-model:streamGenerateContent?alt=sse", headers: geminiRequestHeaders(),
			body:   validGeminiBody(),
			marker: `"modelVersion":"live-model"`,
		},
	}
	const requestCount = 32
	var wait sync.WaitGroup
	errorsChannel := make(chan error, requestCount)
	requestIDs := make(chan string, requestCount)
	for index := 0; index < requestCount; index++ {
		test := cases[index%len(cases)]
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := performRequest(handler, http.MethodPost, "https://gateway.example"+test.target, test.headers, strings.NewReader(test.body))
			if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), test.marker) {
				errorsChannel <- fmt.Errorf("%s response = %d %q", test.name, result.Code, result.Body.String())
				return
			}
			if strings.Contains(result.Body.String(), testFullModel) || strings.Contains(result.Body.String(), testAPIToken) {
				errorsChannel <- fmt.Errorf("%s leaked upstream data", test.name)
				return
			}
			if test.name == "gemini" && strings.Contains(result.Body.String(), "[DONE]") {
				errorsChannel <- fmt.Errorf("Gemini stream exposed [DONE]")
				return
			}
			requestIDs <- result.Header().Get("X-Request-Id")
		}()
	}
	wait.Wait()
	close(errorsChannel)
	close(requestIDs)
	for err := range errorsChannel {
		t.Error(err)
	}
	seen := make(map[string]struct{}, requestCount)
	for requestID := range requestIDs {
		if requestID == "" {
			t.Error("empty request ID")
			continue
		}
		if _, duplicate := seen[requestID]; duplicate {
			t.Errorf("duplicate request ID %q", requestID)
		}
		seen[requestID] = struct{}{}
	}
	if catalogCalls.Load() != requestCount || streamCalls.Load() != requestCount {
		t.Fatalf("catalog/stream calls = %d/%d", catalogCalls.Load(), streamCalls.Load())
	}
	if maximumActive.Load() < 2 {
		t.Fatalf("maximum concurrent upstream streams = %d", maximumActive.Load())
	}
}

func TestOpenAIChatFunctionCallAndResultCompleteTwoRequestLoop(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		if !strings.HasSuffix(request.URL.Path, "/ai/v1/chat/completions") {
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
		call := inferenceCalls.Add(1)
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if call == 1 {
			tools := upstream["tools"].([]any)
			if len(tools) != 1 || tools[0].(map[string]any)["function"].(map[string]any)["name"] != "weather" {
				t.Fatalf("first tools = %#v", tools)
			}
			_ = json.NewEncoder(response).Encode(map[string]any{
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
						"id": "call_weather", "type": "function",
						"function": map[string]string{"name": "weather", "arguments": `{"city":"Paris"}`},
					}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
			})
			return
		}
		messages := upstream["messages"].([]any)
		if len(messages) != 3 {
			t.Fatalf("second messages = %#v", messages)
		}
		assistant := messages[1].(map[string]any)
		tool := messages[2].(map[string]any)
		if assistant["role"] != "assistant" || tool["role"] != "tool" || tool["tool_call_id"] != "call_weather" || tool["content"] != "sunny" {
			t.Fatalf("second tool loop = %#v", messages)
		}
		writeCrossProtocolChatCompletion(response)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	tools := `[{"type":"function","function":{"name":"weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]`
	firstBody := `{"model":"live-model","messages":[{"role":"user","content":"Weather?"}],"tools":` + tools + `}`
	first := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(firstBody))
	if first.Code != http.StatusOK {
		t.Fatalf("first response = %d %q", first.Code, first.Body.String())
	}
	firstJSON := decodeJSONResponse(t, first)
	call := firstJSON["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)
	secondBody, _ := json.Marshal(map[string]any{
		"model": "live-model",
		"messages": []any{
			map[string]any{"role": "user", "content": "Weather?"},
			map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{call}},
			map[string]any{"role": "tool", "tool_call_id": "call_weather", "content": "sunny"},
		},
		"tools": json.RawMessage(tools),
	})
	second := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(string(secondBody)))
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), "gateway-ok") {
		t.Fatalf("second response = %d %q", second.Code, second.Body.String())
	}
	if inferenceCalls.Load() != 2 {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestGeminiTimeoutAndMalformedUpstreamUseProtocolErrors(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			select {
			case <-request.Context().Done():
			case <-time.After(250 * time.Millisecond):
			}
		}))
		defer server.Close()
		handler := openAITestHandler(t, server.URL, func(options *cloudflareai.Options) {
			options.InferenceTimeout = 20 * time.Millisecond
		})
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:generateContent", geminiRequestHeaders(), strings.NewReader(validGeminiBody()))
		if result.Code != http.StatusGatewayTimeout || !strings.Contains(result.Body.String(), `"status":"DEADLINE_EXCEEDED"`) {
			t.Fatalf("timeout response = %d %q", result.Code, result.Body.String())
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			_, _ = io.WriteString(response, `{"choices":`)
		}))
		defer server.Close()
		handler := openAITestHandler(t, server.URL, nil)
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:generateContent", geminiRequestHeaders(), strings.NewReader(validGeminiBody()))
		if result.Code != http.StatusBadGateway || !strings.Contains(result.Body.String(), `"status":"UNAVAILABLE"`) {
			t.Fatalf("malformed JSON response = %d %q", result.Code, result.Body.String())
		}
	})

	t.Run("malformed stream", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			response.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(response, "data: not-json\n\n")
		}))
		defer server.Close()
		handler := openAITestHandler(t, server.URL, nil)
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:streamGenerateContent", geminiRequestHeaders(), strings.NewReader(validGeminiBody()))
		if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), `"code":502`) || !strings.Contains(result.Body.String(), `"status":"UNAVAILABLE"`) {
			t.Fatalf("malformed stream response = %d %q", result.Code, result.Body.String())
		}
		if strings.Contains(result.Body.String(), "not-json") {
			t.Fatalf("malformed stream leaked upstream data: %q", result.Body.String())
		}
	})
}
