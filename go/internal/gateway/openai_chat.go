package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

const maxChatChoices = 16

type preparedChatRequest struct {
	model    string
	stream   bool
	messages []map[string]any
	options  map[string]any
}

func (request preparedChatRequest) upstreamBody(fullModel string) ([]byte, error) {
	body := make(map[string]any, len(request.options)+3)
	body["model"] = fullModel
	body["messages"] = request.messages
	body["stream"] = request.stream
	for name, value := range request.options {
		body[name] = value
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, invalidOpenAIRequest()
	}
	return encoded, nil
}

func parseChatRequest(body []byte) (preparedChatRequest, error) {
	object, err := decodeJSONObject(body, MaxRequestBodyBytes)
	if err != nil {
		return preparedChatRequest{}, err
	}
	model, err := requiredString(object, "model")
	if err != nil {
		return preparedChatRequest{}, err
	}
	messagesRaw, found := object["messages"]
	if !found || isJSONNull(messagesRaw) {
		return preparedChatRequest{}, invalidOpenAIRequest()
	}
	messages, err := parseChatMessages(messagesRaw)
	if err != nil {
		return preparedChatRequest{}, err
	}
	stream, _, err := optionalBool(object, "stream")
	if err != nil {
		return preparedChatRequest{}, err
	}
	options, err := parseChatOptions(object, stream)
	if err != nil {
		return preparedChatRequest{}, err
	}
	return preparedChatRequest{model: model, stream: stream, messages: messages, options: options}, nil
}

func parseChatMessages(raw json.RawMessage) ([]map[string]any, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
		return nil, invalidOpenAIRequest()
	}
	messages := make([]map[string]any, 0, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, invalidOpenAIRequest()
		}
		role, err := requiredString(fields, "role")
		if err != nil {
			return nil, err
		}
		message := map[string]any{"role": role}
		name, hasName, err := optionalString(fields, "name")
		if err != nil {
			return nil, err
		}
		if hasName {
			if !validFunctionName(name) {
				return nil, invalidOpenAIRequest()
			}
		}

		switch role {
		case "system", "developer", "user":
			if hasName {
				message["name"] = name
			}
			content, present, err := parseTextContent(fields, true)
			if err != nil || !present {
				return nil, firstError(err, invalidOpenAIRequest())
			}
			message["content"] = content
		case "assistant":
			if hasName {
				message["name"] = name
			}
			content, present, err := parseTextContent(fields, false)
			if err != nil {
				return nil, err
			}
			toolCalls, hasToolCalls, err := parseAssistantToolCalls(fields["tool_calls"])
			if err != nil {
				return nil, err
			}
			if !present && !hasToolCalls {
				return nil, invalidOpenAIRequest()
			}
			if present {
				message["content"] = content
			}
			if hasToolCalls {
				message["tool_calls"] = toolCalls
			}
		case "tool":
			content, present, err := parseTextContent(fields, true)
			if err != nil || !present {
				return nil, firstError(err, invalidOpenAIRequest())
			}
			toolCallID, err := requiredString(fields, "tool_call_id")
			if err != nil || !validPublicIdentifier(toolCallID) {
				return nil, invalidOpenAIRequest()
			}
			message["content"] = content
			message["tool_call_id"] = toolCallID
		default:
			return nil, unsupportedOpenAIFeature()
		}
		messages = append(messages, message)
	}
	return messages, nil
}

func parseTextContent(fields map[string]json.RawMessage, required bool) (string, bool, error) {
	raw, found := fields["content"]
	if !found || isJSONNull(raw) {
		if required {
			return "", false, invalidOpenAIRequest()
		}
		return "", false, nil
	}
	var content string
	if json.Unmarshal(raw, &content) != nil {
		return "", false, unsupportedOpenAIFeature()
	}
	return content, true, nil
}

func parseAssistantToolCalls(raw json.RawMessage) ([]map[string]any, bool, error) {
	if isJSONNull(raw) {
		return nil, false, nil
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
		return nil, false, invalidOpenAIRequest()
	}
	toolCalls := make([]map[string]any, 0, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, false, invalidOpenAIRequest()
		}
		callID, err := requiredString(fields, "id")
		if err != nil || !validPublicIdentifier(callID) {
			return nil, false, invalidOpenAIRequest()
		}
		callType, err := requiredString(fields, "type")
		if err != nil || callType != "function" {
			return nil, false, unsupportedOpenAIFeature()
		}
		var function map[string]json.RawMessage
		if json.Unmarshal(fields["function"], &function) != nil || function == nil {
			return nil, false, invalidOpenAIRequest()
		}
		name, err := requiredString(function, "name")
		if err != nil || !validFunctionName(name) {
			return nil, false, invalidOpenAIRequest()
		}
		arguments, err := requiredString(function, "arguments")
		if err != nil || !json.Valid([]byte(arguments)) {
			return nil, false, invalidOpenAIRequest()
		}
		toolCalls = append(toolCalls, map[string]any{
			"id":   callID,
			"type": "function",
			"function": map[string]string{
				"name":      name,
				"arguments": arguments,
			},
		})
	}
	return toolCalls, true, nil
}

func parseChatOptions(object map[string]json.RawMessage, stream bool) (map[string]any, error) {
	options := make(map[string]any)
	for _, name := range []string{"frequency_penalty", "presence_penalty", "temperature", "top_p"} {
		if raw, found := object[name]; found && !isJSONNull(raw) {
			var value float64
			if json.Unmarshal(raw, &value) != nil || math.IsInf(value, 0) || math.IsNaN(value) {
				return nil, invalidOpenAIRequest()
			}
			options[name] = json.RawMessage(raw)
		}
	}
	for _, name := range []string{"logprobs", "parallel_tool_calls"} {
		if value, present, err := optionalBool(object, name); err != nil {
			return nil, err
		} else if present {
			options[name] = value
		}
	}
	if value, present, err := optionalInteger(object, "n", 1, maxChatChoices); err != nil {
		return nil, err
	} else if present {
		options["n"] = value
	}
	if value, present, err := optionalInteger(object, "top_logprobs", 0, 20); err != nil {
		return nil, err
	} else if present {
		options["top_logprobs"] = value
	}
	if value, present, err := optionalInteger(object, "seed", math.MinInt32, math.MaxInt32); err != nil {
		return nil, err
	} else if present {
		options["seed"] = value
	}

	maxTokens, hasMaxTokens, err := optionalInteger(object, "max_tokens", 1, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	maxCompletionTokens, hasMaxCompletionTokens, err := optionalInteger(object, "max_completion_tokens", 1, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	if hasMaxTokens && hasMaxCompletionTokens && maxTokens != maxCompletionTokens {
		return nil, invalidOpenAIRequest()
	}
	if hasMaxTokens {
		options["max_tokens"] = maxTokens
	} else if hasMaxCompletionTokens {
		options["max_tokens"] = maxCompletionTokens
	}

	for _, name := range []string{"user", "reasoning_effort", "service_tier", "verbosity"} {
		if value, present, err := optionalString(object, name); err != nil {
			return nil, err
		} else if present {
			options[name] = value
		}
	}
	for _, name := range []string{"logit_bias", "response_format"} {
		if raw, found := object[name]; found && !isJSONNull(raw) {
			var value map[string]json.RawMessage
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return nil, invalidOpenAIRequest()
			}
			options[name] = json.RawMessage(raw)
		}
	}
	if raw, found := object["stop"]; found && !isJSONNull(raw) {
		stop, err := parseStop(raw)
		if err != nil {
			return nil, err
		}
		options["stop"] = stop
	}
	if raw, found := object["stream_options"]; found && !isJSONNull(raw) {
		if !stream {
			return nil, invalidOpenAIRequest()
		}
		streamOptions, err := parseStreamOptions(raw)
		if err != nil {
			return nil, err
		}
		options["stream_options"] = streamOptions
	}
	if raw, found := object["tools"]; found && !isJSONNull(raw) {
		tools, err := parseFunctionTools(raw)
		if err != nil {
			return nil, err
		}
		options["tools"] = tools
	}
	if raw, found := object["tool_choice"]; found && !isJSONNull(raw) {
		choice, err := parseToolChoice(raw)
		if err != nil {
			return nil, err
		}
		options["tool_choice"] = choice
	}
	for _, name := range []string{"audio", "functions", "function_call", "metadata", "modalities", "prediction", "store", "web_search_options"} {
		if raw, found := object[name]; found && !isJSONNull(raw) {
			return nil, unsupportedOpenAIFeature()
		}
	}
	return options, nil
}

func parseStop(raw json.RawMessage) (any, error) {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return single, nil
	}
	var multiple []string
	if json.Unmarshal(raw, &multiple) != nil || len(multiple) == 0 || len(multiple) > 16 {
		return nil, invalidOpenAIRequest()
	}
	return multiple, nil
}

func parseStreamOptions(raw json.RawMessage) (map[string]any, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalidOpenAIRequest()
	}
	result := make(map[string]any)
	if value, present, err := optionalBool(fields, "include_usage"); err != nil {
		return nil, err
	} else if present {
		result["include_usage"] = value
	}
	return result, nil
}

func parseFunctionTools(raw json.RawMessage) ([]map[string]any, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 || len(values) > 128 {
		return nil, invalidOpenAIRequest()
	}
	tools := make([]map[string]any, 0, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, invalidOpenAIRequest()
		}
		toolType, err := requiredString(fields, "type")
		if err != nil || toolType != "function" {
			return nil, unsupportedOpenAIFeature()
		}
		var function map[string]json.RawMessage
		if json.Unmarshal(fields["function"], &function) != nil || function == nil {
			return nil, invalidOpenAIRequest()
		}
		name, err := requiredString(function, "name")
		if err != nil || !validFunctionName(name) {
			return nil, invalidOpenAIRequest()
		}
		definition := map[string]any{"name": name}
		if description, present, err := optionalString(function, "description"); err != nil {
			return nil, err
		} else if present {
			definition["description"] = description
		}
		if parameters, found := function["parameters"]; found && !isJSONNull(parameters) {
			var schema map[string]json.RawMessage
			if json.Unmarshal(parameters, &schema) != nil || schema == nil {
				return nil, invalidOpenAIRequest()
			}
			definition["parameters"] = json.RawMessage(parameters)
		}
		if strict, present, err := optionalBool(function, "strict"); err != nil {
			return nil, err
		} else if present {
			definition["strict"] = strict
		}
		tools = append(tools, map[string]any{"type": "function", "function": definition})
	}
	return tools, nil
}

func parseToolChoice(raw json.RawMessage) (any, error) {
	var choice string
	if json.Unmarshal(raw, &choice) == nil {
		switch choice {
		case "none", "auto", "required":
			return choice, nil
		default:
			return nil, invalidOpenAIRequest()
		}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalidOpenAIRequest()
	}
	choiceType, err := requiredString(fields, "type")
	if err != nil || choiceType != "function" {
		return nil, unsupportedOpenAIFeature()
	}
	var function map[string]json.RawMessage
	if json.Unmarshal(fields["function"], &function) != nil || function == nil {
		return nil, invalidOpenAIRequest()
	}
	name, err := requiredString(function, "name")
	if err != nil || !validFunctionName(name) {
		return nil, invalidOpenAIRequest()
	}
	return map[string]any{"type": "function", "function": map[string]string{"name": name}}, nil
}

func validFunctionName(value string) bool {
	return value != "" && len(value) <= 128 && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\r\n\t") && !containsUnsafeControl(value)
}

func firstError(primary, fallback error) error {
	if primary != nil {
		return primary
	}
	return fallback
}

type functionToolCall struct {
	ID        string
	Name      string
	Arguments string
}

func (call functionToolCall) body() map[string]any {
	return map[string]any{
		"id":   call.ID,
		"type": "function",
		"function": map[string]string{
			"name":      call.Name,
			"arguments": call.Arguments,
		},
	}
}

type chatCompletionChoice struct {
	Index        int
	Content      *string
	ToolCalls    []functionToolCall
	FinishReason *string
	StopSequence *string
}

type chatCompletionResult struct {
	Choices []chatCompletionChoice
	Usage   *normalize.Usage
}

func parseChatCompletion(reader io.Reader) (chatCompletionResult, error) {
	object, err := decodeUpstreamJSONObject(reader)
	if err != nil {
		return chatCompletionResult{}, err
	}
	var rawChoices []json.RawMessage
	if json.Unmarshal(object["choices"], &rawChoices) != nil {
		return chatCompletionResult{}, normalize.InvalidUpstreamResponse()
	}
	choices := make([]chatCompletionChoice, 0, len(rawChoices))
	seen := make(map[int]struct{}, len(rawChoices))
	for _, rawChoice := range rawChoices {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawChoice, &fields) != nil || fields == nil {
			return chatCompletionResult{}, normalize.InvalidUpstreamResponse()
		}
		var index int
		if json.Unmarshal(fields["index"], &index) != nil || index < 0 {
			return chatCompletionResult{}, normalize.InvalidUpstreamResponse()
		}
		if _, duplicate := seen[index]; duplicate {
			return chatCompletionResult{}, normalize.InvalidUpstreamResponse()
		}
		seen[index] = struct{}{}
		content, toolCalls, err := parseUpstreamAssistantMessage(fields["message"])
		if err != nil {
			return chatCompletionResult{}, err
		}
		finish, err := decodeFinishReason(fields["finish_reason"])
		if err != nil {
			return chatCompletionResult{}, err
		}
		stopSequence, err := decodeUpstreamStopSequence(fields["stop_sequence"])
		if err != nil {
			return chatCompletionResult{}, err
		}
		choices = append(choices, chatCompletionChoice{Index: index, Content: content, ToolCalls: toolCalls, FinishReason: finish, StopSequence: stopSequence})
	}
	var usage *normalize.Usage
	if rawUsage, found := object["usage"]; found {
		usage, err = decodeUsage(rawUsage)
		if err != nil {
			return chatCompletionResult{}, err
		}
	}
	return chatCompletionResult{Choices: choices, Usage: usage}, nil
}

func decodeUpstreamStopSequence(raw json.RawMessage) (*string, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || containsUnsafeControl(value) {
		return nil, normalize.InvalidUpstreamResponse()
	}
	return &value, nil
}

func parseUpstreamAssistantMessage(raw json.RawMessage) (*string, []functionToolCall, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, nil, normalize.InvalidUpstreamResponse()
	}
	var content *string
	if rawContent, found := fields["content"]; found && !isJSONNull(rawContent) {
		var value string
		if json.Unmarshal(rawContent, &value) != nil {
			return nil, nil, normalize.InvalidUpstreamResponse()
		}
		content = &value
	}
	toolCalls, err := parseUpstreamToolCalls(fields["tool_calls"])
	if err != nil {
		return nil, nil, err
	}
	if content == nil && len(toolCalls) == 0 {
		return nil, nil, normalize.InvalidUpstreamResponse()
	}
	return content, toolCalls, nil
}

func parseUpstreamToolCalls(raw json.RawMessage) ([]functionToolCall, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	result := make([]functionToolCall, 0, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, normalize.InvalidUpstreamResponse()
		}
		var id, callType string
		if json.Unmarshal(fields["id"], &id) != nil || !validPublicIdentifier(id) || json.Unmarshal(fields["type"], &callType) != nil || callType != "function" {
			return nil, normalize.InvalidUpstreamResponse()
		}
		var function map[string]json.RawMessage
		if json.Unmarshal(fields["function"], &function) != nil || function == nil {
			return nil, normalize.InvalidUpstreamResponse()
		}
		var name, arguments string
		if json.Unmarshal(function["name"], &name) != nil || !validFunctionName(name) || json.Unmarshal(function["arguments"], &arguments) != nil || !json.Valid([]byte(arguments)) {
			return nil, normalize.InvalidUpstreamResponse()
		}
		result = append(result, functionToolCall{ID: id, Name: name, Arguments: arguments})
	}
	return result, nil
}

func chatCompletionBody(result chatCompletionResult, model, requestID string, created int64) map[string]any {
	choices := make([]map[string]any, 0, len(result.Choices))
	for _, choice := range result.Choices {
		message := map[string]any{"role": "assistant"}
		if choice.Content == nil {
			message["content"] = nil
		} else {
			message["content"] = *choice.Content
		}
		if len(choice.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(choice.ToolCalls))
			for _, call := range choice.ToolCalls {
				calls = append(calls, call.body())
			}
			message["tool_calls"] = calls
		}
		var finish any
		if choice.FinishReason != nil {
			finish = *choice.FinishReason
		}
		choices = append(choices, map[string]any{
			"index":         choice.Index,
			"message":       message,
			"finish_reason": finish,
		})
	}
	body := map[string]any{
		"id":      "chatcmpl-" + requestID,
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": choices,
	}
	if result.Usage != nil {
		body["usage"] = usageBody(result.Usage)
	}
	return body
}

type functionToolCallDelta struct {
	Index     int
	ID        string
	Type      string
	Name      string
	Arguments string
}

func (delta functionToolCallDelta) body() map[string]any {
	body := map[string]any{"index": delta.Index}
	if delta.ID != "" {
		body["id"] = delta.ID
	}
	if delta.Type != "" {
		body["type"] = delta.Type
	}
	function := make(map[string]any)
	if delta.Name != "" {
		function["name"] = delta.Name
	}
	if delta.Arguments != "" {
		function["arguments"] = delta.Arguments
	}
	if len(function) > 0 {
		body["function"] = function
	}
	return body
}

type chatStreamChoice struct {
	Index          int
	Role           string
	Content        *string
	ContentPresent bool
	ToolCalls      []functionToolCallDelta
	FinishReason   *string
	StopSequence   *string
}

type chatStreamChunk struct {
	Choices []chatStreamChoice
	Usage   *normalize.Usage
}

func parseChatStreamChunk(data string) (chatStreamChunk, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &object); err != nil || object == nil {
		return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
	}
	var rawChoices []json.RawMessage
	if json.Unmarshal(object["choices"], &rawChoices) != nil {
		return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
	}
	choices := make([]chatStreamChoice, 0, len(rawChoices))
	for _, rawChoice := range rawChoices {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawChoice, &fields) != nil || fields == nil {
			return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
		}
		var index int
		if json.Unmarshal(fields["index"], &index) != nil || index < 0 {
			return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
		}
		choice := chatStreamChoice{Index: index}
		var delta map[string]json.RawMessage
		if json.Unmarshal(fields["delta"], &delta) != nil || delta == nil {
			return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
		}
		if rawRole, found := delta["role"]; found && !isJSONNull(rawRole) {
			if json.Unmarshal(rawRole, &choice.Role) != nil || choice.Role != "assistant" {
				return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
			}
		}
		if rawContent, found := delta["content"]; found {
			choice.ContentPresent = true
			if !isJSONNull(rawContent) {
				var content string
				if json.Unmarshal(rawContent, &content) != nil {
					return chatStreamChunk{}, normalize.InvalidUpstreamResponse()
				}
				choice.Content = &content
			}
		}
		if rawToolCalls, found := delta["tool_calls"]; found && !isJSONNull(rawToolCalls) {
			toolCalls, err := parseToolCallDeltas(rawToolCalls)
			if err != nil {
				return chatStreamChunk{}, err
			}
			choice.ToolCalls = toolCalls
		}
		finish, err := decodeFinishReason(fields["finish_reason"])
		if err != nil {
			return chatStreamChunk{}, err
		}
		choice.FinishReason = finish
		stopSequence, err := decodeUpstreamStopSequence(fields["stop_sequence"])
		if err != nil {
			return chatStreamChunk{}, err
		}
		choice.StopSequence = stopSequence
		choices = append(choices, choice)
	}
	var usage *normalize.Usage
	if rawUsage, found := object["usage"]; found {
		var err error
		usage, err = decodeUsage(rawUsage)
		if err != nil {
			return chatStreamChunk{}, err
		}
	}
	return chatStreamChunk{Choices: choices, Usage: usage}, nil
}

func parseToolCallDeltas(raw json.RawMessage) ([]functionToolCallDelta, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	result := make([]functionToolCallDelta, 0, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, normalize.InvalidUpstreamResponse()
		}
		var delta functionToolCallDelta
		if json.Unmarshal(fields["index"], &delta.Index) != nil || delta.Index < 0 {
			return nil, normalize.InvalidUpstreamResponse()
		}
		if rawID, found := fields["id"]; found && !isJSONNull(rawID) {
			if json.Unmarshal(rawID, &delta.ID) != nil || !validPublicIdentifier(delta.ID) {
				return nil, normalize.InvalidUpstreamResponse()
			}
		}
		if rawType, found := fields["type"]; found && !isJSONNull(rawType) {
			if json.Unmarshal(rawType, &delta.Type) != nil || delta.Type != "function" {
				return nil, normalize.InvalidUpstreamResponse()
			}
		}
		if rawFunction, found := fields["function"]; found && !isJSONNull(rawFunction) {
			var function map[string]json.RawMessage
			if json.Unmarshal(rawFunction, &function) != nil || function == nil {
				return nil, normalize.InvalidUpstreamResponse()
			}
			if rawName, found := function["name"]; found && !isJSONNull(rawName) {
				if json.Unmarshal(rawName, &delta.Name) != nil || !validFunctionName(delta.Name) {
					return nil, normalize.InvalidUpstreamResponse()
				}
			}
			if rawArguments, found := function["arguments"]; found && !isJSONNull(rawArguments) {
				if json.Unmarshal(rawArguments, &delta.Arguments) != nil {
					return nil, normalize.InvalidUpstreamResponse()
				}
			}
		}
		result = append(result, delta)
	}
	return result, nil
}

func chatStreamChunkBody(chunk chatStreamChunk, model, requestID string, created int64) map[string]any {
	choices := make([]map[string]any, 0, len(chunk.Choices))
	for _, choice := range chunk.Choices {
		delta := make(map[string]any)
		if choice.Role != "" {
			delta["role"] = choice.Role
		}
		if choice.ContentPresent {
			if choice.Content == nil {
				delta["content"] = nil
			} else {
				delta["content"] = *choice.Content
			}
		}
		if len(choice.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(choice.ToolCalls))
			for _, call := range choice.ToolCalls {
				calls = append(calls, call.body())
			}
			delta["tool_calls"] = calls
		}
		var finish any
		if choice.FinishReason != nil {
			finish = *choice.FinishReason
		}
		choices = append(choices, map[string]any{
			"index":         choice.Index,
			"delta":         delta,
			"finish_reason": finish,
		})
	}
	body := map[string]any{
		"id":      "chatcmpl-" + requestID,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": choices,
	}
	if chunk.Usage != nil {
		body["usage"] = usageBody(chunk.Usage)
	}
	return body
}

type chatStreamState struct {
	assemblers map[int]*normalize.ToolCallAssembler
	finished   map[int]bool
}

func newChatStreamState() *chatStreamState {
	return &chatStreamState{
		assemblers: make(map[int]*normalize.ToolCallAssembler),
		finished:   make(map[int]bool),
	}
}

func (state *chatStreamState) accept(chunk chatStreamChunk) error {
	for _, choice := range chunk.Choices {
		if state.finished[choice.Index] {
			return normalize.InvalidUpstreamResponse()
		}
		if len(choice.ToolCalls) > 0 {
			assembler := state.assemblers[choice.Index]
			if assembler == nil {
				assembler = normalize.NewToolCallAssembler()
				state.assemblers[choice.Index] = assembler
			}
			for _, call := range choice.ToolCalls {
				if err := assembler.Add(normalize.ToolCallDelta{
					Index: call.Index, ID: call.ID, Type: call.Type, Name: call.Name, Arguments: call.Arguments,
				}); err != nil {
					return normalize.InvalidUpstreamResponse()
				}
			}
		}
		if choice.FinishReason != nil {
			assembler := state.assemblers[choice.Index]
			if *choice.FinishReason == "tool_calls" {
				if assembler == nil {
					return normalize.InvalidUpstreamResponse()
				}
				if _, err := assembler.Finalize(); err != nil {
					return normalize.InvalidUpstreamResponse()
				}
			} else if assembler != nil && len(assembler.Snapshot()) > 0 {
				return normalize.InvalidUpstreamResponse()
			}
			state.finished[choice.Index] = true
		}
	}
	return nil
}

func (state *chatStreamState) complete() error {
	for choiceIndex, assembler := range state.assemblers {
		if len(assembler.Snapshot()) > 0 && !state.finished[choiceIndex] {
			return normalize.InvalidUpstreamResponse()
		}
	}
	return nil
}

func handleOpenAIChatCompletions(response http.ResponseWriter, request *http.Request, requestID string, body []byte, client cloudflareAIClient) {
	prepared, err := parseChatRequest(body)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	fullModel, err := client.ResolveModel(request.Context(), prepared.model)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	upstreamBody, err := prepared.upstreamBody(fullModel)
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
		streamOpenAIChat(response, request, requestID, prepared.model, upstream)
		return
	}

	result, parseErr := parseChatCompletion(upstream.Body)
	closeErr := upstream.Body.Close()
	if parseErr != nil || closeErr != nil {
		writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
		return
	}
	writeJSON(response, requestID, http.StatusOK, chatCompletionBody(result, prepared.model, requestID, requestCreatedAt()))
}

func streamOpenAIChat(response http.ResponseWriter, request *http.Request, requestID, model string, upstream *http.Response) {
	defer closeUpstreamResponse(upstream)
	flusher, err := startOpenAIStream(response, requestID)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	decoder := sse.NewDecoder(upstream.Body, sse.DefaultMaxEventBytes)
	state := newChatStreamState()
	created := requestCreatedAt()
	for {
		event, decodeErr := decoder.Next()
		if decodeErr != nil {
			if request.Context().Err() != nil {
				return
			}
			if errors.Is(decodeErr, io.EOF) {
				decodeErr = normalize.InvalidUpstreamResponse()
			}
			writeOpenAIStreamError(response, flusher, requestID, decodeErr)
			return
		}
		if event.Done {
			if err := state.complete(); err != nil {
				writeOpenAIStreamError(response, flusher, requestID, err)
				return
			}
			_ = writeOpenAIStreamDone(response, flusher)
			return
		}
		chunk, parseErr := parseChatStreamChunk(event.Data)
		if parseErr == nil {
			parseErr = state.accept(chunk)
		}
		if parseErr != nil {
			writeOpenAIStreamError(response, flusher, requestID, parseErr)
			return
		}
		if err := writeOpenAIStreamData(response, flusher, chatStreamChunkBody(chunk, model, requestID, created)); err != nil {
			return
		}
	}
}

func decodeChatStream(reader io.Reader, requestContext context.Context, emit func(chatStreamChunk) error) error {
	decoder := sse.NewDecoder(reader, sse.DefaultMaxEventBytes)
	state := newChatStreamState()
	for {
		event, err := decoder.Next()
		if err != nil {
			if requestContext != nil && requestContext.Err() != nil {
				return requestContext.Err()
			}
			if errors.Is(err, io.EOF) {
				return normalize.InvalidUpstreamResponse()
			}
			return err
		}
		if event.Done {
			return state.complete()
		}
		chunk, err := parseChatStreamChunk(event.Data)
		if err == nil {
			err = state.accept(chunk)
		}
		if err != nil {
			return err
		}
		if emit == nil {
			return normalize.InvalidUpstreamResponse()
		}
		if err := emit(chunk); err != nil {
			return err
		}
	}
}
