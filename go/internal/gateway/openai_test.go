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
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

const testFullModel = "@cf/test-vendor/live-model"

func openAITestHandler(t *testing.T, upstreamURL string, configure func(*cloudflareai.Options)) http.Handler {
	t.Helper()
	options := cloudflareai.Options{
		APIBaseURL:       upstreamURL,
		CatalogTimeout:   2 * time.Second,
		InferenceTimeout: 2 * time.Second,
	}
	if configure != nil {
		configure(&options)
	}
	return newHandler(validTestEnv(), func(config Config) (cloudflareAIClient, error) {
		return cloudflareai.NewClient(config.AccountID, config.APIToken, options)
	})
}

func openAIRequestHeaders() http.Header {
	return http.Header{
		"Authorization": {"Bearer " + testGatewayKey},
		"Content-Type":  {"application/json"},
	}
}

func writeTestCatalog(response http.ResponseWriter, names ...string) {
	result := make([]map[string]string, 0, len(names))
	for _, name := range names {
		result = append(result, map[string]string{"name": name})
	}
	_ = json.NewEncoder(response).Encode(map[string]any{
		"success": true,
		"result":  result,
		"result_info": map[string]int{
			"page": 1, "per_page": 100, "total_pages": 1,
		},
	})
}

func decodeJSONResponse(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v; body = %q", err, response.Body.String())
	}
	return body
}

func TestOpenAIModelsRefreshAndExposeOnlyShortNames(t *testing.T) {
	var catalogCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/accounts/"+testAccountID+"/ai/models/search" {
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
		call := catalogCalls.Add(1)
		if call == 1 {
			writeTestCatalog(response, "@cf/vendor/zeta", "@cf/vendor/alpha")
			return
		}
		writeTestCatalog(response, "@cf/another/beta")
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	first := performRequest(handler, http.MethodGet, "https://gateway.example/v1/models", openAIRequestHeaders(), nil)
	second := performRequest(handler, http.MethodGet, "https://gateway.example/v1/models", openAIRequestHeaders(), nil)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("statuses = %d, %d", first.Code, second.Code)
	}
	firstBody := decodeJSONResponse(t, first)
	secondBody := decodeJSONResponse(t, second)
	firstData := firstBody["data"].([]any)
	if got := []string{firstData[0].(map[string]any)["id"].(string), firstData[1].(map[string]any)["id"].(string)}; !reflect.DeepEqual(got, []string{"alpha", "zeta"}) {
		t.Fatalf("first model IDs = %#v", got)
	}
	secondData := secondBody["data"].([]any)
	if len(secondData) != 1 || secondData[0].(map[string]any)["id"] != "beta" {
		t.Fatalf("second models = %#v", secondData)
	}
	for _, body := range []string{first.Body.String(), second.Body.String()} {
		if strings.Contains(body, "@cf/") || strings.Contains(body, "vendor") || strings.Contains(body, "another") {
			t.Fatalf("model response leaked an upstream name: %q", body)
		}
	}
	if catalogCalls.Load() != 2 {
		t.Fatalf("catalog calls = %d, want 2", catalogCalls.Load())
	}
}

func TestOpenAIModelConflictAndNotFoundNeverReachInference(t *testing.T) {
	var inferenceCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, "@cf/one/shared", "@cf/two/shared", "@cf/vendor/available")
			return
		}
		inferenceCalls.Add(1)
		response.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	models := performRequest(handler, http.MethodGet, "https://gateway.example/v1/models", openAIRequestHeaders(), nil)
	if models.Code != http.StatusOK || strings.Contains(models.Body.String(), "shared") || !strings.Contains(models.Body.String(), "available") {
		t.Fatalf("conflicting model directory = %d %q", models.Code, models.Body.String())
	}

	for _, test := range []struct {
		model  string
		status int
		code   string
	}{
		{model: "shared", status: http.StatusConflict, code: "model_name_conflict"},
		{model: "missing", status: http.StatusNotFound, code: "model_not_found"},
	} {
		body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]}`, test.model)
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(body))
		if result.Code != test.status || !strings.Contains(result.Body.String(), `"code":"`+test.code+`"`) {
			t.Fatalf("model %q response = %d %q", test.model, result.Code, result.Body.String())
		}
		if strings.Contains(result.Body.String(), "@cf/") {
			t.Fatalf("model error leaked full name: %q", result.Body.String())
		}
	}
	if inferenceCalls.Load() != 0 {
		t.Fatalf("inference calls = %d", inferenceCalls.Load())
	}
}

func TestOpenAIChatNonStreamingSanitizesToolsAndResponse(t *testing.T) {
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
				"id":      "chatcmpl-upstream",
				"object":  "chat.completion",
				"created": 1,
				"model":   testFullModel,
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": nil,
						"tool_calls": []any{map[string]any{
							"id": "call_weather", "type": "function",
							"function": map[string]string{"name": "weather", "arguments": `{"city":"Paris"}`},
						}},
						"provider_debug": testFullModel,
					},
					"finish_reason": "tool_calls",
				}},
				"usage":          map[string]int{"prompt_tokens": 11, "completion_tokens": 4, "total_tokens": 15},
				"provider_debug": testFullModel,
			})
		default:
			t.Fatalf("unexpected path %q", request.URL.Path)
		}
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)

	requestBody := `{
      "model":"live-model",
      "messages":[
        {"role":"system","content":"Be useful","extra":null},
        {"role":"user","content":"Weather?","provider_field":"drop-me"},
        {"role":"assistant","content":null,"tool_calls":[{"id":"call_weather","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"},"readonly":null}]},
        {"role":"tool","tool_call_id":"call_weather","content":"sunny","name":"weather","extra":"drop-me"}
      ],
      "tools":[{"type":"function","function":{"name":"weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}},"strict":true,"unknown":null},"unknown":"drop"}],
      "tool_choice":{"type":"function","function":{"name":"weather","unknown":"drop"}},
      "parallel_tool_calls":true,
      "response_format":{"type":"json_object"},
      "temperature":0
    }`
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(requestBody))
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	if captured["model"] != testFullModel || captured["stream"] != false {
		t.Fatalf("upstream model/stream = %#v / %#v", captured["model"], captured["stream"])
	}
	capturedJSON, _ := json.Marshal(captured)
	for _, forbidden := range []string{"provider_field", "readonly", `"unknown"`, `"extra"`} {
		if strings.Contains(string(capturedJSON), forbidden) {
			t.Fatalf("upstream request retained %q: %s", forbidden, capturedJSON)
		}
	}
	messages := captured["messages"].([]any)
	assistant := messages[2].(map[string]any)
	if _, found := assistant["content"]; found {
		t.Fatalf("assistant null content was not removed: %#v", assistant)
	}
	toolResult := messages[3].(map[string]any)
	if toolResult["tool_call_id"] != "call_weather" || toolResult["content"] != "sunny" {
		t.Fatalf("tool result = %#v", toolResult)
	}

	downstream := decodeJSONResponse(t, result)
	if downstream["model"] != "live-model" {
		t.Fatalf("downstream model = %#v", downstream["model"])
	}
	choices := downstream["choices"].([]any)
	message := choices[0].(map[string]any)["message"].(map[string]any)
	toolCalls := message["tool_calls"].([]any)
	function := toolCalls[0].(map[string]any)["function"].(map[string]any)
	if function["name"] != "weather" || function["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("downstream tool call = %#v", toolCalls[0])
	}
	usage := downstream["usage"].(map[string]any)
	if usage["total_tokens"] != float64(15) {
		t.Fatalf("usage = %#v", usage)
	}
	if strings.Contains(result.Body.String(), testFullModel) || strings.Contains(result.Body.String(), "provider_debug") {
		t.Fatalf("downstream leaked provider metadata: %q", result.Body.String())
	}
}

func TestOpenAIChatStreamingRewritesChunksAndPreservesToolDeltas(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		var upstream map[string]any
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if upstream["model"] != testFullModel || upstream["stream"] != true {
			t.Errorf("upstream body = %#v", upstream)
		}
		response.Header().Set("Content-Type", "text/event-stream")
		fragments := []string{
			`data: {"id":"upstream","object":"chat.completion.chunk","model":"` + testFullModel + `","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"upstream","object":"chat.completion.chunk","model":"` + testFullModel + `","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"upstream","object":"chat.completion.chunk","model":"` + testFullModel + `","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"upstream","object":"chat.completion.chunk","model":"` + testFullModel + `","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
			`data: {"id":"upstream","object":"chat.completion.chunk","model":"` + testFullModel + `","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}` + "\n\n",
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
	requestBody := `{"model":"live-model","messages":[{"role":"user","content":"Weather?"}],"tools":[{"type":"function","function":{"name":"weather","parameters":{"type":"object"}}}],"stream":true,"stream_options":{"include_usage":true}}`
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(requestBody))
	if result.Code != http.StatusOK || !strings.HasPrefix(result.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("response = %d %#v %q", result.Code, result.Header(), result.Body.String())
	}
	decoder := sse.NewDecoder(bytes.NewReader(result.Body.Bytes()), sse.DefaultMaxEventBytes)
	var arguments strings.Builder
	sawUsage := false
	sawDone := false
	for {
		event, err := decoder.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode downstream SSE: %v", err)
		}
		if event.Done {
			sawDone = true
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(event.Data), &chunk); err != nil {
			t.Fatalf("chunk JSON: %v; %q", err, event.Data)
		}
		if chunk["model"] != "live-model" || strings.Contains(event.Data, testFullModel) {
			t.Fatalf("chunk model leak: %q", event.Data)
		}
		if usage, found := chunk["usage"]; found {
			sawUsage = usage.(map[string]any)["total_tokens"] == float64(8)
		}
		for _, rawChoice := range chunk["choices"].([]any) {
			delta := rawChoice.(map[string]any)["delta"].(map[string]any)
			for _, rawCall := range anySlice(delta["tool_calls"]) {
				function := rawCall.(map[string]any)["function"].(map[string]any)
				if value, found := function["arguments"]; found {
					arguments.WriteString(value.(string))
				}
			}
		}
	}
	if arguments.String() != `{"city":"Paris"}` || !sawUsage || !sawDone {
		t.Fatalf("arguments = %q, usage = %v, done = %v", arguments.String(), sawUsage, sawDone)
	}
}

func anySlice(value any) []any {
	if value == nil {
		return nil
	}
	return value.([]any)
}

func TestOpenAIChatCancellationStopsUpstream(t *testing.T) {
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
	request := httptest.NewRequest(http.MethodPost, "https://gateway.example/v1/chat/completions", strings.NewReader(`{"model":"live-model","messages":[{"role":"user","content":"hello"}],"stream":true}`)).WithContext(requestContext)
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
		t.Fatal("gateway handler did not return after cancellation")
	}
}

func TestOpenAIChatMalformedStreamReturnsSafeErrorEvent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		response.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(response, "data: {malformed "+testFullModel+" "+testAPIToken+"\n\n")
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","messages":[{"role":"user","content":"hello"}],"stream":true}`))
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	decoder := sse.NewDecoder(bytes.NewReader(result.Body.Bytes()), sse.DefaultMaxEventBytes)
	errorEvent, err := decoder.Next()
	if err != nil || !strings.Contains(errorEvent.Data, `"code":"invalid_upstream_response"`) {
		t.Fatalf("error event = %#v, error = %v", errorEvent, err)
	}
	doneEvent, err := decoder.Next()
	if err != nil || !doneEvent.Done {
		t.Fatalf("done event = %#v, error = %v", doneEvent, err)
	}
	for _, forbidden := range []string{testFullModel, testAPIToken, testAccountID} {
		if strings.Contains(result.Body.String(), forbidden) {
			t.Fatalf("stream error leaked %q: %q", forbidden, result.Body.String())
		}
	}
}

func TestLegacyCompletionsRunMultiplePromptsConcurrentlyAndSumUsage(t *testing.T) {
	var active atomic.Int64
	var maximumActive atomic.Int64
	var arrived atomic.Int64
	release := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		current := active.Add(1)
		defer active.Add(-1)
		for {
			maximum := maximumActive.Load()
			if current <= maximum || maximumActive.CompareAndSwap(maximum, current) {
				break
			}
		}
		if arrived.Add(1) == 2 {
			releaseOnce.Do(func() { close(release) })
		}
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			t.Error("completion requests were not concurrent")
		}
		var upstream struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		if upstream.Model != testFullModel {
			t.Errorf("upstream model = %q", upstream.Model)
		}
		prompt := upstream.Messages[0].Content
		_ = json.NewEncoder(response).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]string{"role": "assistant", "content": prompt + "-answer"}, "finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 2, "total_tokens": 3},
		})
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","prompt":["first","second"]}`))
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	body := decodeJSONResponse(t, result)
	choices := body["choices"].([]any)
	if len(choices) != 2 || choices[0].(map[string]any)["index"] != float64(0) || choices[1].(map[string]any)["index"] != float64(1) {
		t.Fatalf("choices = %#v", choices)
	}
	if choices[0].(map[string]any)["text"] != "first-answer" || choices[1].(map[string]any)["text"] != "second-answer" {
		t.Fatalf("completion texts = %#v", choices)
	}
	usage := body["usage"].(map[string]any)
	if usage["prompt_tokens"] != float64(2) || usage["completion_tokens"] != float64(4) || usage["total_tokens"] != float64(6) {
		t.Fatalf("usage = %#v", usage)
	}
	if maximumActive.Load() < 2 {
		t.Fatalf("maximum concurrent upstream requests = %d", maximumActive.Load())
	}
	if strings.Contains(result.Body.String(), testFullModel) {
		t.Fatalf("completion leaked full model: %q", result.Body.String())
	}
	single := performRequest(handler, http.MethodPost, "https://gateway.example/v1/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","prompt":"solo","echo":true}`))
	if single.Code != http.StatusOK {
		t.Fatalf("single prompt status = %d, body = %q", single.Code, single.Body.String())
	}
	singleChoices := decodeJSONResponse(t, single)["choices"].([]any)
	if len(singleChoices) != 1 || singleChoices[0].(map[string]any)["text"] != "solosolo-answer" {
		t.Fatalf("single prompt choices = %#v", singleChoices)
	}
}

func TestLegacyCompletionStreamingUsesStableIndexesAndOneDone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
			writeTestCatalog(response, testFullModel)
			return
		}
		var upstream struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&upstream); err != nil {
			t.Fatal(err)
		}
		prompt := upstream.Messages[0].Content
		response.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(response, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprintf(response, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", prompt+"-")
		_, _ = fmt.Fprintf(response, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprintf(response, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n")
		_, _ = io.WriteString(response, "data: [DONE]\n\n")
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	requestBody := `{"model":"live-model","prompt":["first","second"],"stream":true,"stream_options":{"include_usage":true}}`
	result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/completions", openAIRequestHeaders(), strings.NewReader(requestBody))
	if result.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", result.Code, result.Body.String())
	}
	decoder := sse.NewDecoder(bytes.NewReader(result.Body.Bytes()), sse.DefaultMaxEventBytes)
	texts := map[int]*strings.Builder{0: {}, 1: {}}
	doneCount := 0
	usageTotal := float64(0)
	for {
		event, err := decoder.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if event.Done {
			doneCount++
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(event.Data), &chunk); err != nil {
			t.Fatal(err)
		}
		if chunk["object"] != "text_completion" || chunk["model"] != "live-model" || strings.Contains(event.Data, testFullModel) {
			t.Fatalf("legacy stream chunk = %q", event.Data)
		}
		if usage, found := chunk["usage"]; found {
			usageTotal = usage.(map[string]any)["total_tokens"].(float64)
		}
		for _, rawChoice := range chunk["choices"].([]any) {
			choice := rawChoice.(map[string]any)
			index := int(choice["index"].(float64))
			texts[index].WriteString(choice["text"].(string))
		}
	}
	if texts[0].String() != "first-done" || texts[1].String() != "second-done" || doneCount != 1 || usageTotal != 6 {
		t.Fatalf("texts = %q/%q, done = %d, usage = %v", texts[0].String(), texts[1].String(), doneCount, usageTotal)
	}
}

func TestLegacyCompletionRejectsTokenPromptsAndToolFieldsLocally(t *testing.T) {
	var upstreamCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		upstreamCalls.Add(1)
		response.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	for _, body := range []string{
		`{"model":"live-model","prompt":[1,2,3]}`,
		`{"model":"live-model","prompt":"hello","tools":[]}`,
	} {
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/completions", openAIRequestHeaders(), strings.NewReader(body))
		if result.Code != http.StatusBadRequest || !strings.Contains(result.Body.String(), `"code":"unsupported_feature"`) {
			t.Fatalf("response = %d %q", result.Code, result.Body.String())
		}
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("invalid requests reached upstream %d times", upstreamCalls.Load())
	}
}

func TestOpenAIUpstreamErrorsAreMappedWithoutLeaks(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "authentication", status: http.StatusForbidden, body: testFullModel + " " + testAPIToken, wantStatus: http.StatusBadGateway, wantCode: "upstream_authentication_error"},
		{name: "rate limit", status: http.StatusTooManyRequests, body: "secret rate details", wantStatus: http.StatusTooManyRequests, wantCode: "rate_limit_exceeded"},
		{name: "server", status: http.StatusInternalServerError, body: testFullModel, wantStatus: http.StatusBadGateway, wantCode: "upstream_unavailable"},
	} {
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
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","messages":[{"role":"user","content":"hello"}]}`))
			if result.Code != test.wantStatus || !strings.Contains(result.Body.String(), `"code":"`+test.wantCode+`"`) {
				t.Fatalf("response = %d %q", result.Code, result.Body.String())
			}
			for _, forbidden := range []string{testFullModel, testAPIToken, testAccountID, test.body} {
				if forbidden != "" && strings.Contains(result.Body.String(), forbidden) {
					t.Fatalf("response leaked %q: %q", forbidden, result.Body.String())
				}
			}
		})
	}
}

func TestOpenAIModelCatalogFailureIsSafe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(response, testFullModel+" "+testAPIToken+" "+testAccountID)
	}))
	defer server.Close()
	handler := openAITestHandler(t, server.URL, nil)
	result := performRequest(handler, http.MethodGet, "https://gateway.example/v1/models", openAIRequestHeaders(), nil)
	if result.Code != http.StatusBadGateway || !strings.Contains(result.Body.String(), `"code":"upstream_authentication_error"`) {
		t.Fatalf("catalog failure = %d %q", result.Code, result.Body.String())
	}
	for _, forbidden := range []string{testFullModel, testAPIToken, testAccountID} {
		if strings.Contains(result.Body.String(), forbidden) {
			t.Fatalf("catalog error leaked %q: %q", forbidden, result.Body.String())
		}
	}
}

func TestOpenAIInferenceTimeoutAndMalformedResponse(t *testing.T) {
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
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","messages":[{"role":"user","content":"hello"}]}`))
		if result.Code != http.StatusGatewayTimeout || !strings.Contains(result.Body.String(), `"code":"upstream_timeout"`) {
			t.Fatalf("timeout response = %d %q", result.Code, result.Body.String())
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if strings.HasSuffix(request.URL.Path, "/ai/models/search") {
				writeTestCatalog(response, testFullModel)
				return
			}
			_, _ = io.WriteString(response, "{")
		}))
		defer server.Close()
		handler := openAITestHandler(t, server.URL, nil)
		result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","messages":[{"role":"user","content":"hello"}]}`))
		if result.Code != http.StatusBadGateway || !strings.Contains(result.Body.String(), `"code":"invalid_upstream_response"`) {
			t.Fatalf("malformed response = %d %q", result.Code, result.Body.String())
		}
	})
}

func TestOpenAIChatSupportsConcurrentRealtimeResolution(t *testing.T) {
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
	for index := 0; index < requestCount; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := performRequest(handler, http.MethodPost, "https://gateway.example/v1/chat/completions", openAIRequestHeaders(), strings.NewReader(`{"model":"live-model","messages":[{"role":"user","content":"hello"}]}`))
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
