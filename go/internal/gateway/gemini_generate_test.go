package gateway

import (
	"context"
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

	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

func geminiRequestHeaders() http.Header {
	return http.Header{
		"X-Goog-Api-Key": {testGatewayKey},
		"Content-Type":   {"application/json"},
	}
}

func validGeminiBody() string {
	return `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
}

func TestGeminiGenerateContentConvertsRequestAndResponse(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/ai/models/search"):
			writeTestCatalog(response, testFullModel)
		case strings.HasSuffix(request.URL.Path, "/ai/v1/chat/completions"):
			if request.Header.Get("Authorization") != "Bearer "+testAPIToken {
				t.Errorf("upstream authorization = %q", request.Header.Get("Authorization"))
			}
			if err := json.NewDecoder(request.Body).Decode(&captured); err != nil {
				t.Fatalf("decode upstream request: %v", err)
			}
			_ = json.NewEncoder(response).Encode(map[string]any{
				"id": "private-upstream-id", "model": testFullModel,
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role": "assistant", "content": "Let me check.",
						"tool_calls": []any{map[string]any{
							"id": "call_forecast", "type": "function",
							"function": map[string]string{"name": "weather", "arguments": `{"city":"Paris"}`},
						}},
						"provider_debug": testFullModel,
					},
					"finish_reason": "tool_calls",
				}},
				"usage":          map[string]int{"prompt_tokens": 17, "completion_tokens": 6, "total_tokens": 23},
				"provider_debug": testAPIToken,
			})
		default:
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	requestBody := `{
      "systemInstruction":{"parts":[{"text":"Be concise."}]},
      "contents":[
        {"role":"user","parts":[{"text":"Weather?"}]},
        {"role":"model","parts":[
          {"text":"Checking."},
          {"functionCall":{"name":"weather","args":{"city":"Paris"}}}
        ]},
        {"role":"user","parts":[
          {"functionResponse":{"name":"weather","response":{"temperature":20}}},
          {"text":"Summarize."}
        ]}
      ],
      "tools":[{"functionDeclarations":[
        {"name":"weather","description":"Get weather","parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}}}},
        {"name":"news","parametersJsonSchema":{"type":"object"}}
      ]}],
      "toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["weather"]}},
      "generationConfig":{
        "maxOutputTokens":256,
        "temperature":0.2,
        "topP":0.8,
        "topK":20,
        "stopSequences":["STOP"],
        "candidateCount":1,
        "seed":7,
        "presencePenalty":0.1,
        "frequencyPenalty":0.2,
        "responseMimeType":"application/json"
      }
    }`
	result := performRequest(
		handler,
		http.MethodPost,
		"https://gateway.example/v1beta/models/live-model:generateContent",
		geminiRequestHeaders(),
		strings.NewReader(requestBody),
	)
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	if captured["model"] != testFullModel || captured["stream"] != false {
		t.Fatalf("upstream core fields = %#v", captured)
	}
	for name, want := range map[string]any{
		"max_tokens":        float64(256),
		"temperature":       float64(0.2),
		"top_p":             float64(0.8),
		"top_k":             float64(20),
		"n":                 float64(1),
		"seed":              float64(7),
		"presence_penalty":  float64(0.1),
		"frequency_penalty": float64(0.2),
	} {
		if captured[name] != want {
			t.Errorf("upstream %s = %#v, want %#v", name, captured[name], want)
		}
	}
	if captured["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("response format = %#v", captured["response_format"])
	}
	tools := captured["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["function"].(map[string]any)["name"] != "weather" {
		t.Fatalf("filtered tools = %#v", tools)
	}
	parameters := tools[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)
	if parameters["type"] != "object" || parameters["properties"].(map[string]any)["city"].(map[string]any)["type"] != "string" {
		t.Fatalf("normalized Gemini schema = %#v", parameters)
	}
	choice := captured["tool_choice"].(map[string]any)
	if choice["function"].(map[string]any)["name"] != "weather" {
		t.Fatalf("tool choice = %#v", choice)
	}
	messages := captured["messages"].([]any)
	if len(messages) != 5 {
		t.Fatalf("upstream messages = %#v", messages)
	}
	if messages[0].(map[string]any)["role"] != "system" || messages[0].(map[string]any)["content"] != "Be concise." {
		t.Fatalf("system message = %#v", messages[0])
	}
	assistant := messages[2].(map[string]any)
	toolCall := assistant["tool_calls"].([]any)[0].(map[string]any)
	toolResult := messages[3].(map[string]any)
	if toolCall["id"] == "" || toolResult["tool_call_id"] != toolCall["id"] {
		t.Fatalf("synthetic tool call loop = %#v / %#v", toolCall, toolResult)
	}
	if toolResult["content"] != `{"temperature":20}` || messages[4].(map[string]any)["content"] != "Summarize." {
		t.Fatalf("tool result/trailing text = %#v / %#v", toolResult, messages[4])
	}

	downstream := decodeJSONResponse(t, result)
	if downstream["modelVersion"] != "live-model" || !strings.HasPrefix(downstream["responseId"].(string), "gemini-") {
		t.Fatalf("response identity = %#v", downstream)
	}
	candidates := downstream["candidates"].([]any)
	candidate := candidates[0].(map[string]any)
	if candidate["finishReason"] != "STOP" {
		t.Fatalf("finish reason = %#v", candidate["finishReason"])
	}
	parts := candidate["content"].(map[string]any)["parts"].([]any)
	if parts[0].(map[string]any)["text"] != "Let me check." {
		t.Fatalf("text part = %#v", parts[0])
	}
	functionCall := parts[1].(map[string]any)["functionCall"].(map[string]any)
	if functionCall["id"] != "call_forecast" || functionCall["name"] != "weather" || functionCall["args"].(map[string]any)["city"] != "Paris" {
		t.Fatalf("function call part = %#v", functionCall)
	}
	usage := downstream["usageMetadata"].(map[string]any)
	if usage["promptTokenCount"] != float64(17) || usage["candidatesTokenCount"] != float64(6) || usage["totalTokenCount"] != float64(23) {
		t.Fatalf("usage = %#v", usage)
	}
	for _, forbidden := range []string{testFullModel, testAPIToken, "private-upstream-id", "provider_debug"} {
		if strings.Contains(result.Body.String(), forbidden) {
			t.Fatalf("response leaked %q: %q", forbidden, result.Body.String())
		}
	}
}

func TestGeminiFunctionCallAndResponseCompleteTwoRequestLoop(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		call := inferenceCalls.Add(1)
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if call == 1 {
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
			t.Fatalf("second upstream messages = %#v", messages)
		}
		assistant := messages[1].(map[string]any)
		tool := messages[2].(map[string]any)
		if assistant["role"] != "assistant" || tool["role"] != "tool" || tool["tool_call_id"] != "call_weather" || tool["content"] != `{"result":"sunny"}` {
			t.Fatalf("second upstream loop = %#v", messages)
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]string{"role": "assistant", "content": "It is sunny."},
				"finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 8, "completion_tokens": 4, "total_tokens": 12},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	firstBody := `{"contents":[{"role":"user","parts":[{"text":"Weather?"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"object"}}]}]}`
	first := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:generateContent", geminiRequestHeaders(), strings.NewReader(firstBody))
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %q", first.Code, first.Body.String())
	}
	firstJSON := decodeJSONResponse(t, first)
	call := firstJSON["candidates"].([]any)[0].(map[string]any)["content"].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionCall"].(map[string]any)
	secondBody := fmt.Sprintf(`{
      "contents":[
        {"role":"user","parts":[{"text":"Weather?"}]},
        {"role":"model","parts":[{"functionCall":{"id":%q,"name":"weather","args":{"city":"Paris"}}}]},
        {"role":"user","parts":[{"functionResponse":{"id":%q,"name":"weather","response":{"result":"sunny"}}}]}
      ],
      "tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"object"}}]}]
    }`, call["id"], call["id"])
	second := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:generateContent", geminiRequestHeaders(), strings.NewReader(secondBody))
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), "It is sunny.") {
		t.Fatalf("second response = %d %q", second.Code, second.Body.String())
	}
	if inferenceCalls.Load() != 2 {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestGeminiStreamGenerateContentEmitsSSEAndAssemblesFunctions(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		if err := json.NewDecoder(request.Body).Decode(&captured); err != nil {
			t.Fatal(err)
		}
		response.Header().Set("Content-Type", "text/event-stream")
		events := []any{
			map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil}}},
			map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "Hel"}, "finish_reason": nil}}},
			map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "lo"}, "finish_reason": nil}}},
			map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_weather", "type": "function",
				"function": map[string]any{"name": "weather", "arguments": `{"city":`},
			}}}, "finish_reason": nil}}},
			map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "function": map[string]any{"arguments": `"Paris"}`},
			}}}, "finish_reason": "tool_calls"}}},
			map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 9, "completion_tokens": 5, "total_tokens": 14}},
		}
		for _, event := range events {
			data, _ := json.Marshal(event)
			_ = sse.Encode(response, sse.Event{Data: string(data)})
		}
		_ = sse.Encode(response, sse.Event{Done: true})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	result := performRequest(
		handler,
		http.MethodPost,
		"https://gateway.example/v1beta/models/live-model:streamGenerateContent?alt=sse",
		geminiRequestHeaders(),
		strings.NewReader(validGeminiBody()),
	)
	if result.Code != http.StatusOK || !strings.HasPrefix(result.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream response = %d %#v %q", result.Code, result.Header(), result.Body.String())
	}
	if captured["model"] != testFullModel || captured["stream"] != true {
		t.Fatalf("upstream stream request = %#v", captured)
	}
	if captured["stream_options"].(map[string]any)["include_usage"] != true {
		t.Fatalf("stream options = %#v", captured["stream_options"])
	}

	decoder := sse.NewDecoder(strings.NewReader(result.Body.String()), sse.DefaultMaxEventBytes)
	var text strings.Builder
	var functionCall map[string]any
	var usage map[string]any
	var sawFinish bool
	eventCount := 0
	for {
		event, err := decoder.Next()
		if err != nil {
			if err != io.EOF {
				t.Fatalf("decode downstream SSE: %v", err)
			}
			break
		}
		if event.Done {
			t.Fatal("Gemini stream must not expose OpenAI [DONE]")
		}
		eventCount++
		var body map[string]any
		if json.Unmarshal([]byte(event.Data), &body) != nil {
			t.Fatalf("invalid Gemini event: %q", event.Data)
		}
		if rawUsage, ok := body["usageMetadata"].(map[string]any); ok {
			usage = rawUsage
		}
		rawCandidates, ok := body["candidates"].([]any)
		if !ok {
			t.Fatalf("Gemini stream returned an error event: %#v; body=%q", body, result.Body.String())
		}
		for _, rawCandidate := range rawCandidates {
			candidate := rawCandidate.(map[string]any)
			if candidate["finishReason"] == "STOP" {
				sawFinish = true
			}
			content, ok := candidate["content"].(map[string]any)
			if !ok {
				continue
			}
			for _, rawPart := range content["parts"].([]any) {
				part := rawPart.(map[string]any)
				if value, ok := part["text"].(string); ok {
					text.WriteString(value)
				}
				if value, ok := part["functionCall"].(map[string]any); ok {
					functionCall = value
				}
			}
		}
	}
	if eventCount < 4 || text.String() != "Hello" || !sawFinish {
		t.Fatalf("stream text/finish/events = %q / %v / %d; body=%q", text.String(), sawFinish, eventCount, result.Body.String())
	}
	if functionCall == nil || functionCall["id"] != "call_weather" || functionCall["args"].(map[string]any)["city"] != "Paris" {
		t.Fatalf("assembled function call = %#v", functionCall)
	}
	if usage["promptTokenCount"] != float64(9) || usage["candidatesTokenCount"] != float64(5) || usage["totalTokenCount"] != float64(14) {
		t.Fatalf("stream usage = %#v", usage)
	}
	if strings.Contains(result.Body.String(), testFullModel) {
		t.Fatalf("stream leaked full model: %q", result.Body.String())
	}
}

func TestGeminiAcceptsHeaderBearerAndQueryCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]string{"role": "assistant", "content": "ok"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	for _, test := range []struct {
		name    string
		target  string
		headers http.Header
	}{
		{name: "header", target: "/v1beta/models/live-model:generateContent", headers: geminiRequestHeaders()},
		{name: "bearer", target: "/v1beta/models/live-model:generateContent", headers: http.Header{"Authorization": {"Bearer " + testGatewayKey}, "Content-Type": {"application/json"}}},
		{name: "query", target: "/v1beta/models/live-model:generateContent?key=" + testGatewayKey, headers: http.Header{"Content-Type": {"application/json"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := performRequest(handler, http.MethodPost, "https://gateway.example"+test.target, test.headers, strings.NewReader(validGeminiBody()))
			if result.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
			}
		})
	}
}

func TestGeminiRejectsUnsupportedFeaturesAndInvalidRequests(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		inferenceCalls.Add(1)
		response.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	tests := []struct {
		name string
		body string
	}{
		{name: "missing contents", body: `{}`},
		{name: "image", body: `{"contents":[{"parts":[{"inlineData":{"mimeType":"image/png","data":"secret-image"}}]}]}`},
		{name: "file", body: `{"contents":[{"parts":[{"fileData":{"fileUri":"gs://secret"}}]}]}`},
		{name: "code execution", body: `{"contents":[{"parts":[{"executableCode":{"language":"PYTHON","code":"secret-code"}}]}]}`},
		{name: "search tool", body: `{"contents":[{"parts":[{"text":"x"}]}],"tools":[{"googleSearch":{}}]}`},
		{name: "safety settings", body: `{"contents":[{"parts":[{"text":"x"}]}],"safetySettings":[{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_NONE"}]}`},
		{name: "validated function mode", body: `{"contents":[{"parts":[{"text":"x"}]}],"tools":[{"functionDeclarations":[{"name":"x"}]}],"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED"}}}`},
		{name: "response schema", body: `{"contents":[{"parts":[{"text":"x"}]}],"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"object"}}}`},
		{name: "bad alt", body: validGeminiBody()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target := "https://gateway.example/v1beta/models/live-model:generateContent"
			if test.name == "bad alt" {
				target += "?alt=sse"
			}
			result := performRequest(handler, http.MethodPost, target, geminiRequestHeaders(), strings.NewReader(test.body))
			if result.Code != http.StatusBadRequest || !strings.Contains(result.Body.String(), `"status":"INVALID_ARGUMENT"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
			for _, forbidden := range []string{"secret-image", "gs://secret", "secret-code", testFullModel, testAPIToken} {
				if strings.Contains(result.Body.String(), forbidden) {
					t.Fatalf("error leaked %q: %q", forbidden, result.Body.String())
				}
			}
		})
	}
	if inferenceCalls.Load() != 0 {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestGeminiMapsModelAndUpstreamErrorsSafely(t *testing.T) {
	for _, test := range []struct {
		name       string
		catalog    []string
		upstream   int
		wantStatus int
		wantCode   string
	}{
		{name: "missing model", catalog: []string{"@cf/vendor/other"}, wantStatus: http.StatusNotFound, wantCode: "NOT_FOUND"},
		{name: "ambiguous model", catalog: []string{"@cf/one/live-model", "@cf/two/live-model"}, wantStatus: http.StatusConflict, wantCode: "FAILED_PRECONDITION"},
		{name: "rate limit", catalog: []string{testFullModel}, upstream: http.StatusTooManyRequests, wantStatus: http.StatusTooManyRequests, wantCode: "RESOURCE_EXHAUSTED"},
		{name: "upstream access denied", catalog: []string{testFullModel}, upstream: http.StatusForbidden, wantStatus: http.StatusForbidden, wantCode: "PERMISSION_DENIED"},
		{name: "upstream failure", catalog: []string{testFullModel}, upstream: http.StatusInternalServerError, wantStatus: http.StatusBadGateway, wantCode: "UNAVAILABLE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			secret := testFullModel + " " + testAPIToken + " private detail"
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
					writeTestCatalog(response, test.catalog...)
					return
				}
				response.WriteHeader(test.upstream)
				_, _ = io.WriteString(response, secret)
			}))
			defer server.Close()
			handler := openAITestHandler(t, server.URL, nil)
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:generateContent", geminiRequestHeaders(), strings.NewReader(validGeminiBody()))
			if result.Code != test.wantStatus || !strings.Contains(result.Body.String(), `"status":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
			if strings.Contains(result.Body.String(), secret) || strings.Contains(result.Body.String(), testFullModel) || strings.Contains(result.Body.String(), testAPIToken) {
				t.Fatalf("error leaked upstream data: %q", result.Body.String())
			}
		})
	}
}

func TestGeminiFinishReasonMappings(t *testing.T) {
	for _, test := range []struct {
		upstream string
		want     string
	}{
		{upstream: "stop", want: "STOP"},
		{upstream: "tool_calls", want: "STOP"},
		{upstream: "length", want: "MAX_TOKENS"},
		{upstream: "content_filter", want: "SAFETY"},
		{upstream: "provider_specific", want: "OTHER"},
	} {
		upstream := test.upstream
		if got := geminiFinishReason(&upstream); got != test.want {
			t.Errorf("geminiFinishReason(%q) = %#v, want %q", test.upstream, got, test.want)
		}
	}
	if geminiFinishReason(nil) != nil {
		t.Fatal("nil finish reason must stay absent")
	}
}

func TestGeminiCancellationStopsUpstream(t *testing.T) {
	upstreamStarted := make(chan struct{})
	upstreamCancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		response.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(response, `data: {"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`+"\n\n")
		response.(http.Flusher).Flush()
		close(upstreamStarted)
		<-request.Context().Done()
		close(upstreamCancelled)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	requestContext, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(
		http.MethodPost,
		"https://gateway.example/v1beta/models/live-model:streamGenerateContent?alt=sse",
		strings.NewReader(validGeminiBody()),
	).WithContext(requestContext)
	request.Header = geminiRequestHeaders()
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(response, request)
		close(done)
	}()
	select {
	case <-upstreamStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream stream did not start")
	}
	cancel()
	select {
	case <-upstreamCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was not cancelled")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("gateway did not return after cancellation")
	}
}

func TestGeminiSupportsConcurrentRealtimeResolution(t *testing.T) {
	var catalogCalls atomic.Int64
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			catalogCalls.Add(1)
			writeTestCatalog(response, testFullModel)
			return
		}
		inferenceCalls.Add(1)
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]string{"role": "assistant", "content": "ok"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	const requestCount = 64
	var wait sync.WaitGroup
	errorsChannel := make(chan error, requestCount)
	requestIDs := make(chan string, requestCount)
	for index := 0; index < requestCount; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1beta/models/live-model:generateContent", geminiRequestHeaders(), strings.NewReader(validGeminiBody()))
			if result.Code != http.StatusOK {
				errorsChannel <- fmt.Errorf("status %d: %s", result.Code, result.Body.String())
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
	if catalogCalls.Load() != requestCount || inferenceCalls.Load() != requestCount {
		t.Fatalf("catalog/inference calls = %d/%d", catalogCalls.Load(), inferenceCalls.Load())
	}
}
