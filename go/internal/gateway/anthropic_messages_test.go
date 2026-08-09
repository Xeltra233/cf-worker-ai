package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func anthropicRequestHeaders() http.Header {
	return http.Header{
		"X-Api-Key":         {testGatewayKey},
		"Anthropic-Version": {defaultAnthropicVersion},
		"Content-Type":      {"application/json"},
	}
}

func validAnthropicBody(extra string) string {
	body := `{"model":"live-model","max_tokens":128,"messages":[{"role":"user","content":"hello"}]}`
	if extra == "" {
		return body
	}
	return strings.TrimSuffix(body, "}") + "," + extra + "}"
}

func TestAnthropicMessagesNonStreamingConvertsRequestAndResponse(t *testing.T) {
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
				"id": "upstream-secret-id", "model": testFullModel,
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
      "model":"live-model",
      "max_tokens":256,
      "system":[{"type":"text","text":"Be concise."},{"type":"text","text":"Use tools."}],
      "messages":[
        {"role":"user","content":[{"type":"text","text":"Weather?"}]},
        {"role":"assistant","content":[
          {"type":"text","text":"Checking."},
          {"type":"tool_use","id":"call_weather","name":"weather","input":{"city":"Paris"}}
        ]},
        {"role":"user","content":[
          {"type":"tool_result","tool_use_id":"call_weather","content":[{"type":"text","text":"sunny"}]},
          {"type":"text","text":"Summarize."}
        ]}
      ],
      "tools":[{"type":"custom","name":"weather","description":"Get weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]},"strict":true}],
      "tool_choice":{"type":"tool","name":"weather","disable_parallel_tool_use":true},
      "stop_sequences":["STOP"],
      "temperature":0.2,
      "top_p":0.8,
      "top_k":20,
      "metadata":{"user_id":"user-123"}
    }`
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(requestBody))
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	if captured["model"] != testFullModel || captured["stream"] != false || captured["max_tokens"] != float64(256) {
		t.Fatalf("upstream core fields = %#v", captured)
	}
	if captured["top_k"] != float64(20) || captured["user"] != "user-123" {
		t.Fatalf("upstream sampling/metadata = %#v", captured)
	}
	if parallel, ok := captured["parallel_tool_calls"].(bool); !ok || parallel {
		t.Fatalf("parallel_tool_calls = %#v", captured["parallel_tool_calls"])
	}
	choice := captured["tool_choice"].(map[string]any)
	if choice["type"] != "function" || choice["function"].(map[string]any)["name"] != "weather" {
		t.Fatalf("upstream tool choice = %#v", choice)
	}
	messages := captured["messages"].([]any)
	if len(messages) != 6 {
		t.Fatalf("upstream messages = %#v", messages)
	}
	for index, want := range []struct{ role, content string }{
		{role: "system", content: "Be concise."},
		{role: "system", content: "Use tools."},
		{role: "user", content: "Weather?"},
	} {
		message := messages[index].(map[string]any)
		if message["role"] != want.role || message["content"] != want.content {
			t.Fatalf("message %d = %#v", index, message)
		}
	}
	assistant := messages[3].(map[string]any)
	if assistant["content"] != "Checking." {
		t.Fatalf("assistant = %#v", assistant)
	}
	toolCall := assistant["tool_calls"].([]any)[0].(map[string]any)
	if toolCall["id"] != "call_weather" || toolCall["function"].(map[string]any)["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("assistant tool call = %#v", toolCall)
	}
	toolResult := messages[4].(map[string]any)
	if toolResult["role"] != "tool" || toolResult["tool_call_id"] != "call_weather" || toolResult["content"] != "sunny" {
		t.Fatalf("tool result = %#v", toolResult)
	}
	if messages[5].(map[string]any)["content"] != "Summarize." {
		t.Fatalf("trailing user message = %#v", messages[5])
	}

	downstream := decodeJSONResponse(t, result)
	if downstream["type"] != "message" || downstream["role"] != "assistant" || downstream["model"] != "live-model" {
		t.Fatalf("downstream message = %#v", downstream)
	}
	if downstream["stop_reason"] != "tool_use" || downstream["stop_sequence"] != nil {
		t.Fatalf("downstream stop = %#v/%#v", downstream["stop_reason"], downstream["stop_sequence"])
	}
	blocks := downstream["content"].([]any)
	if len(blocks) != 2 || blocks[0].(map[string]any)["text"] != "Let me check." {
		t.Fatalf("downstream blocks = %#v", blocks)
	}
	toolUse := blocks[1].(map[string]any)
	if toolUse["type"] != "tool_use" || toolUse["id"] != "call_forecast" || toolUse["name"] != "weather" || toolUse["input"].(map[string]any)["city"] != "Paris" {
		t.Fatalf("downstream tool use = %#v", toolUse)
	}
	usage := downstream["usage"].(map[string]any)
	if usage["input_tokens"] != float64(17) || usage["output_tokens"] != float64(6) {
		t.Fatalf("downstream usage = %#v", usage)
	}
	if result.Header().Get("Request-Id") == "" || result.Header().Get("Request-Id") != result.Header().Get("X-Request-Id") {
		t.Fatalf("request ID headers = %#v", result.Header())
	}
	for _, forbidden := range []string{testFullModel, testAPIToken, "upstream-secret-id", "provider_debug"} {
		if strings.Contains(result.Body.String(), forbidden) {
			t.Fatalf("response leaked %q: %q", forbidden, result.Body.String())
		}
	}
}

func TestAnthropicToolUseAndResultCompleteTwoRequestLoop(t *testing.T) {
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
						"id": "call_weather", "type": "function", "function": map[string]string{"name": "weather", "arguments": `{"city":"Paris"}`},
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
		if assistant["role"] != "assistant" || tool["role"] != "tool" || tool["tool_call_id"] != "call_weather" || tool["content"] != "sunny" {
			t.Fatalf("second upstream loop = %#v", messages)
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]string{"role": "assistant", "content": "It is sunny in Paris."}, "finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 8, "completion_tokens": 5, "total_tokens": 13},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	firstBody := `{"model":"live-model","max_tokens":128,"messages":[{"role":"user","content":"Weather?"}],"tools":[{"name":"weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}]}`
	first := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(firstBody))
	if first.Code != http.StatusOK {
		t.Fatalf("first response = %d %q", first.Code, first.Body.String())
	}
	firstBlocks := decodeJSONResponse(t, first)["content"].([]any)
	if len(firstBlocks) != 1 || firstBlocks[0].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("first blocks = %#v", firstBlocks)
	}

	secondBody := `{
      "model":"live-model","max_tokens":128,
      "messages":[
        {"role":"user","content":"Weather?"},
        {"role":"assistant","content":[{"type":"tool_use","id":"call_weather","name":"weather","input":{"city":"Paris"}}]},
        {"role":"user","content":[{"type":"tool_result","tool_use_id":"call_weather","content":"sunny"}]}
      ],
      "tools":[{"name":"weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}]
    }`
	second := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(secondBody))
	if second.Code != http.StatusOK {
		t.Fatalf("second response = %d %q", second.Code, second.Body.String())
	}
	secondResponse := decodeJSONResponse(t, second)
	if secondResponse["stop_reason"] != "end_turn" || secondResponse["content"].([]any)[0].(map[string]any)["text"] != "It is sunny in Paris." {
		t.Fatalf("second response = %#v", secondResponse)
	}
	if inferenceCalls.Load() != 2 {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestAnthropicStreamingEmitsOrderedTextAndParallelToolEvents(t *testing.T) {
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
		fragments := []string{
			`data: {"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"content":"I'll check."},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_time","type":"function","function":{"name":"time","arguments":"{\"zone\":"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"UTC\"}"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
			`data: {"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":7,"total_tokens":16}}` + "\n\n",
			"data: [DONE]\n\n",
		}
		flusher := response.(http.Flusher)
		for _, fragment := range fragments {
			middle := len(fragment) / 2
			_, _ = io.WriteString(response, fragment[:middle])
			flusher.Flush()
			_, _ = io.WriteString(response, fragment[middle:])
			flusher.Flush()
		}
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	requestBody := validAnthropicBody(`"stream":true,"tools":[{"name":"weather","input_schema":{"type":"object"}},{"name":"time","input_schema":{"type":"object"}}]`)
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(requestBody))
	if result.Code != http.StatusOK || !strings.HasPrefix(result.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("response = %d %#v %q", result.Code, result.Header(), result.Body.String())
	}
	streamOptions := captured["stream_options"].(map[string]any)
	if captured["stream"] != true || streamOptions["include_usage"] != true {
		t.Fatalf("upstream stream options = %#v", captured)
	}

	decoder := sse.NewDecoder(bytes.NewReader(result.Body.Bytes()), sse.DefaultMaxEventBytes)
	eventNames := make([]string, 0)
	textOutput := strings.Builder{}
	toolArguments := map[int]*strings.Builder{1: {}, 2: {}}
	toolNames := map[int]string{}
	toolIDs := map[int]string{}
	stopReason := ""
	inputTokens, outputTokens := float64(-1), float64(-1)
	for {
		event, err := decoder.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode Anthropic SSE: %v", err)
		}
		if event.Done {
			t.Fatal("Anthropic stream must not emit OpenAI [DONE]")
		}
		eventNames = append(eventNames, event.Event)
		var data map[string]any
		if err := json.Unmarshal([]byte(event.Data), &data); err != nil {
			t.Fatalf("event JSON: %v; %q", err, event.Data)
		}
		if strings.Contains(event.Data, testFullModel) || strings.Contains(event.Data, testAPIToken) {
			t.Fatalf("stream leaked provider data: %q", event.Data)
		}
		switch event.Event {
		case "message_start":
			message := data["message"].(map[string]any)
			if message["model"] != "live-model" || message["role"] != "assistant" {
				t.Fatalf("message_start = %#v", data)
			}
		case "content_block_start":
			index := int(data["index"].(float64))
			block := data["content_block"].(map[string]any)
			if block["type"] == "tool_use" {
				toolNames[index] = block["name"].(string)
				toolIDs[index] = block["id"].(string)
			}
		case "content_block_delta":
			index := int(data["index"].(float64))
			delta := data["delta"].(map[string]any)
			switch delta["type"] {
			case "text_delta":
				textOutput.WriteString(delta["text"].(string))
			case "input_json_delta":
				toolArguments[index].WriteString(delta["partial_json"].(string))
			}
		case "message_delta":
			stopReason = data["delta"].(map[string]any)["stop_reason"].(string)
			usage := data["usage"].(map[string]any)
			inputTokens = usage["input_tokens"].(float64)
			outputTokens = usage["output_tokens"].(float64)
		}
	}
	if len(eventNames) < 10 || eventNames[0] != "message_start" || eventNames[len(eventNames)-2] != "message_delta" || eventNames[len(eventNames)-1] != "message_stop" {
		t.Fatalf("event order = %#v", eventNames)
	}
	if textOutput.String() != "I'll check." || stopReason != "tool_use" || inputTokens != 9 || outputTokens != 7 {
		t.Fatalf("stream result text=%q stop=%q usage=%v/%v", textOutput.String(), stopReason, inputTokens, outputTokens)
	}
	if toolNames[1] != "weather" || toolIDs[1] != "call_weather" || toolArguments[1].String() != `{"city":"Paris"}` {
		t.Fatalf("weather tool = %q/%q/%q", toolNames[1], toolIDs[1], toolArguments[1].String())
	}
	if toolNames[2] != "time" || toolIDs[2] != "call_time" || toolArguments[2].String() != `{"zone":"UTC"}` {
		t.Fatalf("time tool = %q/%q/%q", toolNames[2], toolIDs[2], toolArguments[2].String())
	}
}

func TestAnthropicTextStreamingLifecycleAndStopReasons(t *testing.T) {
	for _, test := range []struct {
		name             string
		finishReason     string
		stopSequence     string
		wantStopReason   string
		wantStopSequence any
	}{
		{name: "end turn", finishReason: "stop", wantStopReason: "end_turn"},
		{name: "max tokens", finishReason: "length", wantStopReason: "max_tokens"},
		{name: "stop sequence", finishReason: "stop", stopSequence: "END", wantStopReason: "stop_sequence", wantStopSequence: "END"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
					writeTestCatalog(response, testFullModel)
					return
				}
				response.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(response, `data: {"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`+"\n\n")
				_, _ = io.WriteString(response, `data: {"choices":[{"index":0,"delta":{"content":"hel"},"finish_reason":null}]}`+"\n\n")
				stopSequenceField := ""
				if test.stopSequence != "" {
					stopSequenceField = fmt.Sprintf(`,"stop_sequence":%q`, test.stopSequence)
				}
				_, _ = io.WriteString(response, `data: {"choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":"`+test.finishReason+`"`+stopSequenceField+`}]}`+"\n\n")
				_, _ = io.WriteString(response, `data: {"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`+"\n\n")
				_, _ = io.WriteString(response, "data: [DONE]\n\n")
			}))
			defer server.Close()
			result := performRequest(openAITestHandler(t, server.URL, nil), http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validAnthropicBody(`"stream":true`)))
			if result.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
			}
			decoder := sse.NewDecoder(bytes.NewReader(result.Body.Bytes()), sse.DefaultMaxEventBytes)
			var names []string
			var text strings.Builder
			stopReason := ""
			var stopSequence any
			for {
				event, err := decoder.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				names = append(names, event.Event)
				var data map[string]any
				if err := json.Unmarshal([]byte(event.Data), &data); err != nil {
					t.Fatal(err)
				}
				if event.Event == "content_block_delta" {
					text.WriteString(data["delta"].(map[string]any)["text"].(string))
				}
				if event.Event == "message_delta" {
					delta := data["delta"].(map[string]any)
					stopReason = delta["stop_reason"].(string)
					stopSequence = delta["stop_sequence"]
				}
			}
			wantNames := []string{"message_start", "content_block_start", "content_block_delta", "content_block_delta", "content_block_stop", "message_delta", "message_stop"}
			if fmt.Sprint(names) != fmt.Sprint(wantNames) || text.String() != "hello" || stopReason != test.wantStopReason || stopSequence != test.wantStopSequence {
				t.Fatalf("events=%#v text=%q stop=%q/%#v", names, text.String(), stopReason, stopSequence)
			}
		})
	}
}

func TestAnthropicVersionDefaultsAndExplicitVersionWorks(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		inferenceCalls.Add(1)
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	for _, headers := range []http.Header{
		{"X-Api-Key": {testGatewayKey}, "Content-Type": {"application/json"}},
		anthropicRequestHeaders(),
	} {
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", headers, strings.NewReader(validAnthropicBody("")))
		if result.Code != http.StatusOK {
			t.Fatalf("version response = %d %q", result.Code, result.Body.String())
		}
	}
	if inferenceCalls.Load() != 2 {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestAnthropicRejectsUnsupportedAndInvalidRequestsLocally(t *testing.T) {
	var upstreamCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		upstreamCalls.Add(1)
		response.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	tests := []struct {
		name    string
		body    string
		headers http.Header
	}{
		{name: "missing fields", body: `{}`, headers: anthropicRequestHeaders()},
		{name: "unknown version", body: validAnthropicBody(""), headers: http.Header{"X-Api-Key": {testGatewayKey}, "Anthropic-Version": {"2099-01-01"}}},
		{name: "empty explicit version", body: validAnthropicBody(""), headers: http.Header{"X-Api-Key": {testGatewayKey}, "Anthropic-Version": {""}}},
		{name: "beta semantics", body: validAnthropicBody(""), headers: http.Header{"X-Api-Key": {testGatewayKey}, "Anthropic-Beta": {"tools-2099"}}},
		{name: "thinking", body: validAnthropicBody(`"thinking":{"type":"enabled","budget_tokens":1024}`), headers: anthropicRequestHeaders()},
		{name: "image block", body: `{"model":"live-model","max_tokens":10,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64"}}]}]}`, headers: anthropicRequestHeaders()},
		{name: "server tool", body: validAnthropicBody(`"tools":[{"type":"web_search_20250305","name":"web_search","input_schema":{"type":"object"}}]`), headers: anthropicRequestHeaders()},
		{name: "invalid auto tool choice name", body: validAnthropicBody(`"tools":[{"name":"x","input_schema":{"type":"object"}}],"tool_choice":{"type":"auto","name":"x"}`), headers: anthropicRequestHeaders()},
		{name: "invalid none parallel flag", body: validAnthropicBody(`"tool_choice":{"type":"none","disable_parallel_tool_use":true}`), headers: anthropicRequestHeaders()},
		{name: "unknown tool result", body: `{"model":"live-model","max_tokens":10,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"missing","content":"x"}]}]}`, headers: anthropicRequestHeaders()},
		{name: "unresolved tool use", body: `{"model":"live-model","max_tokens":10,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_x","name":"x","input":{}}]}]}`, headers: anthropicRequestHeaders()},
		{name: "unknown field", body: validAnthropicBody(`"future_feature":true`), headers: anthropicRequestHeaders()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", test.headers, strings.NewReader(test.body))
			if result.Code != http.StatusBadRequest || !strings.Contains(result.Body.String(), `"type":"invalid_request_error"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
		})
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("invalid requests reached upstream %d times", upstreamCalls.Load())
	}
}

func TestAnthropicMapsModelAndUpstreamErrorsWithoutLeaks(t *testing.T) {
	validBody := validAnthropicBody("")
	t.Run("model conflict", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			writeTestCatalog(response, "@cf/one/live-model", "@cf/two/live-model")
		}))
		defer server.Close()
		result := performRequest(openAITestHandler(t, server.URL, nil), http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validBody))
		if result.Code != http.StatusConflict || !strings.Contains(result.Body.String(), `"type":"conflict_error"`) {
			t.Fatalf("conflict = %d %q", result.Code, result.Body.String())
		}
	})
	t.Run("model not found", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			writeTestCatalog(response, "@cf/vendor/another-model")
		}))
		defer server.Close()
		result := performRequest(openAITestHandler(t, server.URL, nil), http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validBody))
		if result.Code != http.StatusNotFound || !strings.Contains(result.Body.String(), `"type":"not_found_error"`) {
			t.Fatalf("not found = %d %q", result.Code, result.Body.String())
		}
	})

	for _, test := range []struct {
		name       string
		status     int
		wantStatus int
		wantType   string
	}{
		{name: "upstream access denied", status: http.StatusForbidden, wantStatus: http.StatusForbidden, wantType: "permission_error"},
		{name: "rate limit", status: http.StatusTooManyRequests, wantStatus: http.StatusTooManyRequests, wantType: "rate_limit_error"},
		{name: "server failure", status: http.StatusInternalServerError, wantStatus: http.StatusBadGateway, wantType: "api_error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			secretBody := testFullModel + " " + testAPIToken + " private detail"
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
					writeTestCatalog(response, testFullModel)
					return
				}
				response.WriteHeader(test.status)
				_, _ = io.WriteString(response, secretBody)
			}))
			defer server.Close()
			result := performRequest(openAITestHandler(t, server.URL, nil), http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validBody))
			if result.Code != test.wantStatus || !strings.Contains(result.Body.String(), `"type":"`+test.wantType+`"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
			for _, forbidden := range []string{testFullModel, testAPIToken, testAccountID, secretBody} {
				if strings.Contains(result.Body.String(), forbidden) {
					t.Fatalf("response leaked %q: %q", forbidden, result.Body.String())
				}
			}
		})
	}
}

func TestAnthropicTimeoutAndMalformedStreamUseProtocolErrors(t *testing.T) {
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
		handler := openAITestHandler(t, server.URL, func(options *cloudflareai.Options) { options.InferenceTimeout = 20 * time.Millisecond })
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validAnthropicBody("")))
		if result.Code != http.StatusGatewayTimeout || !strings.Contains(result.Body.String(), `"type":"timeout_error"`) {
			t.Fatalf("timeout = %d %q", result.Code, result.Body.String())
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			_, _ = io.WriteString(response, "{"+testFullModel+testAPIToken)
		}))
		defer server.Close()
		result := performRequest(openAITestHandler(t, server.URL, nil), http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validAnthropicBody("")))
		if result.Code != http.StatusBadGateway || !strings.Contains(result.Body.String(), `"type":"api_error"`) {
			t.Fatalf("malformed JSON = %d %q", result.Code, result.Body.String())
		}
		if strings.Contains(result.Body.String(), testFullModel) || strings.Contains(result.Body.String(), testAPIToken) {
			t.Fatalf("malformed response leaked provider data: %q", result.Body.String())
		}
	})

	t.Run("malformed stream", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			response.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(response, "data: {malformed "+testFullModel+" "+testAPIToken+"\n\n")
		}))
		defer server.Close()
		result := performRequest(openAITestHandler(t, server.URL, nil), http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validAnthropicBody(`"stream":true`)))
		if result.Code != http.StatusOK {
			t.Fatalf("stream status = %d %q", result.Code, result.Body.String())
		}
		decoder := sse.NewDecoder(bytes.NewReader(result.Body.Bytes()), sse.DefaultMaxEventBytes)
		start, err := decoder.Next()
		if err != nil || start.Event != "message_start" {
			t.Fatalf("start event = %#v, err = %v", start, err)
		}
		errorEvent, err := decoder.Next()
		if err != nil || errorEvent.Event != "error" || !strings.Contains(errorEvent.Data, `"type":"api_error"`) {
			t.Fatalf("error event = %#v, err = %v", errorEvent, err)
		}
		for _, forbidden := range []string{testFullModel, testAPIToken, testAccountID} {
			if strings.Contains(result.Body.String(), forbidden) {
				t.Fatalf("stream leaked %q: %q", forbidden, result.Body.String())
			}
		}
	})
}

func TestAnthropicCancellationStopsUpstream(t *testing.T) {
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
	request := httptest.NewRequest(http.MethodPost, "https://gateway.example/v1/messages", strings.NewReader(validAnthropicBody(`"stream":true`))).WithContext(requestContext)
	request.Header = anthropicRequestHeaders()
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

func TestAnthropicSupportsConcurrentRealtimeResolution(t *testing.T) {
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
			"choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	const requestCount = 64
	var wait sync.WaitGroup
	failures := make(chan error, requestCount)
	for range requestCount {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/messages", anthropicRequestHeaders(), strings.NewReader(validAnthropicBody("")))
			if result.Code != http.StatusOK || strings.Contains(result.Body.String(), testFullModel) {
				failures <- fmt.Errorf("response = %d %q", result.Code, result.Body.String())
			}
		}()
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if catalogCalls.Load() != requestCount || inferenceCalls.Load() != requestCount {
		t.Fatalf("catalog/inference calls = %d/%d, want %d/%d", catalogCalls.Load(), inferenceCalls.Load(), requestCount, requestCount)
	}
}

func TestAnthropicStopReasonMappings(t *testing.T) {
	stopSequence := "END"
	tests := []struct {
		finish string
		tools  []functionToolCall
		want   string
		stop   *string
		value  any
	}{
		{finish: "stop", want: "end_turn"},
		{finish: "stop", want: "stop_sequence", stop: &stopSequence, value: "END"},
		{finish: "length", want: "max_tokens"},
		{finish: "content_filter", want: "refusal"},
		{finish: "tool_calls", tools: []functionToolCall{{ID: "call_x", Name: "x", Arguments: `{}`}}, want: "tool_use"},
	}
	for _, test := range tests {
		finish := test.finish
		got, value, err := anthropicStopReason(chatCompletionChoice{FinishReason: &finish, StopSequence: test.stop, ToolCalls: test.tools})
		if err != nil || got != test.want || value != test.value {
			t.Fatalf("finish %q => %q/%#v, %v", test.finish, got, value, err)
		}
	}
}
