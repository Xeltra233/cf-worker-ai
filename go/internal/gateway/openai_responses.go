package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

type responseInputKind int

const (
	responseInputMessage responseInputKind = iota
	responseInputFunctionCall
	responseInputFunctionOutput
)

type responseInputItem struct {
	kind   responseInputKind
	role   string
	text   string
	call   functionToolCall
	output string
}

type preparedResponsesRequest struct {
	model                    string
	stream                   bool
	hasInput                 bool
	nativeInput              any
	inputItems               []responseInputItem
	instructions             string
	hasInstructions          bool
	responseTools            []map[string]any
	chatTools                []map[string]any
	responseToolChoice       any
	chatToolChoice           any
	hasToolChoice            bool
	parallelToolCalls        bool
	hasParallelToolCalls     bool
	previousResponseID       string
	hasPreviousResponseID    bool
	maxOutputTokens          int
	hasMaxOutputTokens       bool
	temperature              float64
	hasTemperature           bool
	topP                     float64
	hasTopP                  bool
	store                    bool
	hasStore                 bool
	metadata                 json.RawMessage
	hasMetadata              bool
	textConfig               json.RawMessage
	hasTextConfig            bool
	truncation               string
	hasTruncation            bool
	user                     string
	hasUser                  bool
	includeStreamObfuscation bool
	hasStreamOptions         bool
	translated               bool
	chatMessages             []map[string]any
}

func parseResponsesRequest(body []byte) (preparedResponsesRequest, error) {
	object, err := decodeJSONObject(body, MaxRequestBodyBytes)
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request := preparedResponsesRequest{
		responseTools: make([]map[string]any, 0),
		chatTools:     make([]map[string]any, 0),
	}
	request.model, err = requiredString(object, "model")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.stream, _, err = optionalBool(object, "stream")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.instructions, request.hasInstructions, err = optionalString(object, "instructions")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.previousResponseID, request.hasPreviousResponseID, err = optionalString(object, "previous_response_id")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	if request.hasPreviousResponseID && !validPublicIdentifier(request.previousResponseID) {
		return preparedResponsesRequest{}, invalidOpenAIRequest()
	}

	if raw, found := object["input"]; found && !isJSONNull(raw) {
		request.hasInput = true
		request.nativeInput, request.inputItems, request.translated, err = parseResponsesInput(raw)
		if err != nil {
			return preparedResponsesRequest{}, err
		}
	}
	if !request.hasInput && !request.hasPreviousResponseID {
		return preparedResponsesRequest{}, invalidOpenAIRequest()
	}

	if raw, found := object["tools"]; found && !isJSONNull(raw) {
		request.responseTools, request.chatTools, err = parseResponsesFunctionTools(raw)
		if err != nil {
			return preparedResponsesRequest{}, err
		}
		if len(request.responseTools) > 0 {
			request.translated = true
		}
	}
	if raw, found := object["tool_choice"]; found && !isJSONNull(raw) {
		request.responseToolChoice, request.chatToolChoice, err = parseResponsesToolChoice(raw)
		if err != nil {
			return preparedResponsesRequest{}, err
		}
		request.hasToolChoice = true
	}
	request.parallelToolCalls, request.hasParallelToolCalls, err = optionalBool(object, "parallel_tool_calls")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	if err := request.validateToolChoice(); err != nil {
		return preparedResponsesRequest{}, err
	}

	request.maxOutputTokens, request.hasMaxOutputTokens, err = optionalInteger(object, "max_output_tokens", 1, math.MaxInt32)
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.temperature, request.hasTemperature, err = optionalFiniteFloat(object, "temperature")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.topP, request.hasTopP, err = optionalFiniteFloat(object, "top_p")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.store, request.hasStore, err = optionalBool(object, "store")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	request.user, request.hasUser, err = optionalString(object, "user")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	if raw, found := object["metadata"]; found && !isJSONNull(raw) {
		if err := validateRawJSONObject(raw); err != nil {
			return preparedResponsesRequest{}, err
		}
		request.metadata = append(json.RawMessage(nil), raw...)
		request.hasMetadata = true
	}
	if raw, found := object["text"]; found && !isJSONNull(raw) {
		if err := validateRawJSONObject(raw); err != nil {
			return preparedResponsesRequest{}, err
		}
		request.textConfig = append(json.RawMessage(nil), raw...)
		request.hasTextConfig = true
	}
	request.truncation, request.hasTruncation, err = optionalString(object, "truncation")
	if err != nil {
		return preparedResponsesRequest{}, err
	}
	if request.hasTruncation && request.truncation != "auto" && request.truncation != "disabled" {
		return preparedResponsesRequest{}, invalidOpenAIRequest()
	}
	if raw, found := object["stream_options"]; found && !isJSONNull(raw) {
		request.includeStreamObfuscation, err = parseResponsesStreamOptions(raw)
		if err != nil {
			return preparedResponsesRequest{}, err
		}
		request.hasStreamOptions = true
		if !request.stream {
			return preparedResponsesRequest{}, invalidOpenAIRequest()
		}
	}

	allowed := map[string]struct{}{
		"model": {}, "input": {}, "instructions": {}, "stream": {}, "stream_options": {},
		"tools": {}, "tool_choice": {}, "parallel_tool_calls": {}, "previous_response_id": {},
		"max_output_tokens": {}, "temperature": {}, "top_p": {}, "store": {}, "metadata": {},
		"text": {}, "truncation": {}, "user": {},
	}
	for name, raw := range object {
		if _, ok := allowed[name]; !ok && !isJSONNull(raw) {
			return preparedResponsesRequest{}, unsupportedOpenAIFeature()
		}
	}

	if request.translated {
		if request.hasPreviousResponseID || (request.hasStore && request.store) || request.includeStreamObfuscation {
			return preparedResponsesRequest{}, unsupportedOpenAIFeature()
		}
		if request.hasTextConfig && !plainResponsesTextConfig(request.textConfig) {
			return preparedResponsesRequest{}, unsupportedOpenAIFeature()
		}
		if request.hasTruncation && request.truncation != "disabled" {
			return preparedResponsesRequest{}, unsupportedOpenAIFeature()
		}
		request.chatMessages, err = buildResponsesChatMessages(request.instructions, request.hasInstructions, request.inputItems)
		if err != nil {
			return preparedResponsesRequest{}, err
		}
	}
	return request, nil
}

func optionalFiniteFloat(object map[string]json.RawMessage, name string) (float64, bool, error) {
	raw, found := object[name]
	if !found || isJSONNull(raw) {
		return 0, false, nil
	}
	var value float64
	if json.Unmarshal(raw, &value) != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false, invalidOpenAIRequest()
	}
	return value, true, nil
}

func validateRawJSONObject(raw json.RawMessage) error {
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return invalidOpenAIRequest()
	}
	return nil
}

func parseResponsesInput(raw json.RawMessage) (any, []responseInputItem, bool, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if containsUnsafeControl(text) {
			return nil, nil, false, invalidOpenAIRequest()
		}
		return text, []responseInputItem{{kind: responseInputMessage, role: "user", text: text}}, false, nil
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
		return nil, nil, false, invalidOpenAIRequest()
	}
	items := make([]responseInputItem, 0, len(values))
	native := make([]map[string]any, 0, len(values))
	translated := false
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, nil, false, invalidOpenAIRequest()
		}
		itemType := "message"
		if rawType, found := fields["type"]; found && !isJSONNull(rawType) {
			if json.Unmarshal(rawType, &itemType) != nil || itemType == "" {
				return nil, nil, false, invalidOpenAIRequest()
			}
		}
		switch itemType {
		case "message":
			role, err := requiredString(fields, "role")
			if err != nil {
				return nil, nil, false, err
			}
			switch role {
			case "system", "developer", "user", "assistant":
			default:
				return nil, nil, false, unsupportedOpenAIFeature()
			}
			content, err := parseResponsesMessageContent(fields["content"])
			if err != nil {
				return nil, nil, false, err
			}
			items = append(items, responseInputItem{kind: responseInputMessage, role: role, text: content})
			native = append(native, map[string]any{"role": role, "content": content})
		case "function_call":
			callID, err := requiredString(fields, "call_id")
			if err != nil || !validPublicIdentifier(callID) {
				return nil, nil, false, invalidOpenAIRequest()
			}
			name, err := requiredString(fields, "name")
			if err != nil || !validFunctionName(name) {
				return nil, nil, false, invalidOpenAIRequest()
			}
			arguments, err := requiredString(fields, "arguments")
			if err != nil || !json.Valid([]byte(arguments)) {
				return nil, nil, false, invalidOpenAIRequest()
			}
			items = append(items, responseInputItem{kind: responseInputFunctionCall, call: functionToolCall{ID: callID, Name: name, Arguments: arguments}})
			translated = true
		case "function_call_output":
			callID, err := requiredString(fields, "call_id")
			if err != nil || !validPublicIdentifier(callID) {
				return nil, nil, false, invalidOpenAIRequest()
			}
			output, err := responseOutputString(fields["output"])
			if err != nil {
				return nil, nil, false, err
			}
			items = append(items, responseInputItem{kind: responseInputFunctionOutput, call: functionToolCall{ID: callID}, output: output})
			translated = true
		default:
			return nil, nil, false, unsupportedOpenAIFeature()
		}
	}
	return native, items, translated, nil
}

func parseResponsesMessageContent(raw json.RawMessage) (string, error) {
	if isJSONNull(raw) {
		return "", invalidOpenAIRequest()
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if containsUnsafeControl(text) {
			return "", invalidOpenAIRequest()
		}
		return text, nil
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
		return "", invalidOpenAIRequest()
	}
	var result strings.Builder
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return "", invalidOpenAIRequest()
		}
		partType, err := requiredString(fields, "type")
		if err != nil {
			return "", err
		}
		if partType != "input_text" && partType != "output_text" {
			return "", unsupportedOpenAIFeature()
		}
		part, err := responseOutputString(fields["text"])
		if err != nil {
			return "", err
		}
		result.WriteString(part)
	}
	return result.String(), nil
}

func responseOutputString(raw json.RawMessage) (string, error) {
	if isJSONNull(raw) {
		return "", invalidOpenAIRequest()
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || containsUnsafeControl(value) {
		return "", unsupportedOpenAIFeature()
	}
	return value, nil
}

func buildResponsesChatMessages(instructions string, hasInstructions bool, items []responseInputItem) ([]map[string]any, error) {
	messages := make([]map[string]any, 0, len(items)+1)
	if hasInstructions {
		messages = append(messages, map[string]any{"role": "developer", "content": instructions})
	}
	pending := make([]functionToolCall, 0)
	seenCalls := make(map[string]struct{})
	answeredCalls := make(map[string]struct{})
	flushCalls := func() {
		if len(pending) == 0 {
			return
		}
		calls := make([]map[string]any, 0, len(pending))
		for _, call := range pending {
			calls = append(calls, call.body())
		}
		messages = append(messages, map[string]any{"role": "assistant", "tool_calls": calls})
		pending = pending[:0]
	}
	for _, item := range items {
		switch item.kind {
		case responseInputMessage:
			flushCalls()
			messages = append(messages, map[string]any{"role": item.role, "content": item.text})
		case responseInputFunctionCall:
			if _, duplicate := seenCalls[item.call.ID]; duplicate {
				return nil, invalidOpenAIRequest()
			}
			seenCalls[item.call.ID] = struct{}{}
			pending = append(pending, item.call)
		case responseInputFunctionOutput:
			flushCalls()
			if _, found := seenCalls[item.call.ID]; !found {
				return nil, invalidOpenAIRequest()
			}
			if _, duplicate := answeredCalls[item.call.ID]; duplicate {
				return nil, invalidOpenAIRequest()
			}
			answeredCalls[item.call.ID] = struct{}{}
			messages = append(messages, map[string]any{"role": "tool", "tool_call_id": item.call.ID, "content": item.output})
		default:
			return nil, invalidOpenAIRequest()
		}
	}
	flushCalls()
	if len(seenCalls) != len(answeredCalls) || len(messages) == 0 {
		return nil, invalidOpenAIRequest()
	}
	return messages, nil
}

func parseResponsesFunctionTools(raw json.RawMessage) ([]map[string]any, []map[string]any, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) > 128 {
		return nil, nil, invalidOpenAIRequest()
	}
	responseTools := make([]map[string]any, 0, len(values))
	chatTools := make([]map[string]any, 0, len(values))
	seenNames := make(map[string]struct{}, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, nil, invalidOpenAIRequest()
		}
		toolType, err := requiredString(fields, "type")
		if err != nil {
			return nil, nil, err
		}
		if toolType != "function" {
			return nil, nil, unsupportedOpenAIFeature()
		}
		name, err := requiredString(fields, "name")
		if err != nil || !validFunctionName(name) {
			return nil, nil, invalidOpenAIRequest()
		}
		if _, duplicate := seenNames[name]; duplicate {
			return nil, nil, invalidOpenAIRequest()
		}
		seenNames[name] = struct{}{}
		responseDefinition := map[string]any{"type": "function", "name": name}
		chatDefinition := map[string]any{"name": name}
		if description, present, err := optionalString(fields, "description"); err != nil {
			return nil, nil, err
		} else if present {
			responseDefinition["description"] = description
			chatDefinition["description"] = description
		}
		if parameters, found := fields["parameters"]; found && !isJSONNull(parameters) {
			if err := validateRawJSONObject(parameters); err != nil {
				return nil, nil, err
			}
			responseDefinition["parameters"] = json.RawMessage(parameters)
			chatDefinition["parameters"] = json.RawMessage(parameters)
		}
		if strict, present, err := optionalBool(fields, "strict"); err != nil {
			return nil, nil, err
		} else if present {
			responseDefinition["strict"] = strict
			chatDefinition["strict"] = strict
		}
		for field, rawField := range fields {
			switch field {
			case "type", "name", "description", "parameters", "strict":
			default:
				if !isJSONNull(rawField) {
					return nil, nil, unsupportedOpenAIFeature()
				}
			}
		}
		responseTools = append(responseTools, responseDefinition)
		chatTools = append(chatTools, map[string]any{"type": "function", "function": chatDefinition})
	}
	return responseTools, chatTools, nil
}

func parseResponsesToolChoice(raw json.RawMessage) (any, any, error) {
	var choice string
	if json.Unmarshal(raw, &choice) == nil {
		switch choice {
		case "none", "auto", "required":
			return choice, choice, nil
		default:
			return nil, nil, invalidOpenAIRequest()
		}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, nil, invalidOpenAIRequest()
	}
	choiceType, err := requiredString(fields, "type")
	if err != nil {
		return nil, nil, err
	}
	if choiceType != "function" {
		return nil, nil, unsupportedOpenAIFeature()
	}
	name, err := requiredString(fields, "name")
	if err != nil || !validFunctionName(name) {
		return nil, nil, invalidOpenAIRequest()
	}
	for field, rawField := range fields {
		if field != "type" && field != "name" && !isJSONNull(rawField) {
			return nil, nil, unsupportedOpenAIFeature()
		}
	}
	return map[string]any{"type": "function", "name": name}, map[string]any{"type": "function", "function": map[string]string{"name": name}}, nil
}

func (request preparedResponsesRequest) validateToolChoice() error {
	if !request.hasToolChoice {
		return nil
	}
	if choice, ok := request.responseToolChoice.(string); ok {
		if choice == "required" && len(request.responseTools) == 0 {
			return invalidOpenAIRequest()
		}
		return nil
	}
	choice, ok := request.responseToolChoice.(map[string]any)
	if !ok {
		return invalidOpenAIRequest()
	}
	name, ok := choice["name"].(string)
	if !ok {
		return invalidOpenAIRequest()
	}
	for _, tool := range request.responseTools {
		if tool["name"] == name {
			return nil
		}
	}
	return invalidOpenAIRequest()
}

func parseResponsesStreamOptions(raw json.RawMessage) (bool, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return false, invalidOpenAIRequest()
	}
	value, _, err := optionalBool(fields, "include_obfuscation")
	if err != nil {
		return false, err
	}
	for name, rawField := range fields {
		if name != "include_obfuscation" && !isJSONNull(rawField) {
			return false, unsupportedOpenAIFeature()
		}
	}
	return value, nil
}

func plainResponsesTextConfig(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return false
	}
	for name, rawField := range fields {
		if name != "format" && !isJSONNull(rawField) {
			return false
		}
	}
	formatRaw, found := fields["format"]
	if !found || isJSONNull(formatRaw) {
		return true
	}
	var format map[string]json.RawMessage
	if json.Unmarshal(formatRaw, &format) != nil || format == nil {
		return false
	}
	formatType, err := requiredString(format, "type")
	if err != nil || formatType != "text" {
		return false
	}
	for name, rawField := range format {
		if name != "type" && !isJSONNull(rawField) {
			return false
		}
	}
	return true
}

func (request preparedResponsesRequest) nativeUpstreamBody(fullModel string) ([]byte, error) {
	body := map[string]any{"model": fullModel, "stream": request.stream}
	if request.hasInput {
		body["input"] = request.nativeInput
	}
	if request.hasInstructions {
		body["instructions"] = request.instructions
	}
	if request.hasPreviousResponseID {
		body["previous_response_id"] = request.previousResponseID
	}
	if request.hasToolChoice {
		body["tool_choice"] = request.responseToolChoice
	}
	if request.hasParallelToolCalls {
		body["parallel_tool_calls"] = request.parallelToolCalls
	}
	if request.hasMaxOutputTokens {
		body["max_output_tokens"] = request.maxOutputTokens
	}
	if request.hasTemperature {
		body["temperature"] = request.temperature
	}
	if request.hasTopP {
		body["top_p"] = request.topP
	}
	if request.hasStore {
		body["store"] = request.store
	}
	if request.hasMetadata {
		body["metadata"] = request.metadata
	}
	if request.hasTextConfig {
		body["text"] = request.textConfig
	}
	if request.hasTruncation {
		body["truncation"] = request.truncation
	}
	if request.hasUser {
		body["user"] = request.user
	}
	if request.hasStreamOptions {
		body["stream_options"] = map[string]bool{"include_obfuscation": request.includeStreamObfuscation}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, invalidOpenAIRequest()
	}
	return encoded, nil
}

func (request preparedResponsesRequest) translatedUpstreamBody(fullModel string) ([]byte, error) {
	options := make(map[string]any)
	if len(request.chatTools) > 0 {
		options["tools"] = request.chatTools
	}
	if request.hasToolChoice && len(request.chatTools) > 0 {
		options["tool_choice"] = request.chatToolChoice
	}
	if request.hasParallelToolCalls && len(request.chatTools) > 0 {
		options["parallel_tool_calls"] = request.parallelToolCalls
	}
	if request.hasMaxOutputTokens {
		options["max_tokens"] = request.maxOutputTokens
	}
	if request.hasTemperature {
		options["temperature"] = request.temperature
	}
	if request.hasTopP {
		options["top_p"] = request.topP
	}
	if request.hasUser {
		options["user"] = request.user
	}
	if request.stream {
		options["stream_options"] = map[string]bool{"include_usage": true}
	}
	return (preparedChatRequest{model: request.model, stream: request.stream, messages: request.chatMessages, options: options}).upstreamBody(fullModel)
}

func handleOpenAIResponses(response http.ResponseWriter, request *http.Request, requestID string, body []byte, client cloudflareAIClient) {
	prepared, err := parseResponsesRequest(body)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	fullModel, err := client.ResolveModel(request.Context(), prepared.model)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	if prepared.translated {
		handleTranslatedOpenAIResponses(response, request, requestID, fullModel, prepared, client)
		return
	}
	handleNativeOpenAIResponses(response, request, requestID, fullModel, prepared, client)
}

func handleNativeOpenAIResponses(response http.ResponseWriter, request *http.Request, requestID, fullModel string, prepared preparedResponsesRequest, client cloudflareAIClient) {
	upstreamBody, err := prepared.nativeUpstreamBody(fullModel)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	upstream, err := client.DoOpenAI(request.Context(), cloudflareai.EndpointResponses, upstreamBody, prepared.stream)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	if err := validateUpstreamResponse(upstream); err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	if prepared.stream {
		streamNativeOpenAIResponses(response, request, requestID, prepared.model, fullModel, upstream)
		return
	}
	object, parseErr := decodeUpstreamJSONObject(upstream.Body)
	closeErr := upstream.Body.Close()
	if parseErr != nil || closeErr != nil {
		writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
		return
	}
	sanitized, err := sanitizeNativeResponseObject(object, prepared.model, fullModel)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	writeJSON(response, requestID, http.StatusOK, sanitized)
}

func handleTranslatedOpenAIResponses(response http.ResponseWriter, request *http.Request, requestID, fullModel string, prepared preparedResponsesRequest, client cloudflareAIClient) {
	upstreamBody, err := prepared.translatedUpstreamBody(fullModel)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	upstream, err := client.DoOpenAI(request.Context(), cloudflareai.EndpointChatCompletions, upstreamBody, prepared.stream)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	if err := validateUpstreamResponse(upstream); err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	if prepared.stream {
		streamTranslatedOpenAIResponses(response, request, requestID, prepared, upstream)
		return
	}
	created := requestCreatedAt()
	result, parseErr := parseChatCompletion(upstream.Body)
	closeErr := upstream.Body.Close()
	if parseErr != nil || closeErr != nil {
		writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
		return
	}
	output, status, err := translatedResponseOutput(result, requestID)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	body := prepared.translatedResponseBody("resp_"+requestID, created, requestCreatedAt(), status, output, result.Usage)
	writeJSON(response, requestID, http.StatusOK, body)
}

func translatedResponseOutput(result chatCompletionResult, requestID string) ([]map[string]any, string, error) {
	if len(result.Choices) != 1 || result.Choices[0].Index != 0 || result.Choices[0].FinishReason == nil {
		return nil, "", normalize.InvalidUpstreamResponse()
	}
	choice := result.Choices[0]
	finish := *choice.FinishReason
	if finish == "tool_calls" && len(choice.ToolCalls) == 0 {
		return nil, "", normalize.InvalidUpstreamResponse()
	}
	if finish != "tool_calls" && len(choice.ToolCalls) > 0 {
		return nil, "", normalize.InvalidUpstreamResponse()
	}
	status := responseStatusFromFinish(finish)
	itemStatus := status
	output := make([]map[string]any, 0, 1+len(choice.ToolCalls))
	if choice.Content != nil {
		output = append(output, map[string]any{
			"id":     "msg_" + requestID,
			"type":   "message",
			"status": itemStatus,
			"role":   "assistant",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        *choice.Content,
				"annotations": []any{},
			}},
		})
	}
	for index, call := range choice.ToolCalls {
		output = append(output, map[string]any{
			"id":        "fc_" + requestID + "_" + strconv.Itoa(index),
			"call_id":   call.ID,
			"type":      "function_call",
			"name":      call.Name,
			"arguments": call.Arguments,
			"status":    "completed",
		})
	}
	if len(output) == 0 {
		return nil, "", normalize.InvalidUpstreamResponse()
	}
	return output, status, nil
}

func responseStatusFromFinish(finish string) string {
	if finish == "length" {
		return "incomplete"
	}
	return "completed"
}

func (request preparedResponsesRequest) translatedResponseBody(responseID string, created, completed int64, status string, output []map[string]any, usage *normalize.Usage) map[string]any {
	var completedAt any
	var incompleteDetails any
	if status == "completed" {
		completedAt = completed
	} else if status == "incomplete" {
		incompleteDetails = map[string]string{"reason": "max_output_tokens"}
	}
	var instructions any
	if request.hasInstructions {
		instructions = request.instructions
	}
	var maxOutputTokens any
	if request.hasMaxOutputTokens {
		maxOutputTokens = request.maxOutputTokens
	}
	parallelToolCalls := true
	if request.hasParallelToolCalls {
		parallelToolCalls = request.parallelToolCalls
	}
	temperature := 1.0
	if request.hasTemperature {
		temperature = request.temperature
	}
	topP := 1.0
	if request.hasTopP {
		topP = request.topP
	}
	toolChoice := any("auto")
	if request.hasToolChoice {
		toolChoice = request.responseToolChoice
	}
	textConfig := any(map[string]any{"format": map[string]string{"type": "text"}})
	if request.hasTextConfig {
		textConfig = request.textConfig
	}
	truncation := "disabled"
	if request.hasTruncation {
		truncation = request.truncation
	}
	metadata := any(map[string]any{})
	if request.hasMetadata {
		metadata = request.metadata
	}
	body := map[string]any{
		"id":                   responseID,
		"object":               "response",
		"created_at":           created,
		"status":               status,
		"completed_at":         completedAt,
		"background":           false,
		"error":                nil,
		"incomplete_details":   incompleteDetails,
		"instructions":         instructions,
		"max_output_tokens":    maxOutputTokens,
		"model":                request.model,
		"output":               output,
		"parallel_tool_calls":  parallelToolCalls,
		"previous_response_id": nil,
		"store":                false,
		"temperature":          temperature,
		"text":                 textConfig,
		"tool_choice":          toolChoice,
		"tools":                request.responseTools,
		"top_p":                topP,
		"truncation":           truncation,
		"usage":                responsesUsageBody(usage),
		"metadata":             metadata,
	}
	if request.hasUser {
		body["user"] = request.user
	}
	return body
}

func responsesUsageBody(usage *normalize.Usage) any {
	if usage == nil {
		return nil
	}
	return map[string]any{
		"input_tokens":  usage.InputTokens,
		"output_tokens": usage.OutputTokens,
		"total_tokens":  usage.TotalTokens,
		"input_tokens_details": map[string]int64{
			"cached_tokens": 0,
		},
		"output_tokens_details": map[string]int64{
			"reasoning_tokens": 0,
		},
	}
}

type responsesStreamEmitter struct {
	response http.ResponseWriter
	flusher  http.Flusher
	sequence int64
}

func newResponsesStreamEmitter(response http.ResponseWriter, requestID string) (*responsesStreamEmitter, error) {
	flusher, err := startOpenAIStream(response, requestID)
	if err != nil {
		return nil, err
	}
	return &responsesStreamEmitter{response: response, flusher: flusher}, nil
}

func (emitter *responsesStreamEmitter) emit(eventType string, body map[string]any) error {
	if emitter == nil || body == nil || eventType == "" || containsUnsafeControl(eventType) {
		return normalize.InvalidUpstreamResponse()
	}
	body["type"] = eventType
	body["sequence_number"] = emitter.sequence
	encoded, err := json.Marshal(body)
	if err != nil {
		return normalize.InvalidUpstreamResponse()
	}
	if err := sse.Encode(emitter.response, sse.Event{Event: eventType, Data: string(encoded)}); err != nil {
		return err
	}
	emitter.sequence++
	emitter.flusher.Flush()
	return nil
}

func (emitter *responsesStreamEmitter) writeError(err error) {
	problem, ok := responsesStreamProblem(err)
	if !ok {
		return
	}
	_ = emitter.emit("error", map[string]any{
		"code":    problem.Code,
		"message": problem.Message,
		"param":   nil,
	})
}

func responsesStreamProblem(err error) (safeError, bool) {
	if err == nil || errors.Is(err, context.Canceled) {
		return safeError{}, false
	}
	problem := safeError{Status: http.StatusBadGateway, Code: "invalid_upstream_response", Message: "Upstream returned an invalid response."}
	var upstreamProblem *normalize.Problem
	if errors.As(err, &upstreamProblem) {
		if upstreamProblem.Kind == normalize.ErrorCancelled || upstreamProblem.HTTPStatus == 0 {
			return safeError{}, false
		}
		problem = safeError{Status: upstreamProblem.HTTPStatus, Code: upstreamProblem.Code, Message: upstreamProblem.Message}
	}
	return problem, true
}

type translatedStreamOutputKind int

const (
	translatedStreamText translatedStreamOutputKind = iota
	translatedStreamFunction
)

type translatedStreamOutputRef struct {
	kind      translatedStreamOutputKind
	callIndex int
}

type translatedTextStreamState struct {
	outputIndex int
	itemID      string
	text        strings.Builder
}

type translatedToolStreamState struct {
	callIndex       int
	outputIndex     int
	itemID          string
	callID          string
	name            string
	arguments       strings.Builder
	emittedArgument int
	started         bool
}

type translatedResponsesStreamState struct {
	emitter         *responsesStreamEmitter
	requestID       string
	text            *translatedTextStreamState
	tools           map[int]*translatedToolStreamState
	order           []translatedStreamOutputRef
	nextOutputIndex int
	usage           *normalize.Usage
	finishReason    *string
}

func newTranslatedResponsesStreamState(emitter *responsesStreamEmitter, requestID string) *translatedResponsesStreamState {
	return &translatedResponsesStreamState{
		emitter:   emitter,
		requestID: requestID,
		tools:     make(map[int]*translatedToolStreamState),
	}
}

func (state *translatedResponsesStreamState) accept(chunk chatStreamChunk) error {
	if chunk.Usage != nil {
		if state.usage != nil {
			return normalize.InvalidUpstreamResponse()
		}
		usage := *chunk.Usage
		state.usage = &usage
	}
	seenChoices := make(map[int]struct{}, len(chunk.Choices))
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			return normalize.InvalidUpstreamResponse()
		}
		if _, duplicate := seenChoices[choice.Index]; duplicate {
			return normalize.InvalidUpstreamResponse()
		}
		seenChoices[choice.Index] = struct{}{}
		if choice.ContentPresent && choice.Content != nil {
			if err := state.acceptText(*choice.Content); err != nil {
				return err
			}
		}
		for _, call := range choice.ToolCalls {
			if err := state.acceptToolDelta(call); err != nil {
				return err
			}
		}
		if choice.FinishReason != nil {
			if state.finishReason != nil {
				return normalize.InvalidUpstreamResponse()
			}
			finish := *choice.FinishReason
			state.finishReason = &finish
		}
	}
	return nil
}

func (state *translatedResponsesStreamState) acceptText(fragment string) error {
	if state.text == nil {
		state.text = &translatedTextStreamState{
			outputIndex: state.nextOutputIndex,
			itemID:      "msg_" + state.requestID,
		}
		state.nextOutputIndex++
		state.order = append(state.order, translatedStreamOutputRef{kind: translatedStreamText})
		if err := state.emitter.emit("response.output_item.added", map[string]any{
			"output_index": state.text.outputIndex,
			"item": map[string]any{
				"id": state.text.itemID, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{},
			},
		}); err != nil {
			return err
		}
		if err := state.emitter.emit("response.content_part.added", map[string]any{
			"item_id": state.text.itemID, "output_index": state.text.outputIndex, "content_index": 0,
			"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
		}); err != nil {
			return err
		}
	}
	state.text.text.WriteString(fragment)
	if fragment == "" {
		return nil
	}
	return state.emitter.emit("response.output_text.delta", map[string]any{
		"item_id": state.text.itemID, "output_index": state.text.outputIndex, "content_index": 0, "delta": fragment,
	})
}

func (state *translatedResponsesStreamState) acceptToolDelta(delta functionToolCallDelta) error {
	tool := state.tools[delta.Index]
	if tool == nil {
		tool = &translatedToolStreamState{callIndex: delta.Index, outputIndex: -1}
		state.tools[delta.Index] = tool
	}
	if delta.ID != "" {
		if tool.callID != "" && tool.callID != delta.ID {
			return normalize.InvalidUpstreamResponse()
		}
		for index, other := range state.tools {
			if index != delta.Index && other.callID == delta.ID {
				return normalize.InvalidUpstreamResponse()
			}
		}
		tool.callID = delta.ID
	}
	if delta.Name != "" {
		if tool.name != "" && tool.name != delta.Name {
			return normalize.InvalidUpstreamResponse()
		}
		tool.name = delta.Name
	}
	if delta.Arguments != "" {
		tool.arguments.WriteString(delta.Arguments)
	}
	if !tool.started && tool.callID != "" && tool.name != "" {
		tool.started = true
		tool.outputIndex = state.nextOutputIndex
		tool.itemID = "fc_" + state.requestID + "_" + strconv.Itoa(tool.callIndex)
		state.nextOutputIndex++
		state.order = append(state.order, translatedStreamOutputRef{kind: translatedStreamFunction, callIndex: delta.Index})
		if err := state.emitter.emit("response.output_item.added", map[string]any{
			"output_index": tool.outputIndex,
			"item": map[string]any{
				"id": tool.itemID, "call_id": tool.callID, "type": "function_call", "name": tool.name, "arguments": "", "status": "in_progress",
			},
		}); err != nil {
			return err
		}
	}
	if tool.started {
		return state.emitPendingToolArguments(tool)
	}
	return nil
}

func (state *translatedResponsesStreamState) emitPendingToolArguments(tool *translatedToolStreamState) error {
	arguments := tool.arguments.String()
	if tool.emittedArgument >= len(arguments) {
		return nil
	}
	delta := arguments[tool.emittedArgument:]
	tool.emittedArgument = len(arguments)
	return state.emitter.emit("response.function_call_arguments.delta", map[string]any{
		"item_id": tool.itemID, "output_index": tool.outputIndex, "delta": delta,
	})
}

func (state *translatedResponsesStreamState) complete() ([]map[string]any, string, error) {
	if state.finishReason == nil || len(state.order) == 0 {
		return nil, "", normalize.InvalidUpstreamResponse()
	}
	hasTools := len(state.tools) > 0
	if (*state.finishReason == "tool_calls") != hasTools {
		return nil, "", normalize.InvalidUpstreamResponse()
	}
	status := responseStatusFromFinish(*state.finishReason)
	output := make([]map[string]any, 0, len(state.order))
	for _, ref := range state.order {
		switch ref.kind {
		case translatedStreamText:
			text := state.text.text.String()
			part := map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
			item := map[string]any{
				"id": state.text.itemID, "type": "message", "status": status, "role": "assistant", "content": []map[string]any{part},
			}
			if err := state.emitter.emit("response.output_text.done", map[string]any{
				"item_id": state.text.itemID, "output_index": state.text.outputIndex, "content_index": 0, "text": text,
			}); err != nil {
				return nil, "", err
			}
			if err := state.emitter.emit("response.content_part.done", map[string]any{
				"item_id": state.text.itemID, "output_index": state.text.outputIndex, "content_index": 0, "part": part,
			}); err != nil {
				return nil, "", err
			}
			if err := state.emitter.emit("response.output_item.done", map[string]any{"output_index": state.text.outputIndex, "item": item}); err != nil {
				return nil, "", err
			}
			output = append(output, item)
		case translatedStreamFunction:
			tool := state.tools[ref.callIndex]
			if tool == nil || !tool.started || !validPublicIdentifier(tool.callID) || !validFunctionName(tool.name) {
				return nil, "", normalize.InvalidUpstreamResponse()
			}
			arguments := tool.arguments.String()
			if !json.Valid([]byte(arguments)) {
				return nil, "", normalize.InvalidUpstreamResponse()
			}
			if err := state.emitPendingToolArguments(tool); err != nil {
				return nil, "", err
			}
			item := map[string]any{
				"id": tool.itemID, "call_id": tool.callID, "type": "function_call", "name": tool.name, "arguments": arguments, "status": "completed",
			}
			if err := state.emitter.emit("response.function_call_arguments.done", map[string]any{
				"item_id": tool.itemID, "output_index": tool.outputIndex, "name": tool.name, "arguments": arguments,
			}); err != nil {
				return nil, "", err
			}
			if err := state.emitter.emit("response.output_item.done", map[string]any{"output_index": tool.outputIndex, "item": item}); err != nil {
				return nil, "", err
			}
			output = append(output, item)
		default:
			return nil, "", normalize.InvalidUpstreamResponse()
		}
	}
	return output, status, nil
}

func streamTranslatedOpenAIResponses(response http.ResponseWriter, request *http.Request, requestID string, prepared preparedResponsesRequest, upstream *http.Response) {
	defer closeUpstreamResponse(upstream)
	emitter, err := newResponsesStreamEmitter(response, requestID)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	created := requestCreatedAt()
	responseID := "resp_" + requestID
	initial := prepared.translatedResponseBody(responseID, created, 0, "in_progress", []map[string]any{}, nil)
	if err := emitter.emit("response.created", map[string]any{"response": initial}); err != nil {
		return
	}
	inProgress := prepared.translatedResponseBody(responseID, created, 0, "in_progress", []map[string]any{}, nil)
	if err := emitter.emit("response.in_progress", map[string]any{"response": inProgress}); err != nil {
		return
	}
	state := newTranslatedResponsesStreamState(emitter, requestID)
	if err := decodeChatStream(upstream.Body, request.Context(), state.accept); err != nil {
		emitter.writeError(err)
		return
	}
	output, status, err := state.complete()
	if err != nil {
		emitter.writeError(err)
		return
	}
	completed := int64(0)
	terminalType := "response.incomplete"
	if status == "completed" {
		completed = requestCreatedAt()
		terminalType = "response.completed"
	}
	terminal := prepared.translatedResponseBody(responseID, created, completed, status, output, state.usage)
	_ = emitter.emit(terminalType, map[string]any{"response": terminal})
}

func streamNativeOpenAIResponses(response http.ResponseWriter, request *http.Request, requestID, shortModel, fullModel string, upstream *http.Response) {
	defer closeUpstreamResponse(upstream)
	emitter, err := newResponsesStreamEmitter(response, requestID)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	decoder := sse.NewDecoder(upstream.Body, sse.DefaultMaxEventBytes)
	for {
		event, decodeErr := decoder.Next()
		if decodeErr != nil {
			if request.Context().Err() != nil {
				return
			}
			if errors.Is(decodeErr, io.EOF) {
				decodeErr = normalize.InvalidUpstreamResponse()
			}
			emitter.writeError(decodeErr)
			return
		}
		if event.Done {
			emitter.writeError(normalize.InvalidUpstreamResponse())
			return
		}
		eventType, body, err := sanitizeNativeResponseEvent(event.Data, shortModel, fullModel)
		if err != nil || (event.Event != "" && event.Event != eventType) {
			emitter.writeError(normalize.InvalidUpstreamResponse())
			return
		}
		if err := emitter.emit(eventType, body); err != nil {
			return
		}
		if terminalResponsesEvent(eventType) {
			return
		}
	}
}

var allowedNativeResponseFields = map[string]struct{}{
	"id": {}, "object": {}, "created_at": {}, "status": {}, "completed_at": {}, "background": {},
	"error": {}, "incomplete_details": {}, "instructions": {}, "max_output_tokens": {}, "max_tool_calls": {},
	"input": {}, "model": {}, "output": {}, "parallel_tool_calls": {}, "previous_response_id": {}, "prompt_cache_key": {},
	"reasoning": {}, "safety_identifier": {}, "service_tier": {}, "store": {}, "temperature": {}, "text": {},
	"tool_choice": {}, "tools": {}, "top_logprobs": {}, "top_p": {}, "truncation": {}, "usage": {}, "user": {},
	"metadata": {},
}

func sanitizeNativeResponseObject(object map[string]json.RawMessage, shortModel, fullModel string) (map[string]any, error) {
	id, err := upstreamRequiredString(object, "id")
	if err != nil || !validPublicIdentifier(id) {
		return nil, normalize.InvalidUpstreamResponse()
	}
	objectType, err := upstreamRequiredString(object, "object")
	if err != nil || objectType != "response" {
		return nil, normalize.InvalidUpstreamResponse()
	}
	status, err := upstreamRequiredString(object, "status")
	if err != nil || !validResponseStatus(status) {
		return nil, normalize.InvalidUpstreamResponse()
	}
	var createdAt int64
	if json.Unmarshal(object["created_at"], &createdAt) != nil || createdAt < 0 {
		return nil, normalize.InvalidUpstreamResponse()
	}
	result := map[string]any{
		"id": id, "object": "response", "created_at": createdAt, "status": status, "model": shortModel,
	}
	for name, raw := range object {
		if _, allowed := allowedNativeResponseFields[name]; !allowed {
			continue
		}
		switch name {
		case "id", "object", "created_at", "status", "model":
			continue
		case "usage":
			usage, err := decodeUsage(raw)
			if err != nil {
				return nil, err
			}
			result[name] = responsesUsageBody(usage)
		case "error":
			failure, err := sanitizeNativeResponseFailure(raw)
			if err != nil {
				return nil, err
			}
			result[name] = failure
		default:
			value, err := sanitizeNativeRawValue(raw, shortModel, fullModel)
			if err != nil {
				return nil, err
			}
			result[name] = value
		}
	}
	if _, found := result["output"]; !found {
		result["output"] = []any{}
	}
	if output, ok := result["output"].([]any); !ok || output == nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	if err := ensureNativeResponseSafe(result, fullModel); err != nil {
		return nil, err
	}
	return result, nil
}

func upstreamRequiredString(object map[string]json.RawMessage, name string) (string, error) {
	raw, found := object[name]
	if !found || isJSONNull(raw) {
		return "", normalize.InvalidUpstreamResponse()
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || containsUnsafeControl(value) {
		return "", normalize.InvalidUpstreamResponse()
	}
	return value, nil
}

func validResponseStatus(status string) bool {
	switch status {
	case "queued", "in_progress", "completed", "incomplete", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func sanitizeNativeResponseFailure(raw json.RawMessage) (any, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	code := "upstream_response_failed"
	if rawCode, found := fields["code"]; found && !isJSONNull(rawCode) {
		if json.Unmarshal(rawCode, &code) != nil || code == "" || containsUnsafeControl(code) || strings.Contains(code, "@cf/") {
			return nil, normalize.InvalidUpstreamResponse()
		}
	}
	return map[string]string{"code": code, "message": "Upstream response failed."}, nil
}

func sanitizeNativeRawValue(raw json.RawMessage, shortModel, fullModel string) (any, error) {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	return sanitizeNativeValue(value, shortModel, fullModel)
}

func sanitizeNativeValue(value any, shortModel, fullModel string) (any, error) {
	return sanitizeNativeValueDepth(value, shortModel, fullModel, 0)
}

func sanitizeNativeValueDepth(value any, shortModel, fullModel string, depth int) (any, error) {
	if depth > 64 {
		return nil, normalize.InvalidUpstreamResponse()
	}
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for name, child := range typed {
			if providerSpecificResponseField(name) {
				continue
			}
			if name == "model" {
				result[name] = shortModel
				continue
			}
			sanitized, err := sanitizeNativeValueDepth(child, shortModel, fullModel, depth+1)
			if err != nil {
				return nil, err
			}
			result[name] = sanitized
		}
		return result, nil
	case []any:
		result := make([]any, 0, len(typed))
		for _, child := range typed {
			sanitized, err := sanitizeNativeValueDepth(child, shortModel, fullModel, depth+1)
			if err != nil {
				return nil, err
			}
			result = append(result, sanitized)
		}
		return result, nil
	case string:
		value := typed
		if fullModel != "" {
			value = strings.ReplaceAll(value, fullModel, shortModel)
		}
		if strings.Contains(value, "@cf/") {
			return nil, normalize.InvalidUpstreamResponse()
		}
		return value, nil
	case nil, bool, float64:
		return typed, nil
	default:
		return nil, normalize.InvalidUpstreamResponse()
	}
}

func providerSpecificResponseField(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "provider") || strings.Contains(lower, "cloudflare") || strings.Contains(lower, "debug") ||
		strings.HasPrefix(lower, "cf_") || strings.HasPrefix(lower, "cf-") || lower == "system_fingerprint"
}

func ensureNativeResponseSafe(value any, fullModel string) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return normalize.InvalidUpstreamResponse()
	}
	body := string(encoded)
	if strings.Contains(body, "@cf/") || (fullModel != "" && strings.Contains(body, fullModel)) {
		return normalize.InvalidUpstreamResponse()
	}
	return nil
}

func sanitizeNativeResponseEvent(data, shortModel, fullModel string) (string, map[string]any, error) {
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(data), &object) != nil || object == nil {
		return "", nil, normalize.InvalidUpstreamResponse()
	}
	eventType, err := upstreamRequiredString(object, "type")
	if err != nil || eventType == "error" || !strings.HasPrefix(eventType, "response.") || providerSpecificResponseField(eventType) {
		return "", nil, normalize.InvalidUpstreamResponse()
	}
	result := make(map[string]any, len(object))
	for name, raw := range object {
		if name == "type" || name == "sequence_number" || providerSpecificResponseField(name) {
			continue
		}
		if name == "response" {
			var responseObject map[string]json.RawMessage
			if json.Unmarshal(raw, &responseObject) != nil || responseObject == nil {
				return "", nil, normalize.InvalidUpstreamResponse()
			}
			sanitized, err := sanitizeNativeResponseObject(responseObject, shortModel, fullModel)
			if err != nil {
				return "", nil, err
			}
			result[name] = sanitized
			continue
		}
		value, err := sanitizeNativeRawValue(raw, shortModel, fullModel)
		if err != nil {
			return "", nil, err
		}
		result[name] = value
	}
	if err := ensureNativeResponseSafe(result, fullModel); err != nil {
		return "", nil, err
	}
	return eventType, result, nil
}

func terminalResponsesEvent(eventType string) bool {
	switch eventType {
	case "response.completed", "response.incomplete", "response.failed", "response.cancelled":
		return true
	default:
		return false
	}
}
