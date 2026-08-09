package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

const (
	defaultAnthropicVersion = "2023-06-01"
	maxAnthropicTools       = 128
	maxAnthropicStops       = 16
	maxAnthropicStopBytes   = 4096
)

type preparedAnthropicRequest struct {
	model  string
	stream bool
	chat   preparedChatRequest
}

func invalidAnthropicRequest() error {
	return &openAIRequestError{problem: safeError{
		Status:  http.StatusBadRequest,
		Code:    "invalid_request",
		Message: "Invalid Anthropic request.",
	}}
}

func unsupportedAnthropicFeature() error {
	return &openAIRequestError{problem: safeError{
		Status:  http.StatusBadRequest,
		Code:    "unsupported_feature",
		Message: "This Anthropic feature is not supported by the gateway.",
	}}
}

func validateAnthropicHeaders(request *http.Request) error {
	if request == nil {
		return invalidAnthropicRequest()
	}
	versions := request.Header.Values("Anthropic-Version")
	if len(versions) > 1 {
		return invalidAnthropicRequest()
	}
	if len(versions) == 1 && versions[0] != defaultAnthropicVersion {
		return invalidAnthropicRequest()
	}
	for _, beta := range request.Header.Values("Anthropic-Beta") {
		if strings.TrimSpace(beta) != "" {
			return unsupportedAnthropicFeature()
		}
	}
	return nil
}

func parseAnthropicRequest(request *http.Request, body []byte) (preparedAnthropicRequest, error) {
	if err := validateAnthropicHeaders(request); err != nil {
		return preparedAnthropicRequest{}, err
	}
	object, err := decodeJSONObject(body, MaxRequestBodyBytes)
	if err != nil {
		return preparedAnthropicRequest{}, invalidAnthropicRequest()
	}
	if err := rejectUnsupportedAnthropicFields(object, map[string]struct{}{
		"model": {}, "max_tokens": {}, "messages": {}, "system": {}, "stream": {},
		"stop_sequences": {}, "temperature": {}, "top_p": {}, "top_k": {},
		"tools": {}, "tool_choice": {}, "metadata": {},
	}); err != nil {
		return preparedAnthropicRequest{}, err
	}

	model, err := requiredString(object, "model")
	if err != nil {
		return preparedAnthropicRequest{}, invalidAnthropicRequest()
	}
	maxTokens, hasMaxTokens, err := optionalInteger(object, "max_tokens", 1, math.MaxInt32)
	if err != nil || !hasMaxTokens {
		return preparedAnthropicRequest{}, invalidAnthropicRequest()
	}
	stream, _, err := optionalBool(object, "stream")
	if err != nil {
		return preparedAnthropicRequest{}, invalidAnthropicRequest()
	}

	messages := make([]map[string]any, 0)
	if rawSystem, found := object["system"]; found && !isJSONNull(rawSystem) {
		systemMessages, parseErr := parseAnthropicSystem(rawSystem)
		if parseErr != nil {
			return preparedAnthropicRequest{}, parseErr
		}
		messages = append(messages, systemMessages...)
	}
	rawMessages, found := object["messages"]
	if !found || isJSONNull(rawMessages) {
		return preparedAnthropicRequest{}, invalidAnthropicRequest()
	}
	conversation, err := parseAnthropicMessages(rawMessages)
	if err != nil {
		return preparedAnthropicRequest{}, err
	}
	messages = append(messages, conversation...)

	options := map[string]any{"max_tokens": maxTokens}
	if stream {
		options["stream_options"] = map[string]bool{"include_usage": true}
	}
	if err := parseAnthropicSamplingOptions(object, options); err != nil {
		return preparedAnthropicRequest{}, err
	}
	if rawStops, found := object["stop_sequences"]; found && !isJSONNull(rawStops) {
		stops, parseErr := parseAnthropicStops(rawStops)
		if parseErr != nil {
			return preparedAnthropicRequest{}, parseErr
		}
		if len(stops) > 0 {
			options["stop"] = stops
		}
	}
	if rawMetadata, found := object["metadata"]; found && !isJSONNull(rawMetadata) {
		userID, hasUserID, parseErr := parseAnthropicMetadata(rawMetadata)
		if parseErr != nil {
			return preparedAnthropicRequest{}, parseErr
		}
		if hasUserID {
			options["user"] = userID
		}
	}

	toolNames := make(map[string]struct{})
	if rawTools, found := object["tools"]; found && !isJSONNull(rawTools) {
		tools, names, parseErr := parseAnthropicTools(rawTools)
		if parseErr != nil {
			return preparedAnthropicRequest{}, parseErr
		}
		toolNames = names
		if len(tools) > 0 {
			options["tools"] = tools
		}
	}
	if rawChoice, found := object["tool_choice"]; found && !isJSONNull(rawChoice) {
		choice, parallel, parseErr := parseAnthropicToolChoice(rawChoice, toolNames)
		if parseErr != nil {
			return preparedAnthropicRequest{}, parseErr
		}
		options["tool_choice"] = choice
		if parallel != nil {
			options["parallel_tool_calls"] = *parallel
		}
	}

	chat := preparedChatRequest{model: model, stream: stream, messages: messages, options: options}
	return preparedAnthropicRequest{model: model, stream: stream, chat: chat}, nil
}

func rejectUnsupportedAnthropicFields(fields map[string]json.RawMessage, allowed map[string]struct{}) error {
	for name, value := range fields {
		if _, ok := allowed[name]; !ok && !isJSONNull(value) {
			return unsupportedAnthropicFeature()
		}
	}
	return nil
}

func parseAnthropicSystem(raw json.RawMessage) ([]map[string]any, error) {
	values, err := parseAnthropicTextValues(raw, false)
	if err != nil {
		return nil, err
	}
	messages := make([]map[string]any, 0, len(values))
	for _, value := range values {
		messages = append(messages, map[string]any{"role": "system", "content": value})
	}
	return messages, nil
}

func parseAnthropicTextValues(raw json.RawMessage, allowEmptyArray bool) ([]string, error) {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		if containsUnsafeControl(single) {
			return nil, invalidAnthropicRequest()
		}
		return []string{single}, nil
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || (!allowEmptyArray && len(blocks) == 0) {
		return nil, invalidAnthropicRequest()
	}
	values := make([]string, 0, len(blocks))
	for _, rawBlock := range blocks {
		var block map[string]json.RawMessage
		if json.Unmarshal(rawBlock, &block) != nil || block == nil {
			return nil, invalidAnthropicRequest()
		}
		if err := rejectUnsupportedAnthropicFields(block, map[string]struct{}{"type": {}, "text": {}}); err != nil {
			return nil, err
		}
		blockType, err := requiredString(block, "type")
		if err != nil {
			return nil, invalidAnthropicRequest()
		}
		if blockType != "text" {
			return nil, unsupportedAnthropicFeature()
		}
		text, err := requiredAnthropicText(block, "text")
		if err != nil {
			return nil, err
		}
		values = append(values, text)
	}
	return values, nil
}

func requiredAnthropicText(fields map[string]json.RawMessage, name string) (string, error) {
	raw, found := fields[name]
	if !found || isJSONNull(raw) {
		return "", invalidAnthropicRequest()
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || containsUnsafeControl(value) {
		return "", invalidAnthropicRequest()
	}
	return value, nil
}

func parseAnthropicMessages(raw json.RawMessage) ([]map[string]any, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
		return nil, invalidAnthropicRequest()
	}
	messages := make([]map[string]any, 0, len(values))
	outstanding := make(map[string]struct{})
	seenToolUses := make(map[string]struct{})
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, invalidAnthropicRequest()
		}
		if err := rejectUnsupportedAnthropicFields(fields, map[string]struct{}{"role": {}, "content": {}}); err != nil {
			return nil, err
		}
		role, err := requiredString(fields, "role")
		if err != nil {
			return nil, invalidAnthropicRequest()
		}
		content, found := fields["content"]
		if !found || isJSONNull(content) {
			return nil, invalidAnthropicRequest()
		}
		switch role {
		case "assistant":
			if len(outstanding) != 0 {
				return nil, invalidAnthropicRequest()
			}
			message, calls, parseErr := parseAnthropicAssistantContent(content, seenToolUses)
			if parseErr != nil {
				return nil, parseErr
			}
			messages = append(messages, message)
			for _, call := range calls {
				seenToolUses[call.ID] = struct{}{}
				outstanding[call.ID] = struct{}{}
			}
		case "user":
			converted, parseErr := parseAnthropicUserContent(content, outstanding)
			if parseErr != nil {
				return nil, parseErr
			}
			messages = append(messages, converted...)
		default:
			return nil, invalidAnthropicRequest()
		}
	}
	if len(outstanding) != 0 {
		return nil, invalidAnthropicRequest()
	}
	return messages, nil
}

func parseAnthropicAssistantContent(raw json.RawMessage, seenToolUses map[string]struct{}) (map[string]any, []functionToolCall, error) {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		if containsUnsafeControl(single) {
			return nil, nil, invalidAnthropicRequest()
		}
		return map[string]any{"role": "assistant", "content": single}, nil, nil
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return nil, nil, invalidAnthropicRequest()
	}
	var text strings.Builder
	textSeen := false
	toolPhase := false
	calls := make([]functionToolCall, 0)
	for _, rawBlock := range blocks {
		var block map[string]json.RawMessage
		if json.Unmarshal(rawBlock, &block) != nil || block == nil {
			return nil, nil, invalidAnthropicRequest()
		}
		blockType, err := requiredString(block, "type")
		if err != nil {
			return nil, nil, invalidAnthropicRequest()
		}
		switch blockType {
		case "text":
			if toolPhase {
				return nil, nil, unsupportedAnthropicFeature()
			}
			if err := rejectUnsupportedAnthropicFields(block, map[string]struct{}{"type": {}, "text": {}}); err != nil {
				return nil, nil, err
			}
			value, parseErr := requiredAnthropicText(block, "text")
			if parseErr != nil {
				return nil, nil, parseErr
			}
			textSeen = true
			text.WriteString(value)
		case "tool_use":
			toolPhase = true
			call, parseErr := parseAnthropicToolUse(block)
			if parseErr != nil {
				return nil, nil, parseErr
			}
			if _, duplicate := seenToolUses[call.ID]; duplicate {
				return nil, nil, invalidAnthropicRequest()
			}
			for _, existing := range calls {
				if existing.ID == call.ID {
					return nil, nil, invalidAnthropicRequest()
				}
			}
			calls = append(calls, call)
		default:
			return nil, nil, unsupportedAnthropicFeature()
		}
	}
	if !textSeen && len(calls) == 0 {
		return nil, nil, invalidAnthropicRequest()
	}
	message := map[string]any{"role": "assistant"}
	if textSeen {
		message["content"] = text.String()
	}
	if len(calls) > 0 {
		converted := make([]map[string]any, 0, len(calls))
		for _, call := range calls {
			converted = append(converted, call.body())
		}
		message["tool_calls"] = converted
	}
	return message, calls, nil
}

func parseAnthropicToolUse(block map[string]json.RawMessage) (functionToolCall, error) {
	if err := rejectUnsupportedAnthropicFields(block, map[string]struct{}{"type": {}, "id": {}, "name": {}, "input": {}}); err != nil {
		return functionToolCall{}, err
	}
	id, err := requiredString(block, "id")
	if err != nil || !validPublicIdentifier(id) {
		return functionToolCall{}, invalidAnthropicRequest()
	}
	name, err := requiredString(block, "name")
	if err != nil || !validFunctionName(name) {
		return functionToolCall{}, invalidAnthropicRequest()
	}
	arguments, err := compactAnthropicJSONObject(block["input"])
	if err != nil {
		return functionToolCall{}, err
	}
	return functionToolCall{ID: id, Name: name, Arguments: arguments}, nil
}

func compactAnthropicJSONObject(raw json.RawMessage) (string, error) {
	if isJSONNull(raw) {
		return "", invalidAnthropicRequest()
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return "", invalidAnthropicRequest()
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return "", invalidAnthropicRequest()
	}
	return compact.String(), nil
}

func parseAnthropicUserContent(raw json.RawMessage, outstanding map[string]struct{}) ([]map[string]any, error) {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		if containsUnsafeControl(single) || len(outstanding) != 0 {
			return nil, invalidAnthropicRequest()
		}
		return []map[string]any{{"role": "user", "content": single}}, nil
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return nil, invalidAnthropicRequest()
	}
	converted := make([]map[string]any, 0, len(blocks)+1)
	var text strings.Builder
	textSeen := false
	for _, rawBlock := range blocks {
		var block map[string]json.RawMessage
		if json.Unmarshal(rawBlock, &block) != nil || block == nil {
			return nil, invalidAnthropicRequest()
		}
		blockType, err := requiredString(block, "type")
		if err != nil {
			return nil, invalidAnthropicRequest()
		}
		switch blockType {
		case "tool_result":
			if textSeen {
				return nil, unsupportedAnthropicFeature()
			}
			message, toolUseID, parseErr := parseAnthropicToolResult(block)
			if parseErr != nil {
				return nil, parseErr
			}
			if _, found := outstanding[toolUseID]; !found {
				return nil, invalidAnthropicRequest()
			}
			delete(outstanding, toolUseID)
			converted = append(converted, message)
		case "text":
			if len(outstanding) != 0 {
				return nil, invalidAnthropicRequest()
			}
			if err := rejectUnsupportedAnthropicFields(block, map[string]struct{}{"type": {}, "text": {}}); err != nil {
				return nil, err
			}
			value, parseErr := requiredAnthropicText(block, "text")
			if parseErr != nil {
				return nil, parseErr
			}
			textSeen = true
			text.WriteString(value)
		default:
			return nil, unsupportedAnthropicFeature()
		}
	}
	if len(outstanding) != 0 {
		return nil, invalidAnthropicRequest()
	}
	if textSeen {
		converted = append(converted, map[string]any{"role": "user", "content": text.String()})
	}
	if len(converted) == 0 {
		return nil, invalidAnthropicRequest()
	}
	return converted, nil
}

func parseAnthropicToolResult(block map[string]json.RawMessage) (map[string]any, string, error) {
	if err := rejectUnsupportedAnthropicFields(block, map[string]struct{}{"type": {}, "tool_use_id": {}, "content": {}, "is_error": {}}); err != nil {
		return nil, "", err
	}
	toolUseID, err := requiredString(block, "tool_use_id")
	if err != nil || !validPublicIdentifier(toolUseID) {
		return nil, "", invalidAnthropicRequest()
	}
	content := ""
	if rawContent, found := block["content"]; found && !isJSONNull(rawContent) {
		values, parseErr := parseAnthropicTextValues(rawContent, true)
		if parseErr != nil {
			return nil, "", parseErr
		}
		content = strings.Join(values, "")
	}
	isError, _, err := optionalBool(block, "is_error")
	if err != nil {
		return nil, "", invalidAnthropicRequest()
	}
	if isError {
		if content == "" {
			content = "[tool_error]"
		} else {
			content = "[tool_error]\n" + content
		}
	}
	return map[string]any{"role": "tool", "tool_call_id": toolUseID, "content": content}, toolUseID, nil
}

func parseAnthropicSamplingOptions(object map[string]json.RawMessage, options map[string]any) error {
	for _, field := range []struct {
		name       string
		minimum    float64
		maximum    float64
		maxEnabled bool
	}{
		{name: "temperature", minimum: 0, maximum: 1, maxEnabled: true},
		{name: "top_p", minimum: 0, maximum: 1, maxEnabled: true},
	} {
		raw, found := object[field.name]
		if !found || isJSONNull(raw) {
			continue
		}
		var value float64
		if json.Unmarshal(raw, &value) != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < field.minimum || (field.maxEnabled && value > field.maximum) {
			return invalidAnthropicRequest()
		}
		options[field.name] = json.RawMessage(raw)
	}
	if topK, present, err := optionalInteger(object, "top_k", 1, math.MaxInt32); err != nil {
		return invalidAnthropicRequest()
	} else if present {
		options["top_k"] = topK
	}
	return nil
}

func parseAnthropicStops(raw json.RawMessage) ([]string, error) {
	var stops []string
	if json.Unmarshal(raw, &stops) != nil || len(stops) > maxAnthropicStops {
		return nil, invalidAnthropicRequest()
	}
	seen := make(map[string]struct{}, len(stops))
	for _, stop := range stops {
		if stop == "" || len(stop) > maxAnthropicStopBytes || containsUnsafeControl(stop) {
			return nil, invalidAnthropicRequest()
		}
		if _, duplicate := seen[stop]; duplicate {
			return nil, invalidAnthropicRequest()
		}
		seen[stop] = struct{}{}
	}
	return stops, nil
}

func parseAnthropicMetadata(raw json.RawMessage) (string, bool, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return "", false, invalidAnthropicRequest()
	}
	if err := rejectUnsupportedAnthropicFields(fields, map[string]struct{}{"user_id": {}}); err != nil {
		return "", false, err
	}
	userID, present, err := optionalString(fields, "user_id")
	if err != nil || (present && (userID == "" || len(userID) > 256 || strings.TrimSpace(userID) != userID)) {
		return "", false, invalidAnthropicRequest()
	}
	return userID, present, nil
}

func parseAnthropicTools(raw json.RawMessage) ([]map[string]any, map[string]struct{}, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) > maxAnthropicTools {
		return nil, nil, invalidAnthropicRequest()
	}
	tools := make([]map[string]any, 0, len(values))
	names := make(map[string]struct{}, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, nil, invalidAnthropicRequest()
		}
		if err := rejectUnsupportedAnthropicFields(fields, map[string]struct{}{"type": {}, "name": {}, "description": {}, "input_schema": {}, "strict": {}}); err != nil {
			return nil, nil, err
		}
		if toolType, present, err := optionalString(fields, "type"); err != nil {
			return nil, nil, invalidAnthropicRequest()
		} else if present && toolType != "custom" {
			return nil, nil, unsupportedAnthropicFeature()
		}
		name, err := requiredString(fields, "name")
		if err != nil || !validFunctionName(name) {
			return nil, nil, invalidAnthropicRequest()
		}
		if _, duplicate := names[name]; duplicate {
			return nil, nil, invalidAnthropicRequest()
		}
		names[name] = struct{}{}
		schemaRaw, found := fields["input_schema"]
		if !found || isJSONNull(schemaRaw) {
			return nil, nil, invalidAnthropicRequest()
		}
		var schema map[string]json.RawMessage
		if json.Unmarshal(schemaRaw, &schema) != nil || schema == nil {
			return nil, nil, invalidAnthropicRequest()
		}
		var schemaType string
		if json.Unmarshal(schema["type"], &schemaType) != nil || schemaType != "object" {
			return nil, nil, invalidAnthropicRequest()
		}
		definition := map[string]any{"name": name, "parameters": json.RawMessage(schemaRaw)}
		if description, present, err := optionalString(fields, "description"); err != nil {
			return nil, nil, invalidAnthropicRequest()
		} else if present {
			definition["description"] = description
		}
		if strict, present, err := optionalBool(fields, "strict"); err != nil {
			return nil, nil, invalidAnthropicRequest()
		} else if present {
			definition["strict"] = strict
		}
		tools = append(tools, map[string]any{"type": "function", "function": definition})
	}
	return tools, names, nil
}

func parseAnthropicToolChoice(raw json.RawMessage, toolNames map[string]struct{}) (any, *bool, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, nil, invalidAnthropicRequest()
	}
	if err := rejectUnsupportedAnthropicFields(fields, map[string]struct{}{"type": {}, "name": {}, "disable_parallel_tool_use": {}}); err != nil {
		return nil, nil, err
	}
	choiceType, err := requiredString(fields, "type")
	if err != nil {
		return nil, nil, invalidAnthropicRequest()
	}
	name, hasName, err := optionalString(fields, "name")
	if err != nil || (hasName && !validFunctionName(name)) {
		return nil, nil, invalidAnthropicRequest()
	}
	var parallel *bool
	if disabled, present, err := optionalBool(fields, "disable_parallel_tool_use"); err != nil {
		return nil, nil, invalidAnthropicRequest()
	} else if present {
		value := !disabled
		parallel = &value
	}
	switch choiceType {
	case "auto":
		if len(toolNames) == 0 || hasName {
			return nil, nil, invalidAnthropicRequest()
		}
		return "auto", parallel, nil
	case "any":
		if len(toolNames) == 0 || hasName {
			return nil, nil, invalidAnthropicRequest()
		}
		return "required", parallel, nil
	case "none":
		if hasName || parallel != nil {
			return nil, nil, invalidAnthropicRequest()
		}
		return "none", nil, nil
	case "tool":
		if !hasName {
			return nil, nil, invalidAnthropicRequest()
		}
		if _, found := toolNames[name]; !found {
			return nil, nil, invalidAnthropicRequest()
		}
		return map[string]any{"type": "function", "function": map[string]string{"name": name}}, parallel, nil
	default:
		return nil, nil, invalidAnthropicRequest()
	}
}

func decodeAnthropicToolInput(arguments string) (map[string]any, error) {
	var input map[string]any
	if json.Unmarshal([]byte(arguments), &input) != nil || input == nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	return input, nil
}

func anthropicUsageBody(usage *normalize.Usage) map[string]int64 {
	if usage == nil {
		return map[string]int64{"input_tokens": 0, "output_tokens": 0}
	}
	return map[string]int64{"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens}
}

func anthropicStopReason(choice chatCompletionChoice) (string, any, error) {
	if choice.FinishReason == nil {
		return "", nil, normalize.InvalidUpstreamResponse()
	}
	if len(choice.ToolCalls) > 0 {
		if *choice.FinishReason != "tool_calls" || choice.StopSequence != nil {
			return "", nil, normalize.InvalidUpstreamResponse()
		}
		return "tool_use", nil, nil
	}
	if choice.StopSequence != nil {
		if *choice.FinishReason != "stop" {
			return "", nil, normalize.InvalidUpstreamResponse()
		}
		return "stop_sequence", *choice.StopSequence, nil
	}
	switch *choice.FinishReason {
	case "stop":
		return "end_turn", nil, nil
	case "length":
		return "max_tokens", nil, nil
	case "content_filter":
		return "refusal", nil, nil
	default:
		return "", nil, normalize.InvalidUpstreamResponse()
	}
}

func anthropicMessageBody(result chatCompletionResult, model, requestID string) (map[string]any, error) {
	if len(result.Choices) != 1 || result.Choices[0].Index != 0 {
		return nil, normalize.InvalidUpstreamResponse()
	}
	choice := result.Choices[0]
	content := make([]map[string]any, 0, 1+len(choice.ToolCalls))
	if choice.Content != nil {
		content = append(content, map[string]any{"type": "text", "text": *choice.Content})
	}
	for _, call := range choice.ToolCalls {
		input, err := decodeAnthropicToolInput(call.Arguments)
		if err != nil {
			return nil, err
		}
		content = append(content, map[string]any{
			"type": "tool_use", "id": call.ID, "name": call.Name, "input": input,
		})
	}
	if len(content) == 0 {
		return nil, normalize.InvalidUpstreamResponse()
	}
	stopReason, stopSequence, err := anthropicStopReason(choice)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":            "msg_" + requestID,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": stopSequence,
		"usage":         anthropicUsageBody(result.Usage),
	}, nil
}

func anthropicSafeProblem(err error) (safeError, bool) {
	if err == nil {
		return safeError{}, false
	}
	if errors.Is(err, context.Canceled) {
		return safeError{}, false
	}
	if errors.Is(err, cloudflareai.ErrModelNotFound) {
		return safeError{Status: http.StatusNotFound, Code: "model_not_found", Message: "Model was not found."}, true
	}
	if errors.Is(err, cloudflareai.ErrModelConflict) {
		return safeError{Status: http.StatusConflict, Code: "model_name_conflict", Message: "Model short name is ambiguous."}, true
	}
	var requestProblem *openAIRequestError
	if errors.As(err, &requestProblem) {
		problem := requestProblem.problem
		if problem.Code == "unsupported_feature" {
			problem.Message = "This Anthropic feature is not supported by the gateway."
		} else {
			problem.Message = "Invalid Anthropic request."
		}
		return problem, true
	}
	var upstreamProblem *normalize.Problem
	if errors.As(err, &upstreamProblem) {
		if upstreamProblem.Kind == normalize.ErrorCancelled || upstreamProblem.HTTPStatus == 0 {
			return safeError{}, false
		}
		return safeError{Status: upstreamProblem.HTTPStatus, Code: upstreamProblem.Code, Message: upstreamProblem.Message}, true
	}
	return safeErrors.Internal, true
}

func writeAnthropicError(response http.ResponseWriter, requestID string, err error) {
	problem, ok := anthropicSafeProblem(err)
	if !ok {
		return
	}
	writeSafeError(response, requestID, ProtocolAnthropic, problem)
}

func startAnthropicStream(response http.ResponseWriter, requestID string) (http.Flusher, error) {
	flusher, ok := response.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming is unavailable")
	}
	applyCommonHeaders(response.Header(), requestID)
	response.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	response.Header().Set("X-Accel-Buffering", "no")
	response.WriteHeader(http.StatusOK)
	flusher.Flush()
	return flusher, nil
}

func writeAnthropicStreamEvent(response http.ResponseWriter, flusher http.Flusher, eventName string, body any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if err := sse.Encode(response, sse.Event{Event: eventName, Data: string(encoded)}); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeAnthropicStreamError(response http.ResponseWriter, flusher http.Flusher, requestID string, err error) {
	problem, ok := anthropicSafeProblem(err)
	if !ok {
		return
	}
	_ = writeAnthropicStreamEvent(response, flusher, "error", safeErrorBody(requestID, ProtocolAnthropic, problem))
}

type anthropicStreamTranslator struct {
	response      http.ResponseWriter
	flusher       http.Flusher
	requestID     string
	messageID     string
	model         string
	nextBlock     int
	textBlock     int
	textStarted   bool
	textOpen      bool
	sawChoice     bool
	finishReason  *string
	stopSequence  *string
	usage         *normalize.Usage
	toolAssembler *normalize.ToolCallAssembler
	toolFragments map[int][]string
}

func newAnthropicStreamTranslator(response http.ResponseWriter, flusher http.Flusher, requestID, model string) *anthropicStreamTranslator {
	return &anthropicStreamTranslator{
		response:      response,
		flusher:       flusher,
		requestID:     requestID,
		messageID:     "msg_" + requestID,
		model:         model,
		toolFragments: make(map[int][]string),
	}
}

func (state *anthropicStreamTranslator) start() error {
	return writeAnthropicStreamEvent(state.response, state.flusher, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": state.messageID, "type": "message", "role": "assistant", "model": state.model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]int64{"input_tokens": 0, "output_tokens": 0},
		},
	})
}

func (state *anthropicStreamTranslator) accept(chunk chatStreamChunk) error {
	if chunk.Usage != nil {
		if state.usage != nil && *state.usage != *chunk.Usage {
			return normalize.InvalidUpstreamResponse()
		}
		copy := *chunk.Usage
		state.usage = &copy
	}
	seenChoice := false
	for _, choice := range chunk.Choices {
		if choice.Index != 0 || seenChoice || state.finishReason != nil {
			return normalize.InvalidUpstreamResponse()
		}
		seenChoice = true
		state.sawChoice = true
		if choice.ContentPresent && choice.Content != nil {
			if !state.textStarted {
				state.textBlock = state.nextBlock
				state.nextBlock++
				state.textStarted = true
				state.textOpen = true
				if err := writeAnthropicStreamEvent(state.response, state.flusher, "content_block_start", map[string]any{
					"type": "content_block_start", "index": state.textBlock,
					"content_block": map[string]any{"type": "text", "text": ""},
				}); err != nil {
					return err
				}
			}
			if *choice.Content != "" {
				if err := writeAnthropicStreamEvent(state.response, state.flusher, "content_block_delta", map[string]any{
					"type": "content_block_delta", "index": state.textBlock,
					"delta": map[string]any{"type": "text_delta", "text": *choice.Content},
				}); err != nil {
					return err
				}
			}
		}
		if len(choice.ToolCalls) > 0 {
			if state.toolAssembler == nil {
				state.toolAssembler = normalize.NewToolCallAssembler()
			}
			for _, call := range choice.ToolCalls {
				if err := state.toolAssembler.Add(normalize.ToolCallDelta{
					Index: call.Index, ID: call.ID, Type: call.Type, Name: call.Name, Arguments: call.Arguments,
				}); err != nil {
					return normalize.InvalidUpstreamResponse()
				}
				state.toolFragments[call.Index] = append(state.toolFragments[call.Index], call.Arguments)
			}
		}
		if choice.FinishReason != nil {
			value := *choice.FinishReason
			state.finishReason = &value
		}
		if choice.StopSequence != nil {
			if state.stopSequence != nil && *state.stopSequence != *choice.StopSequence {
				return normalize.InvalidUpstreamResponse()
			}
			value := *choice.StopSequence
			state.stopSequence = &value
		}
	}
	return nil
}

func (state *anthropicStreamTranslator) finish() error {
	if !state.sawChoice || state.finishReason == nil {
		return normalize.InvalidUpstreamResponse()
	}
	calls := []normalize.ToolCall(nil)
	if state.toolAssembler != nil {
		var err error
		calls, err = state.toolAssembler.Finalize()
		if err != nil {
			return normalize.InvalidUpstreamResponse()
		}
	}
	choice := chatCompletionChoice{Index: 0, FinishReason: state.finishReason, StopSequence: state.stopSequence}
	for _, call := range calls {
		choice.ToolCalls = append(choice.ToolCalls, functionToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
	}
	stopReason, stopSequence, err := anthropicStopReason(choice)
	if err != nil || (!state.textStarted && len(calls) == 0) {
		return normalize.InvalidUpstreamResponse()
	}
	if state.textOpen {
		if err := writeAnthropicStreamEvent(state.response, state.flusher, "content_block_stop", map[string]any{
			"type": "content_block_stop", "index": state.textBlock,
		}); err != nil {
			return err
		}
		state.textOpen = false
	}
	for _, call := range calls {
		if _, err := decodeAnthropicToolInput(call.Arguments); err != nil {
			return err
		}
		fragments := state.toolFragments[call.Index]
		if strings.Join(fragments, "") != call.Arguments {
			return normalize.InvalidUpstreamResponse()
		}
		blockIndex := state.nextBlock
		state.nextBlock++
		if err := writeAnthropicStreamEvent(state.response, state.flusher, "content_block_start", map[string]any{
			"type": "content_block_start", "index": blockIndex,
			"content_block": map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": map[string]any{}},
		}); err != nil {
			return err
		}
		for _, fragment := range fragments {
			if err := writeAnthropicStreamEvent(state.response, state.flusher, "content_block_delta", map[string]any{
				"type": "content_block_delta", "index": blockIndex,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": fragment},
			}); err != nil {
				return err
			}
		}
		if err := writeAnthropicStreamEvent(state.response, state.flusher, "content_block_stop", map[string]any{
			"type": "content_block_stop", "index": blockIndex,
		}); err != nil {
			return err
		}
	}
	if err := writeAnthropicStreamEvent(state.response, state.flusher, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": stopSequence},
		"usage": anthropicUsageBody(state.usage),
	}); err != nil {
		return err
	}
	return writeAnthropicStreamEvent(state.response, state.flusher, "message_stop", map[string]any{"type": "message_stop"})
}

func handleAnthropicMessages(response http.ResponseWriter, request *http.Request, requestID string, body []byte, client cloudflareAIClient) {
	prepared, err := parseAnthropicRequest(request, body)
	if err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	fullModel, err := client.ResolveModel(request.Context(), prepared.model)
	if err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	upstreamBody, err := prepared.chat.upstreamBody(fullModel)
	if err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	upstream, err := client.DoOpenAI(request.Context(), cloudflareai.EndpointChatCompletions, upstreamBody, prepared.stream)
	if err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	if err := validateUpstreamResponse(upstream); err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	if prepared.stream {
		streamAnthropicMessages(response, request, requestID, prepared.model, upstream)
		return
	}
	result, parseErr := parseChatCompletion(upstream.Body)
	closeErr := upstream.Body.Close()
	if parseErr != nil || closeErr != nil {
		writeAnthropicError(response, requestID, normalize.InvalidUpstreamResponse())
		return
	}
	downstream, err := anthropicMessageBody(result, prepared.model, requestID)
	if err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	writeJSON(response, requestID, http.StatusOK, downstream)
}

func streamAnthropicMessages(response http.ResponseWriter, request *http.Request, requestID, model string, upstream *http.Response) {
	defer closeUpstreamResponse(upstream)
	flusher, err := startAnthropicStream(response, requestID)
	if err != nil {
		writeAnthropicError(response, requestID, err)
		return
	}
	translator := newAnthropicStreamTranslator(response, flusher, requestID, model)
	if err := translator.start(); err != nil {
		return
	}
	err = decodeChatStream(upstream.Body, request.Context(), translator.accept)
	if err == nil {
		err = translator.finish()
	}
	if err != nil {
		writeAnthropicStreamError(response, flusher, requestID, err)
	}
}
