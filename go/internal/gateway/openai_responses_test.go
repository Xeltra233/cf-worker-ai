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

type decodedResponsesEvent struct {
	name string
	body map[string]any
}

func decodeResponsesEvents(t *testing.T, body []byte) []decodedResponsesEvent {
	t.Helper()
	decoder := sse.NewDecoder(bytes.NewReader(body), sse.DefaultMaxEventBytes)
	result := make([]decodedResponsesEvent, 0)
	var expectedSequence float64
	for {
		event, err := decoder.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode Responses SSE: %v", err)
		}
		if event.Done {
			t.Fatal("Responses stream unexpectedly used [DONE]")
		}
		var value map[string]any
		if err := json.Unmarshal([]byte(event.Data), &value); err != nil {
			t.Fatalf("decode Responses event JSON: %v; data = %q", err, event.Data)
		}
		name, ok := value["type"].(string)
		if !ok || name == "" || event.Event != name {
			t.Fatalf("event name mismatch: SSE=%q body=%#v", event.Event, value["type"])
		}
		sequence, ok := value["sequence_number"].(float64)
		if !ok || sequence != expectedSequence {
			t.Fatalf("sequence = %#v, want %v for %q", value["sequence_number"], expectedSequence, name)
		}
		expectedSequence++
		result = append(result, decodedResponsesEvent{name: name, body: value})
	}
	return result
}

func responsesEventNames(events []decodedResponsesEvent) []string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.name)
	}
	return names
}

func nativeResponseBody(status string, output []any, usage any) map[string]any {
	return map[string]any{
		"id":                   "resp_upstream",
		"object":               "response",
		"created_at":           100,
		"status":               status,
		"completed_at":         101,
		"error":                nil,
		"incomplete_details":   nil,
		"instructions":         nil,
		"max_output_tokens":    nil,
		"model":                testFullModel,
		"output":               output,
		"parallel_tool_calls":  true,
		"previous_response_id": nil,
		"store":                false,
		"temperature":          1,
		"text":                 map[string]any{"format": map[string]string{"type": "text"}},
		"tool_choice":          "auto",
		"tools":                []any{},
		"top_p":                1,
		"truncation":           "disabled",
		"usage":                usage,
		"metadata":             map[string]any{},
	}
}

func TestOpenAIResponsesNativeNonStreamingSupportsStringAndTextItems(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/ai/models/search"):
			writeTestCatalog(response, testFullModel)
		case strings.HasSuffix(request.URL.Path, "/ai/v1/responses"):
			call := inferenceCalls.Add(1)
			var upstream map[string]any
			if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
				t.Fatalf("decode native request: %v", err)
			}
			if upstream["model"] != testFullModel || upstream["stream"] != false {
				t.Errorf("native model/stream = %#v/%#v", upstream["model"], upstream["stream"])
			}
			if instructions, found := upstream["instructions"]; found && instructions != "Be concise" {
				t.Errorf("instructions = %#v", instructions)
			}
			if call == 3 {
				if upstream["previous_response_id"] != "resp_previous" {
					t.Errorf("previous_response_id = %#v", upstream["previous_response_id"])
				}
				if _, found := upstream["input"]; found {
					t.Errorf("previous-response request unexpectedly included input: %#v", upstream["input"])
				}
			}
			output := []any{map[string]any{
				"id": "msg_upstream", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{
					"type": "output_text", "text": "hello", "annotations": []any{}, "provider_debug": testFullModel,
				}},
				"provider_debug": testAPIToken,
			}}
			body := nativeResponseBody("completed", output, map[string]int{"input_tokens": 7, "output_tokens": 3, "total_tokens": 10})
			body["provider_debug"] = testFullModel
			_ = json.NewEncoder(response).Encode(body)
		default:
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	requests := []string{
		`{"model":"live-model","input":"hello"}`,
		`{"model":"live-model","instructions":"Be concise","input":[{"role":"developer","content":[{"type":"input_text","text":"Policy"}]},{"type":"message","role":"user","content":"hello"}],"max_output_tokens":64,"store":false,"metadata":{"tag":"test"},"text":{"format":{"type":"text"}},"truncation":"disabled"}`,
		`{"model":"live-model","previous_response_id":"resp_previous"}`,
	}
	for _, requestBody := range requests {
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(requestBody))
		if result.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
		}
		body := decodeJSONResponse(t, result)
		if body["object"] != "response" || body["model"] != "live-model" || body["status"] != "completed" {
			t.Fatalf("native response identity = %#v", body)
		}
		usage := body["usage"].(map[string]any)
		if usage["input_tokens"] != float64(7) || usage["output_tokens"] != float64(3) || usage["total_tokens"] != float64(10) {
			t.Fatalf("Responses usage = %#v", usage)
		}
		if strings.Contains(result.Body.String(), "@cf/") || strings.Contains(result.Body.String(), "provider_debug") || strings.Contains(result.Body.String(), testAPIToken) {
			t.Fatalf("native response leaked provider data: %q", result.Body.String())
		}
	}
	if inferenceCalls.Load() != int64(len(requests)) {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestOpenAIResponsesFunctionToolsCompleteTwoRequestLoop(t *testing.T) {
	var chatCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		if !strings.HasSuffix(request.URL.Path, "/ai/v1/chat/completions") {
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
		call := chatCalls.Add(1)
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if upstream["model"] != testFullModel || upstream["stream"] != false {
			t.Errorf("translated model/stream = %#v/%#v", upstream["model"], upstream["stream"])
		}
		messages := upstream["messages"].([]any)
		if len(messages) < 2 || messages[0].(map[string]any)["role"] != "developer" || messages[1].(map[string]any)["role"] != "user" {
			t.Errorf("translated messages = %#v", messages)
		}
		if call == 1 {
			tools := upstream["tools"].([]any)
			function := tools[0].(map[string]any)["function"].(map[string]any)
			if function["name"] != "weather" || function["description"] != "Get weather" {
				t.Errorf("translated tool = %#v", tools[0])
			}
			choice := upstream["tool_choice"].(map[string]any)["function"].(map[string]any)
			if choice["name"] != "weather" || upstream["parallel_tool_calls"] != true {
				t.Errorf("translated tool choice = %#v / %#v", upstream["tool_choice"], upstream["parallel_tool_calls"])
			}
			_ = json.NewEncoder(response).Encode(map[string]any{
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
						"id": "call_weather", "type": "function", "function": map[string]string{"name": "weather", "arguments": `{"city":"Paris"}`},
					}}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 9, "completion_tokens": 2, "total_tokens": 11},
			})
			return
		}
		if call != 2 {
			t.Fatalf("unexpected chat call %d", call)
		}
		if len(messages) != 4 {
			t.Fatalf("continuation messages = %#v", messages)
		}
		assistant := messages[2].(map[string]any)
		toolCalls := assistant["tool_calls"].([]any)
		if toolCalls[0].(map[string]any)["id"] != "call_weather" {
			t.Fatalf("assistant tool call = %#v", assistant)
		}
		toolResult := messages[3].(map[string]any)
		if toolResult["role"] != "tool" || toolResult["tool_call_id"] != "call_weather" || toolResult["content"] != "sunny" {
			t.Fatalf("translated tool result = %#v", toolResult)
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]string{"role": "assistant", "content": "It is sunny."}, "finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 12, "completion_tokens": 4, "total_tokens": 16},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	toolDefinition := map[string]any{
		"type": "function", "name": "weather", "description": "Get weather", "strict": true,
		"parameters": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]string{"type": "string"}}},
	}
	firstRequest := map[string]any{
		"model": "live-model", "instructions": "Answer briefly", "input": "Weather?",
		"tools": []any{toolDefinition}, "tool_choice": map[string]string{"type": "function", "name": "weather"}, "parallel_tool_calls": true,
	}
	firstJSON, _ := json.Marshal(firstRequest)
	first := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), bytes.NewReader(firstJSON))
	if first.Code != http.StatusOK {
		t.Fatalf("first response = %d %q", first.Code, first.Body.String())
	}
	firstBody := decodeJSONResponse(t, first)
	if firstBody["model"] != "live-model" || firstBody["status"] != "completed" || !strings.HasPrefix(firstBody["id"].(string), "resp_") {
		t.Fatalf("first response identity = %#v", firstBody)
	}
	firstOutput := firstBody["output"].([]any)
	functionCall := firstOutput[0].(map[string]any)
	if functionCall["type"] != "function_call" || functionCall["call_id"] != "call_weather" || functionCall["name"] != "weather" {
		t.Fatalf("Responses function call = %#v", functionCall)
	}
	if strings.Contains(first.Body.String(), testFullModel) {
		t.Fatalf("first response leaked full model: %q", first.Body.String())
	}

	secondInput := []any{
		map[string]any{"role": "user", "content": "Weather?"},
		functionCall,
		map[string]any{"type": "function_call_output", "call_id": functionCall["call_id"], "output": "sunny"},
	}
	secondRequest := map[string]any{
		"model": "live-model", "instructions": "Answer briefly", "input": secondInput, "tools": []any{toolDefinition}, "tool_choice": "auto",
	}
	secondJSON, _ := json.Marshal(secondRequest)
	second := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), bytes.NewReader(secondJSON))
	if second.Code != http.StatusOK {
		t.Fatalf("second response = %d %q", second.Code, second.Body.String())
	}
	secondBody := decodeJSONResponse(t, second)
	message := secondBody["output"].([]any)[0].(map[string]any)
	content := message["content"].([]any)[0].(map[string]any)
	if message["type"] != "message" || content["text"] != "It is sunny." || secondBody["usage"].(map[string]any)["total_tokens"] != float64(16) {
		t.Fatalf("second Responses output = %#v", secondBody)
	}
	if chatCalls.Load() != 2 {
		t.Fatalf("chat calls = %d", chatCalls.Load())
	}
}

func TestOpenAIResponsesParallelFunctionCallsKeepCallIDs(t *testing.T) {
	var chatCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		call := chatCalls.Add(1)
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if call == 1 {
			if upstream["parallel_tool_calls"] != true || len(upstream["tools"].([]any)) != 2 {
				t.Errorf("parallel tool request = %#v", upstream)
			}
			_ = json.NewEncoder(response).Encode(map[string]any{
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{
						map[string]any{"id": "call_weather", "type": "function", "function": map[string]string{"name": "weather", "arguments": `{"city":"Paris"}`}},
						map[string]any{"id": "call_time", "type": "function", "function": map[string]string{"name": "time", "arguments": `{"zone":"UTC"}`}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]int{"prompt_tokens": 8, "completion_tokens": 4, "total_tokens": 12},
			})
			return
		}
		messages := upstream["messages"].([]any)
		if len(messages) != 4 {
			t.Fatalf("parallel continuation messages = %#v", messages)
		}
		assistantCalls := messages[1].(map[string]any)["tool_calls"].([]any)
		if len(assistantCalls) != 2 || assistantCalls[0].(map[string]any)["id"] != "call_weather" || assistantCalls[1].(map[string]any)["id"] != "call_time" {
			t.Fatalf("parallel assistant calls = %#v", assistantCalls)
		}
		if messages[2].(map[string]any)["tool_call_id"] != "call_weather" || messages[3].(map[string]any)["tool_call_id"] != "call_time" {
			t.Fatalf("parallel tool results = %#v", messages)
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]string{"role": "assistant", "content": "Paris is sunny; UTC is noon."}, "finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 14, "completion_tokens": 7, "total_tokens": 21},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	tools := []any{
		map[string]any{"type": "function", "name": "weather", "parameters": map[string]string{"type": "object"}},
		map[string]any{"type": "function", "name": "time", "parameters": map[string]string{"type": "object"}},
	}
	firstJSON, _ := json.Marshal(map[string]any{
		"model": "live-model", "input": "Run both", "tools": tools, "parallel_tool_calls": true,
	})
	first := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), bytes.NewReader(firstJSON))
	if first.Code != http.StatusOK {
		t.Fatalf("parallel first = %d %q", first.Code, first.Body.String())
	}
	firstOutput := decodeJSONResponse(t, first)["output"].([]any)
	if len(firstOutput) != 2 || firstOutput[0].(map[string]any)["call_id"] != "call_weather" || firstOutput[1].(map[string]any)["call_id"] != "call_time" {
		t.Fatalf("parallel Responses output = %#v", firstOutput)
	}
	continuation := []any{map[string]any{"role": "user", "content": "Run both"}}
	continuation = append(continuation, firstOutput...)
	continuation = append(continuation,
		map[string]any{"type": "function_call_output", "call_id": "call_weather", "output": "sunny"},
		map[string]any{"type": "function_call_output", "call_id": "call_time", "output": "noon"},
	)
	secondJSON, _ := json.Marshal(map[string]any{"model": "live-model", "input": continuation, "tools": tools})
	second := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), bytes.NewReader(secondJSON))
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), "Paris is sunny") {
		t.Fatalf("parallel second = %d %q", second.Code, second.Body.String())
	}
	if chatCalls.Load() != 2 {
		t.Fatalf("parallel chat calls = %d", chatCalls.Load())
	}
}

func TestOpenAIResponsesTranslatedStreamingBuildsTextAndFunctionEvents(t *testing.T) {
	var chatCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		if !strings.HasSuffix(request.URL.Path, "/ai/v1/chat/completions") {
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
		call := chatCalls.Add(1)
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if upstream["stream"] != true || upstream["model"] != testFullModel {
			t.Errorf("stream request = %#v", upstream)
		}
		streamOptions := upstream["stream_options"].(map[string]any)
		if streamOptions["include_usage"] != true {
			t.Errorf("stream options = %#v", streamOptions)
		}
		response.Header().Set("Content-Type", "text/event-stream")
		var fragments []string
		if call == 1 {
			fragments = []string{
				`data: {"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
				`data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}` + "\n\n",
				"data: [DONE]\n\n",
			}
		} else {
			fragments = []string{
				`data: {"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":"length"}]}` + "\n\n",
				`data: {"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}` + "\n\n",
				"data: [DONE]\n\n",
			}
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
	tool := `{"type":"function","name":"weather","parameters":{"type":"object"}}`

	functionResult := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","input":"Weather?","tools":[`+tool+`],"stream":true}`))
	if functionResult.Code != http.StatusOK {
		t.Fatalf("function stream = %d %q", functionResult.Code, functionResult.Body.String())
	}
	functionEvents := decodeResponsesEvents(t, functionResult.Body.Bytes())
	wantFunction := []string{
		"response.created", "response.in_progress", "response.output_item.added",
		"response.function_call_arguments.delta", "response.function_call_arguments.delta",
		"response.function_call_arguments.done", "response.output_item.done", "response.completed",
	}
	if fmt.Sprint(responsesEventNames(functionEvents)) != fmt.Sprint(wantFunction) {
		t.Fatalf("function event order = %v", responsesEventNames(functionEvents))
	}
	terminal := functionEvents[len(functionEvents)-1].body["response"].(map[string]any)
	callItem := terminal["output"].([]any)[0].(map[string]any)
	if callItem["call_id"] != "call_weather" || callItem["arguments"] != `{"city":"Paris"}` || terminal["usage"].(map[string]any)["total_tokens"] != float64(8) {
		t.Fatalf("function terminal response = %#v", terminal)
	}

	textResult := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","input":"Hello","tools":[`+tool+`],"stream":true}`))
	if textResult.Code != http.StatusOK {
		t.Fatalf("text stream = %d %q", textResult.Code, textResult.Body.String())
	}
	textEvents := decodeResponsesEvents(t, textResult.Body.Bytes())
	wantText := []string{
		"response.created", "response.in_progress", "response.output_item.added", "response.content_part.added",
		"response.output_text.delta", "response.output_text.delta", "response.output_text.done",
		"response.content_part.done", "response.output_item.done", "response.incomplete",
	}
	if fmt.Sprint(responsesEventNames(textEvents)) != fmt.Sprint(wantText) {
		t.Fatalf("text event order = %v", responsesEventNames(textEvents))
	}
	textTerminal := textEvents[len(textEvents)-1].body["response"].(map[string]any)
	message := textTerminal["output"].([]any)[0].(map[string]any)
	text := message["content"].([]any)[0].(map[string]any)["text"]
	if text != "Hello" || textTerminal["status"] != "incomplete" || textTerminal["completed_at"] != nil {
		t.Fatalf("text terminal response = %#v", textTerminal)
	}
	for _, body := range []string{functionResult.Body.String(), textResult.Body.String()} {
		if strings.Contains(body, testFullModel) || strings.Contains(body, "@cf/") {
			t.Fatalf("translated stream leaked full model: %q", body)
		}
	}
}

func TestOpenAIResponsesNativeStreamingSanitizesNamedEventsAndFragments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		if !strings.HasSuffix(request.URL.Path, "/ai/v1/responses") {
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if upstream["model"] != testFullModel || upstream["stream"] != true {
			t.Errorf("native stream request = %#v", upstream)
		}
		response.Header().Set("Content-Type", "text/event-stream")
		flusher := response.(http.Flusher)
		writeEvent := func(name string, body map[string]any) {
			body["type"] = name
			body["sequence_number"] = 999
			encoded, _ := json.Marshal(body)
			fragment := "event: " + name + "\n" + "data: " + string(encoded) + "\n\n"
			first := len(fragment) / 3
			second := first * 2
			_, _ = io.WriteString(response, fragment[:first])
			flusher.Flush()
			_, _ = io.WriteString(response, fragment[first:second])
			flusher.Flush()
			_, _ = io.WriteString(response, fragment[second:])
			flusher.Flush()
		}
		created := nativeResponseBody("in_progress", []any{}, nil)
		created["completed_at"] = nil
		created["provider_debug"] = testAPIToken
		writeEvent("response.created", map[string]any{"response": created})
		progress := nativeResponseBody("in_progress", []any{}, nil)
		progress["completed_at"] = nil
		writeEvent("response.in_progress", map[string]any{"response": progress})
		item := map[string]any{"id": "msg_upstream", "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}, "provider_debug": testFullModel}
		writeEvent("response.output_item.added", map[string]any{"output_index": 0, "item": item})
		writeEvent("response.output_text.delta", map[string]any{"item_id": "msg_upstream", "output_index": 0, "content_index": 0, "delta": "Hello"})
		writeEvent("response.output_text.done", map[string]any{"item_id": "msg_upstream", "output_index": 0, "content_index": 0, "text": "Hello"})
		doneItem := map[string]any{
			"id": "msg_upstream", "type": "message", "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": "Hello", "annotations": []any{}, "provider_debug": testAPIToken}},
		}
		writeEvent("response.output_item.done", map[string]any{"output_index": 0, "item": doneItem})
		terminal := nativeResponseBody("completed", []any{doneItem}, map[string]int{"input_tokens": 3, "output_tokens": 1, "total_tokens": 4})
		terminal["provider_debug"] = testFullModel
		writeEvent("response.completed", map[string]any{"response": terminal})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","input":"hello","stream":true}`))
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	events := decodeResponsesEvents(t, result.Body.Bytes())
	want := []string{
		"response.created", "response.in_progress", "response.output_item.added", "response.output_text.delta",
		"response.output_text.done", "response.output_item.done", "response.completed",
	}
	if fmt.Sprint(responsesEventNames(events)) != fmt.Sprint(want) {
		t.Fatalf("native event order = %v", responsesEventNames(events))
	}
	completed := events[len(events)-1].body["response"].(map[string]any)
	if completed["model"] != "live-model" || completed["usage"].(map[string]any)["total_tokens"] != float64(4) {
		t.Fatalf("native terminal = %#v", completed)
	}
	if strings.Contains(result.Body.String(), "@cf/") || strings.Contains(result.Body.String(), "provider_debug") || strings.Contains(result.Body.String(), testAPIToken) {
		t.Fatalf("native stream leaked provider data: %q", result.Body.String())
	}
}

func TestOpenAIResponsesNativeStreamingCancellationStopsUpstream(t *testing.T) {
	upstreamStarted := make(chan struct{})
	upstreamCancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		response.Header().Set("Content-Type", "text/event-stream")
		body := nativeResponseBody("in_progress", []any{}, nil)
		body["completed_at"] = nil
		event := map[string]any{"type": "response.created", "sequence_number": 0, "response": body}
		encoded, _ := json.Marshal(event)
		_, _ = fmt.Fprintf(response, "event: response.created\ndata: %s\n\n", encoded)
		response.(http.Flusher).Flush()
		close(upstreamStarted)
		<-request.Context().Done()
		close(upstreamCancelled)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	requestContext, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodPost, "https://gateway.example/v1/responses", strings.NewReader(`{"model":"live-model","input":"hello","stream":true}`)).WithContext(requestContext)
	request.Header = openAIRequestHeaders()
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(response, request)
		close(done)
	}()
	select {
	case <-upstreamStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("native Responses stream did not start")
	}
	cancel()
	select {
	case <-upstreamCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("native Responses upstream was not cancelled")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Responses handler did not return after cancellation")
	}
}

func TestOpenAIResponsesRejectsUnsupportedAndInvalidToolFeaturesLocally(t *testing.T) {
	var upstreamCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		upstreamCalls.Add(1)
		response.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	tests := []struct {
		name string
		body string
		code string
	}{
		{name: "built-in tool", body: `{"model":"live-model","input":"hello","tools":[{"type":"web_search"}]}`, code: "unsupported_feature"},
		{name: "previous response with tools", body: `{"model":"live-model","input":"hello","previous_response_id":"resp_previous","tools":[{"type":"function","name":"weather"}]}`, code: "unsupported_feature"},
		{name: "image input", body: `{"model":"live-model","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.invalid/image.png"}]}]}`, code: "unsupported_feature"},
		{name: "orphan output", body: `{"model":"live-model","input":[{"type":"function_call_output","call_id":"call_missing","output":"done"}]}`, code: "invalid_request"},
		{name: "unknown forced tool", body: `{"model":"live-model","input":"hello","tools":[{"type":"function","name":"weather"}],"tool_choice":{"type":"function","name":"missing"}}`, code: "invalid_request"},
		{name: "translated storage", body: `{"model":"live-model","input":"hello","tools":[{"type":"function","name":"weather"}],"store":true}`, code: "unsupported_feature"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(test.body))
			if result.Code != http.StatusBadRequest || !strings.Contains(result.Body.String(), `"code":"`+test.code+`"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
		})
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("locally rejected requests reached upstream %d times", upstreamCalls.Load())
	}
}

func TestOpenAIResponsesModelConflictAndMissingStayLocal(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, "@cf/one/shared", "@cf/two/shared", testFullModel)
			return
		}
		inferenceCalls.Add(1)
		response.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	for _, test := range []struct {
		model  string
		status int
		code   string
	}{
		{model: "shared", status: http.StatusConflict, code: "model_name_conflict"},
		{model: "missing", status: http.StatusNotFound, code: "model_not_found"},
	} {
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(fmt.Sprintf(`{"model":%q,"input":"hello"}`, test.model)))
		if result.Code != test.status || !strings.Contains(result.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(result.Body.String(), "@cf/") {
			t.Fatalf("model %q response = %d %q", test.model, result.Code, result.Body.String())
		}
	}
	if inferenceCalls.Load() != 0 {
		t.Fatalf("unresolved Responses requests reached inference %d times", inferenceCalls.Load())
	}
}

func TestOpenAIResponsesUpstreamErrorsAndMalformedDataAreSafe(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "authentication 401", status: http.StatusUnauthorized, body: testFullModel + " " + testAPIToken, wantStatus: http.StatusBadGateway, wantCode: "upstream_authentication_error"},
		{name: "authentication 403", status: http.StatusForbidden, body: testFullModel + " " + testAPIToken, wantStatus: http.StatusBadGateway, wantCode: "upstream_authentication_error"},
		{name: "rate limit", status: http.StatusTooManyRequests, body: "private rate details", wantStatus: http.StatusTooManyRequests, wantCode: "rate_limit_exceeded"},
		{name: "server", status: http.StatusInternalServerError, body: testFullModel, wantStatus: http.StatusBadGateway, wantCode: "upstream_unavailable"},
		{name: "malformed JSON", status: http.StatusOK, body: "{", wantStatus: http.StatusBadGateway, wantCode: "invalid_upstream_response"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
					writeTestCatalog(response, testFullModel)
					return
				}
				response.WriteHeader(test.status)
				_, _ = io.WriteString(response, test.body)
			}))
			defer server.Close()
			handler := openAITestHandler(t, server.URL, nil)
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","input":"hello"}`))
			if result.Code != test.wantStatus || !strings.Contains(result.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
			forbiddenValues := []string{testFullModel, testAPIToken, testAccountID}
			if len(test.body) > 8 {
				forbiddenValues = append(forbiddenValues, test.body)
			}
			for _, forbidden := range forbiddenValues {
				if forbidden != "" && strings.Contains(result.Body.String(), forbidden) {
					t.Fatalf("response leaked %q: %q", forbidden, result.Body.String())
				}
			}
		})
	}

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
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","input":"hello"}`))
		if result.Code != http.StatusGatewayTimeout || !strings.Contains(result.Body.String(), `"code":"upstream_timeout"`) {
			t.Fatalf("timeout response = %d %q", result.Code, result.Body.String())
		}
	})

	t.Run("malformed stream", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			response.Header().Set("Content-Type", "text/event-stream")
			created := nativeResponseBody("in_progress", []any{}, nil)
			created["completed_at"] = nil
			encoded, _ := json.Marshal(map[string]any{"type": "response.created", "sequence_number": 0, "response": created})
			_, _ = fmt.Fprintf(response, "event: response.created\ndata: %s\n\n", encoded)
			_, _ = io.WriteString(response, "data: {malformed "+testFullModel+" "+testAPIToken+"\n\n")
		}))
		defer server.Close()
		handler := openAITestHandler(t, server.URL, nil)
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","input":"hello","stream":true}`))
		if result.Code != http.StatusOK {
			t.Fatalf("malformed stream status = %d %q", result.Code, result.Body.String())
		}
		events := decodeResponsesEvents(t, result.Body.Bytes())
		if fmt.Sprint(responsesEventNames(events)) != fmt.Sprint([]string{"response.created", "error"}) || events[1].body["code"] != "invalid_upstream_response" {
			t.Fatalf("malformed stream events = %#v", events)
		}
		for _, forbidden := range []string{testFullModel, testAPIToken, testAccountID} {
			if strings.Contains(result.Body.String(), forbidden) {
				t.Fatalf("malformed stream leaked %q: %q", forbidden, result.Body.String())
			}
		}
	})
}

func TestOpenAIResponsesSupportsConcurrentNativeAndTranslatedRequests(t *testing.T) {
	var catalogCalls atomic.Int64
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			catalogCalls.Add(1)
			writeTestCatalog(response, testFullModel)
			return
		}
		inferenceCalls.Add(1)
		if strings.HasSuffix(request.URL.Path, "/ai/v1/responses") {
			output := []any{map[string]any{
				"id": "msg_native", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "native", "annotations": []any{}}},
			}}
			_ = json.NewEncoder(response).Encode(nativeResponseBody("completed", output, map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}))
			return
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]string{"role": "assistant", "content": "translated"}, "finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	const requestCount = 64
	var wait sync.WaitGroup
	failures := make(chan error, requestCount)
	for index := 0; index < requestCount; index++ {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			body := `{"model":"live-model","input":"hello"}`
			if index%2 == 1 {
				body = `{"model":"live-model","input":"hello","tools":[{"type":"function","name":"noop","parameters":{"type":"object"}}]}`
			}
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/responses", openAIRequestHeaders(), strings.NewReader(body))
			if result.Code != http.StatusOK || strings.Contains(result.Body.String(), testFullModel) || strings.Contains(result.Body.String(), "@cf/") {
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
