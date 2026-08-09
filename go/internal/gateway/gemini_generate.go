package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

const (
	maxGeminiContents  = 256
	maxGeminiParts     = 1024
	maxGeminiTools     = 128
	maxGeminiStops     = 16
	maxGeminiStopBytes = 4096
)

type preparedGeminiRequest struct {
	model  string
	stream bool
	chat   preparedChatRequest
}

type geminiToolDefinition struct {
	name string
	body map[string]any
}

func invalidGeminiRequest() error {
	return &openAIRequestError{problem: safeError{
		Status:  http.StatusBadRequest,
		Code:    "invalid_request",
		Message: "Invalid Gemini request.",
	}}
}

func unsupportedGeminiFeature() error {
	return &openAIRequestError{problem: safeError{
		Status:  http.StatusBadRequest,
		Code:    "unsupported_feature",
		Message: "This Gemini feature is not supported by the gateway.",
	}}
}

func parseGeminiRequest(request *http.Request, body []byte, stream bool) (preparedGeminiRequest, error) {
	if request == nil {
		return preparedGeminiRequest{}, invalidGeminiRequest()
	}
	model, err := geminiModelFromPath(request.URL.Path, stream)
	if err != nil {
		return preparedGeminiRequest{}, err
	}
	if err := validateGeminiAlt(request, stream); err != nil {
		return preparedGeminiRequest{}, err
	}

	object, err := decodeJSONObject(body, MaxRequestBodyBytes)
	if err != nil {
		return preparedGeminiRequest{}, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(object, map[string]struct{}{
		"contents": {}, "systemInstruction": {}, "tools": {}, "toolConfig": {},
		"generationConfig": {}, "safetySettings": {}, "cachedContent": {},
	}); err != nil {
		return preparedGeminiRequest{}, err
	}
	for _, name := range []string{"safetySettings", "cachedContent"} {
		if raw, found := object[name]; found && !isJSONNull(raw) && !emptyJSONArray(raw) {
			return preparedGeminiRequest{}, unsupportedGeminiFeature()
		}
	}

	messages := make([]map[string]any, 0)
	if raw, found := object["systemInstruction"]; found && !isJSONNull(raw) {
		system, parseErr := parseGeminiSystemInstruction(raw)
		if parseErr != nil {
			return preparedGeminiRequest{}, parseErr
		}
		messages = append(messages, system...)
	}
	contentsRaw, found := object["contents"]
	if !found || isJSONNull(contentsRaw) {
		return preparedGeminiRequest{}, invalidGeminiRequest()
	}
	contents, err := parseGeminiContents(contentsRaw)
	if err != nil {
		return preparedGeminiRequest{}, err
	}
	messages = append(messages, contents...)

	options := make(map[string]any)
	var tools []geminiToolDefinition
	toolNames := make(map[string]struct{})
	if raw, found := object["tools"]; found && !isJSONNull(raw) {
		tools, toolNames, err = parseGeminiTools(raw)
		if err != nil {
			return preparedGeminiRequest{}, err
		}
	}
	if raw, found := object["toolConfig"]; found && !isJSONNull(raw) {
		choice, allowed, parseErr := parseGeminiToolConfig(raw, toolNames)
		if parseErr != nil {
			return preparedGeminiRequest{}, parseErr
		}
		if allowed != nil {
			tools = filterGeminiTools(tools, allowed)
		}
		if choice != nil {
			options["tool_choice"] = choice
		}
	}
	if len(tools) > 0 {
		converted := make([]map[string]any, 0, len(tools))
		for _, tool := range tools {
			converted = append(converted, tool.body)
		}
		options["tools"] = converted
	}
	if raw, found := object["generationConfig"]; found && !isJSONNull(raw) {
		if err := parseGeminiGenerationConfig(raw, options); err != nil {
			return preparedGeminiRequest{}, err
		}
	}
	if stream {
		options["stream_options"] = map[string]any{"include_usage": true}
	}

	chat := preparedChatRequest{model: model, stream: stream, messages: messages, options: options}
	return preparedGeminiRequest{model: model, stream: stream, chat: chat}, nil
}

func geminiModelFromPath(path string, stream bool) (string, error) {
	const prefix = "/v1beta/models/"
	suffix := ":generateContent"
	if stream {
		suffix = ":streamGenerateContent"
	}
	if !strings.HasPrefix(path, prefix) {
		return "", invalidGeminiRequest()
	}
	model, ok := strings.CutSuffix(strings.TrimPrefix(path, prefix), suffix)
	if !ok || !validGeminiModelPath(model) || !validPublicIdentifier(model) {
		return "", invalidGeminiRequest()
	}
	return model, nil
}

func validateGeminiAlt(request *http.Request, stream bool) error {
	values, found := request.URL.Query()["alt"]
	if !found {
		return nil
	}
	if len(values) != 1 {
		return invalidGeminiRequest()
	}
	if stream {
		if values[0] != "sse" {
			return invalidGeminiRequest()
		}
		return nil
	}
	if values[0] != "json" {
		return invalidGeminiRequest()
	}
	return nil
}

func rejectUnsupportedGeminiFields(fields map[string]json.RawMessage, allowed map[string]struct{}) error {
	for name, raw := range fields {
		if _, ok := allowed[name]; !ok && !isJSONNull(raw) {
			return unsupportedGeminiFeature()
		}
	}
	return nil
}

func emptyJSONArray(raw json.RawMessage) bool {
	var values []json.RawMessage
	return json.Unmarshal(raw, &values) == nil && len(values) == 0
}

func parseGeminiSystemInstruction(raw json.RawMessage) ([]map[string]any, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{"role": {}, "parts": {}}); err != nil {
		return nil, err
	}
	if role, present, err := optionalString(fields, "role"); err != nil {
		return nil, invalidGeminiRequest()
	} else if present && role != "system" && role != "user" {
		return nil, invalidGeminiRequest()
	}
	parts, found := fields["parts"]
	if !found || isJSONNull(parts) {
		return nil, invalidGeminiRequest()
	}
	var values []json.RawMessage
	if json.Unmarshal(parts, &values) != nil || len(values) == 0 || len(values) > maxGeminiParts {
		return nil, invalidGeminiRequest()
	}
	messages := make([]map[string]any, 0, len(values))
	for _, value := range values {
		part, err := parseGeminiPart(value)
		if err != nil {
			return nil, err
		}
		text, ok := part["text"].(string)
		if !ok {
			return nil, unsupportedGeminiFeature()
		}
		messages = append(messages, map[string]any{"role": "system", "content": text})
	}
	return messages, nil
}

type geminiConversationState struct {
	nextID      int
	seenIDs     map[string]struct{}
	outstanding map[string]string
	byName      map[string][]string
}

func newGeminiConversationState() *geminiConversationState {
	return &geminiConversationState{
		seenIDs:     make(map[string]struct{}),
		outstanding: make(map[string]string),
		byName:      make(map[string][]string),
	}
}

func (state *geminiConversationState) register(id, name string) error {
	if id == "" {
		for {
			id = "gemini-call-" + strconv.Itoa(state.nextID)
			state.nextID++
			if _, used := state.seenIDs[id]; !used {
				break
			}
		}
	}
	if !validPublicIdentifier(id) {
		return invalidGeminiRequest()
	}
	if _, duplicate := state.seenIDs[id]; duplicate {
		return invalidGeminiRequest()
	}
	state.seenIDs[id] = struct{}{}
	state.outstanding[id] = name
	state.byName[name] = append(state.byName[name], id)
	return nil
}

func (state *geminiConversationState) lastRegisteredID(name string) string {
	ids := state.byName[name]
	if len(ids) == 0 {
		return ""
	}
	return ids[len(ids)-1]
}

func (state *geminiConversationState) consume(id, name string) (string, error) {
	if id != "" {
		if !validPublicIdentifier(id) || state.outstanding[id] != name {
			return "", invalidGeminiRequest()
		}
		delete(state.outstanding, id)
		return id, nil
	}
	for _, candidate := range state.byName[name] {
		if state.outstanding[candidate] == name {
			delete(state.outstanding, candidate)
			return candidate, nil
		}
	}
	return "", invalidGeminiRequest()
}

func parseGeminiContents(raw json.RawMessage) ([]map[string]any, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 || len(values) > maxGeminiContents {
		return nil, invalidGeminiRequest()
	}
	state := newGeminiConversationState()
	messages := make([]map[string]any, 0, len(values))
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, invalidGeminiRequest()
		}
		if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{"role": {}, "parts": {}}); err != nil {
			return nil, err
		}
		role, present, err := optionalString(fields, "role")
		if err != nil {
			return nil, invalidGeminiRequest()
		}
		if !present {
			role = "user"
		}
		parts, found := fields["parts"]
		if !found || isJSONNull(parts) {
			return nil, invalidGeminiRequest()
		}
		switch role {
		case "model":
			if len(state.outstanding) != 0 {
				return nil, invalidGeminiRequest()
			}
			message, err := parseGeminiModelContent(parts, state)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message)
		case "user":
			converted, err := parseGeminiUserContent(parts, state)
			if err != nil {
				return nil, err
			}
			messages = append(messages, converted...)
		default:
			return nil, invalidGeminiRequest()
		}
	}
	if len(state.outstanding) != 0 || len(messages) == 0 {
		return nil, invalidGeminiRequest()
	}
	return messages, nil
}

func parseGeminiModelContent(raw json.RawMessage, state *geminiConversationState) (map[string]any, error) {
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 || len(parts) > maxGeminiParts {
		return nil, invalidGeminiRequest()
	}
	var text strings.Builder
	textSeen := false
	toolPhase := false
	calls := make([]functionToolCall, 0)
	for _, rawPart := range parts {
		part, err := parseGeminiPart(rawPart)
		if err != nil {
			return nil, err
		}
		if value, ok := part["text"].(string); ok {
			if toolPhase {
				return nil, unsupportedGeminiFeature()
			}
			textSeen = true
			text.WriteString(value)
			continue
		}
		rawCall, ok := part["functionCall"].(json.RawMessage)
		if !ok {
			return nil, unsupportedGeminiFeature()
		}
		toolPhase = true
		call, err := parseGeminiFunctionCall(rawCall, state)
		if err != nil {
			return nil, err
		}
		calls = append(calls, call)
	}
	if !textSeen && len(calls) == 0 {
		return nil, invalidGeminiRequest()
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
	return message, nil
}

func parseGeminiUserContent(raw json.RawMessage, state *geminiConversationState) ([]map[string]any, error) {
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 || len(parts) > maxGeminiParts {
		return nil, invalidGeminiRequest()
	}
	messages := make([]map[string]any, 0, len(parts)+1)
	var text strings.Builder
	textSeen := false
	for _, rawPart := range parts {
		part, err := parseGeminiPart(rawPart)
		if err != nil {
			return nil, err
		}
		if value, ok := part["text"].(string); ok {
			if len(state.outstanding) != 0 {
				return nil, invalidGeminiRequest()
			}
			textSeen = true
			text.WriteString(value)
			continue
		}
		rawResponse, ok := part["functionResponse"].(json.RawMessage)
		if !ok || textSeen {
			return nil, unsupportedGeminiFeature()
		}
		message, err := parseGeminiFunctionResponse(rawResponse, state)
		if err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	if len(state.outstanding) != 0 {
		return nil, invalidGeminiRequest()
	}
	if textSeen {
		messages = append(messages, map[string]any{"role": "user", "content": text.String()})
	}
	if len(messages) == 0 {
		return nil, invalidGeminiRequest()
	}
	return messages, nil
}

func parseGeminiPart(raw json.RawMessage) (map[string]any, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalidGeminiRequest()
	}
	allowed := map[string]struct{}{"text": {}, "functionCall": {}, "functionResponse": {}}
	if err := rejectUnsupportedGeminiFields(fields, allowed); err != nil {
		return nil, err
	}
	result := make(map[string]any)
	present := 0
	if value, found := fields["text"]; found && !isJSONNull(value) {
		var text string
		if json.Unmarshal(value, &text) != nil || containsUnsafeControl(text) {
			return nil, invalidGeminiRequest()
		}
		result["text"] = text
		present++
	}
	for _, name := range []string{"functionCall", "functionResponse"} {
		if value, found := fields[name]; found && !isJSONNull(value) {
			var object map[string]json.RawMessage
			if json.Unmarshal(value, &object) != nil || object == nil {
				return nil, invalidGeminiRequest()
			}
			result[name] = json.RawMessage(value)
			present++
		}
	}
	if present != 1 {
		return nil, invalidGeminiRequest()
	}
	return result, nil
}

func parseGeminiFunctionCall(raw json.RawMessage, state *geminiConversationState) (functionToolCall, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return functionToolCall{}, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{"id": {}, "name": {}, "args": {}}); err != nil {
		return functionToolCall{}, err
	}
	name, err := requiredString(fields, "name")
	if err != nil || !validFunctionName(name) {
		return functionToolCall{}, invalidGeminiRequest()
	}
	id, _, err := optionalString(fields, "id")
	if err != nil || (id != "" && !validPublicIdentifier(id)) {
		return functionToolCall{}, invalidGeminiRequest()
	}
	arguments := "{}"
	if args, found := fields["args"]; found && !isJSONNull(args) {
		arguments, err = compactGeminiJSONObject(args)
		if err != nil {
			return functionToolCall{}, err
		}
	}
	if err := state.register(id, name); err != nil {
		return functionToolCall{}, err
	}
	if id == "" {
		id = state.lastRegisteredID(name)
	}
	return functionToolCall{ID: id, Name: name, Arguments: arguments}, nil
}

func parseGeminiFunctionResponse(raw json.RawMessage, state *geminiConversationState) (map[string]any, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{"id": {}, "name": {}, "response": {}}); err != nil {
		return nil, err
	}
	name, err := requiredString(fields, "name")
	if err != nil || !validFunctionName(name) {
		return nil, invalidGeminiRequest()
	}
	id, _, err := optionalString(fields, "id")
	if err != nil {
		return nil, invalidGeminiRequest()
	}
	id, err = state.consume(id, name)
	if err != nil {
		return nil, err
	}
	responseRaw, found := fields["response"]
	if !found || isJSONNull(responseRaw) {
		return nil, invalidGeminiRequest()
	}
	content, err := compactGeminiJSONObject(responseRaw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"role": "tool", "tool_call_id": id, "content": content}, nil
}

func compactGeminiJSONObject(raw json.RawMessage) (string, error) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return "", invalidGeminiRequest()
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return "", invalidGeminiRequest()
	}
	return compact.String(), nil
}

func parseGeminiTools(raw json.RawMessage) ([]geminiToolDefinition, map[string]struct{}, error) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 || len(values) > maxGeminiTools {
		return nil, nil, invalidGeminiRequest()
	}
	definitions := make([]geminiToolDefinition, 0)
	names := make(map[string]struct{})
	for _, value := range values {
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil || fields == nil {
			return nil, nil, invalidGeminiRequest()
		}
		if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{"functionDeclarations": {}}); err != nil {
			return nil, nil, err
		}
		declarationsRaw, found := fields["functionDeclarations"]
		if !found || isJSONNull(declarationsRaw) {
			return nil, nil, unsupportedGeminiFeature()
		}
		var declarations []json.RawMessage
		if json.Unmarshal(declarationsRaw, &declarations) != nil || len(declarations) == 0 || len(definitions)+len(declarations) > maxGeminiTools {
			return nil, nil, invalidGeminiRequest()
		}
		for _, declaration := range declarations {
			definition, err := parseGeminiFunctionDeclaration(declaration)
			if err != nil {
				return nil, nil, err
			}
			if _, duplicate := names[definition.name]; duplicate {
				return nil, nil, invalidGeminiRequest()
			}
			names[definition.name] = struct{}{}
			definitions = append(definitions, definition)
		}
	}
	return definitions, names, nil
}

func parseGeminiFunctionDeclaration(raw json.RawMessage) (geminiToolDefinition, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return geminiToolDefinition{}, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{
		"name": {}, "description": {}, "parameters": {}, "parametersJsonSchema": {},
	}); err != nil {
		return geminiToolDefinition{}, err
	}
	name, err := requiredString(fields, "name")
	if err != nil || !validFunctionName(name) {
		return geminiToolDefinition{}, invalidGeminiRequest()
	}
	function := map[string]any{"name": name}
	if description, present, err := optionalString(fields, "description"); err != nil {
		return geminiToolDefinition{}, invalidGeminiRequest()
	} else if present {
		function["description"] = description
	}
	parameters, hasParameters := fields["parameters"]
	jsonSchema, hasJSONSchema := fields["parametersJsonSchema"]
	hasParameters = hasParameters && !isJSONNull(parameters)
	hasJSONSchema = hasJSONSchema && !isJSONNull(jsonSchema)
	if hasParameters && hasJSONSchema && !bytes.Equal(bytes.TrimSpace(parameters), bytes.TrimSpace(jsonSchema)) {
		return geminiToolDefinition{}, invalidGeminiRequest()
	}
	if hasJSONSchema {
		parameters = jsonSchema
		hasParameters = true
	}
	if hasParameters {
		normalized, err := normalizeGeminiParameterSchema(parameters, !hasJSONSchema)
		if err != nil {
			return geminiToolDefinition{}, invalidGeminiRequest()
		}
		function["parameters"] = normalized
	}
	return geminiToolDefinition{
		name: name,
		body: map[string]any{"type": "function", "function": function},
	}, nil
}

func normalizeGeminiParameterSchema(raw json.RawMessage, normalizeTypes bool) (json.RawMessage, error) {
	var schema any
	if json.Unmarshal(raw, &schema) != nil {
		return nil, invalidGeminiRequest()
	}
	if _, ok := schema.(map[string]any); !ok {
		return nil, invalidGeminiRequest()
	}
	if normalizeTypes {
		if err := normalizeGeminiSchemaTypes(schema); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(schema)
	if err != nil {
		return nil, invalidGeminiRequest()
	}
	return json.RawMessage(encoded), nil
}

func normalizeGeminiSchemaTypes(value any) error {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if err := normalizeGeminiSchemaTypes(item); err != nil {
				return err
			}
		}
	case map[string]any:
		for name, item := range typed {
			if name == "type" {
				if typeName, ok := item.(string); ok {
					switch strings.ToUpper(typeName) {
					case "STRING", "NUMBER", "INTEGER", "BOOLEAN", "ARRAY", "OBJECT", "NULL":
						typed[name] = strings.ToLower(typeName)
					default:
						return invalidGeminiRequest()
					}
				}
			}
			if err := normalizeGeminiSchemaTypes(typed[name]); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseGeminiToolConfig(raw json.RawMessage, toolNames map[string]struct{}) (any, map[string]struct{}, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, nil, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{"functionCallingConfig": {}}); err != nil {
		return nil, nil, err
	}
	configRaw, found := fields["functionCallingConfig"]
	if !found || isJSONNull(configRaw) {
		return nil, nil, invalidGeminiRequest()
	}
	var config map[string]json.RawMessage
	if json.Unmarshal(configRaw, &config) != nil || config == nil {
		return nil, nil, invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(config, map[string]struct{}{"mode": {}, "allowedFunctionNames": {}}); err != nil {
		return nil, nil, err
	}
	mode := "AUTO"
	if value, present, err := optionalString(config, "mode"); err != nil {
		return nil, nil, invalidGeminiRequest()
	} else if present {
		mode = strings.ToUpper(value)
	}
	allowed, err := parseGeminiAllowedFunctionNames(config["allowedFunctionNames"], toolNames)
	if err != nil {
		return nil, nil, err
	}
	switch mode {
	case "AUTO":
		if len(toolNames) == 0 {
			return nil, nil, nil
		}
		return "auto", allowed, nil
	case "ANY":
		if len(toolNames) == 0 {
			return nil, nil, invalidGeminiRequest()
		}
		if len(allowed) == 1 {
			for name := range allowed {
				return map[string]any{"type": "function", "function": map[string]string{"name": name}}, allowed, nil
			}
		}
		return "required", allowed, nil
	case "NONE":
		if len(allowed) != 0 {
			return nil, nil, invalidGeminiRequest()
		}
		if len(toolNames) == 0 {
			return nil, nil, nil
		}
		return "none", nil, nil
	case "VALIDATED":
		return nil, nil, unsupportedGeminiFeature()
	default:
		return nil, nil, invalidGeminiRequest()
	}
}

func parseGeminiAllowedFunctionNames(raw json.RawMessage, toolNames map[string]struct{}) (map[string]struct{}, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var values []string
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 || len(values) > maxGeminiTools {
		return nil, invalidGeminiRequest()
	}
	allowed := make(map[string]struct{}, len(values))
	for _, name := range values {
		if !validFunctionName(name) {
			return nil, invalidGeminiRequest()
		}
		if _, found := toolNames[name]; !found {
			return nil, invalidGeminiRequest()
		}
		if _, duplicate := allowed[name]; duplicate {
			return nil, invalidGeminiRequest()
		}
		allowed[name] = struct{}{}
	}
	return allowed, nil
}

func filterGeminiTools(tools []geminiToolDefinition, allowed map[string]struct{}) []geminiToolDefinition {
	if allowed == nil {
		return tools
	}
	filtered := make([]geminiToolDefinition, 0, len(allowed))
	for _, tool := range tools {
		if _, found := allowed[tool.name]; found {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

func parseGeminiGenerationConfig(raw json.RawMessage, options map[string]any) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return invalidGeminiRequest()
	}
	if err := rejectUnsupportedGeminiFields(fields, map[string]struct{}{
		"stopSequences": {}, "responseMimeType": {}, "responseSchema": {}, "responseJsonSchema": {},
		"candidateCount": {}, "maxOutputTokens": {}, "temperature": {}, "topP": {}, "topK": {},
		"seed": {}, "presencePenalty": {}, "frequencyPenalty": {},
	}); err != nil {
		return err
	}
	if rawStops, found := fields["stopSequences"]; found && !isJSONNull(rawStops) {
		stops, err := parseGeminiStops(rawStops)
		if err != nil {
			return err
		}
		options["stop"] = stops
	}
	for _, field := range []struct {
		source  string
		target  string
		minimum int
		maximum int
	}{
		{source: "candidateCount", target: "n", minimum: 1, maximum: maxChatChoices},
		{source: "maxOutputTokens", target: "max_tokens", minimum: 1, maximum: math.MaxInt32},
		{source: "topK", target: "top_k", minimum: 1, maximum: math.MaxInt32},
		{source: "seed", target: "seed", minimum: math.MinInt32, maximum: math.MaxInt32},
	} {
		if value, present, err := optionalInteger(fields, field.source, field.minimum, field.maximum); err != nil {
			return invalidGeminiRequest()
		} else if present {
			options[field.target] = value
		}
	}
	for _, field := range []struct {
		source  string
		target  string
		minimum float64
		maximum float64
	}{
		{source: "temperature", target: "temperature", minimum: 0, maximum: 2},
		{source: "topP", target: "top_p", minimum: 0, maximum: 1},
		{source: "presencePenalty", target: "presence_penalty", minimum: -2, maximum: 2},
		{source: "frequencyPenalty", target: "frequency_penalty", minimum: -2, maximum: 2},
	} {
		value, present, err := optionalGeminiFloat(fields, field.source, field.minimum, field.maximum)
		if err != nil {
			return err
		}
		if present {
			options[field.target] = value
		}
	}
	mimeType, present, err := optionalString(fields, "responseMimeType")
	if err != nil {
		return invalidGeminiRequest()
	}
	if present {
		switch mimeType {
		case "text/plain":
		case "application/json":
			options["response_format"] = map[string]string{"type": "json_object"}
		default:
			return unsupportedGeminiFeature()
		}
	}
	for _, name := range []string{"responseSchema", "responseJsonSchema"} {
		if value, found := fields[name]; found && !isJSONNull(value) {
			return unsupportedGeminiFeature()
		}
	}
	return nil
}

func optionalGeminiFloat(fields map[string]json.RawMessage, name string, minimum, maximum float64) (json.RawMessage, bool, error) {
	raw, found := fields[name]
	if !found || isJSONNull(raw) {
		return nil, false, nil
	}
	var value float64
	if json.Unmarshal(raw, &value) != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < minimum || value > maximum {
		return nil, false, invalidGeminiRequest()
	}
	return json.RawMessage(raw), true, nil
}

func parseGeminiStops(raw json.RawMessage) ([]string, error) {
	var stops []string
	if json.Unmarshal(raw, &stops) != nil || len(stops) == 0 || len(stops) > maxGeminiStops {
		return nil, invalidGeminiRequest()
	}
	seen := make(map[string]struct{}, len(stops))
	for _, stop := range stops {
		if stop == "" || len(stop) > maxGeminiStopBytes || containsUnsafeControl(stop) {
			return nil, invalidGeminiRequest()
		}
		if _, duplicate := seen[stop]; duplicate {
			return nil, invalidGeminiRequest()
		}
		seen[stop] = struct{}{}
	}
	return stops, nil
}

func geminiSafeProblem(err error) (safeError, bool) {
	if err == nil || errors.Is(err, context.Canceled) {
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
			problem.Message = "This Gemini feature is not supported by the gateway."
		} else {
			problem.Message = "Invalid Gemini request."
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

func writeGeminiError(response http.ResponseWriter, requestID string, err error) {
	problem, ok := geminiSafeProblem(err)
	if !ok {
		return
	}
	writeSafeError(response, requestID, ProtocolGemini, problem)
}

func geminiFinishReason(value *string) any {
	if value == nil {
		return nil
	}
	switch normalize.ParseFinishReason(*value) {
	case normalize.FinishStop, normalize.FinishToolCalls:
		return "STOP"
	case normalize.FinishLength:
		return "MAX_TOKENS"
	case normalize.FinishContentFilter:
		return "SAFETY"
	default:
		return "OTHER"
	}
}

func geminiUsageBody(usage *normalize.Usage) map[string]int64 {
	if usage == nil {
		return nil
	}
	return map[string]int64{
		"promptTokenCount":     usage.InputTokens,
		"candidatesTokenCount": usage.OutputTokens,
		"totalTokenCount":      usage.TotalTokens,
	}
}

func geminiFunctionCallPart(call functionToolCall) (map[string]any, error) {
	var args map[string]any
	if json.Unmarshal([]byte(call.Arguments), &args) != nil || args == nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	return map[string]any{"functionCall": map[string]any{
		"id": call.ID, "name": call.Name, "args": args,
	}}, nil
}

func geminiCandidateBody(choice chatCompletionChoice) (map[string]any, error) {
	parts := make([]map[string]any, 0, len(choice.ToolCalls)+1)
	if choice.Content != nil {
		parts = append(parts, map[string]any{"text": *choice.Content})
	}
	for _, call := range choice.ToolCalls {
		part, err := geminiFunctionCallPart(call)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	candidate := map[string]any{
		"index": choice.Index,
		"content": map[string]any{
			"role":  "model",
			"parts": parts,
		},
	}
	if finish := geminiFinishReason(choice.FinishReason); finish != nil {
		candidate["finishReason"] = finish
	}
	return candidate, nil
}

func geminiGenerateContentBody(result chatCompletionResult, model, requestID string) (map[string]any, error) {
	candidates := make([]map[string]any, 0, len(result.Choices))
	for _, choice := range result.Choices {
		candidate, err := geminiCandidateBody(choice)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	body := map[string]any{
		"candidates":   candidates,
		"modelVersion": model,
		"responseId":   "gemini-" + requestID,
	}
	if result.Usage != nil {
		body["usageMetadata"] = geminiUsageBody(result.Usage)
	}
	return body, nil
}

func startGeminiStream(response http.ResponseWriter, requestID string) (http.Flusher, error) {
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

func writeGeminiStreamData(response http.ResponseWriter, flusher http.Flusher, body any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if err := sse.Encode(response, sse.Event{Data: string(encoded)}); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeGeminiStreamError(response http.ResponseWriter, flusher http.Flusher, requestID string, err error) {
	problem, ok := geminiSafeProblem(err)
	if !ok {
		return
	}
	_ = writeGeminiStreamData(response, flusher, safeErrorBody(requestID, ProtocolGemini, problem))
}

type geminiStreamTranslator struct {
	response   http.ResponseWriter
	flusher    http.Flusher
	model      string
	requestID  string
	assemblers map[int]*normalize.ToolCallAssembler
	finished   map[int]bool
}

func newGeminiStreamTranslator(response http.ResponseWriter, flusher http.Flusher, model, requestID string) *geminiStreamTranslator {
	return &geminiStreamTranslator{
		response: response, flusher: flusher, model: model, requestID: requestID,
		assemblers: make(map[int]*normalize.ToolCallAssembler),
		finished:   make(map[int]bool),
	}
}

func (translator *geminiStreamTranslator) accept(chunk chatStreamChunk) error {
	candidates := make([]map[string]any, 0, len(chunk.Choices))
	for _, choice := range chunk.Choices {
		if translator.finished[choice.Index] {
			return normalize.InvalidUpstreamResponse()
		}
		parts := make([]map[string]any, 0, 1)
		if choice.ContentPresent && choice.Content != nil {
			parts = append(parts, map[string]any{"text": *choice.Content})
		}
		if len(choice.ToolCalls) > 0 {
			assembler := translator.assemblers[choice.Index]
			if assembler == nil {
				assembler = normalize.NewToolCallAssembler()
				translator.assemblers[choice.Index] = assembler
			}
			for _, call := range choice.ToolCalls {
				if err := assembler.Add(normalize.ToolCallDelta{
					Index: call.Index, ID: call.ID, Type: call.Type, Name: call.Name, Arguments: call.Arguments,
				}); err != nil {
					return normalize.InvalidUpstreamResponse()
				}
			}
		}
		candidate := map[string]any{"index": choice.Index}
		meaningful := len(parts) > 0
		if choice.Role != "" || choice.ContentPresent || len(parts) > 0 {
			candidate["content"] = map[string]any{"role": "model", "parts": parts}
		}
		if choice.FinishReason != nil {
			if *choice.FinishReason == "tool_calls" {
				assembler := translator.assemblers[choice.Index]
				if assembler == nil {
					return normalize.InvalidUpstreamResponse()
				}
				calls, err := assembler.Finalize()
				if err != nil {
					return normalize.InvalidUpstreamResponse()
				}
				if _, found := candidate["content"]; !found {
					candidate["content"] = map[string]any{"role": "model", "parts": parts}
				}
				content := candidate["content"].(map[string]any)
				for _, call := range calls {
					part, err := geminiFunctionCallPart(functionToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
					if err != nil {
						return err
					}
					parts = append(parts, part)
				}
				content["parts"] = parts
			} else if assembler := translator.assemblers[choice.Index]; assembler != nil && len(assembler.Snapshot()) > 0 {
				return normalize.InvalidUpstreamResponse()
			}
			candidate["finishReason"] = geminiFinishReason(choice.FinishReason)
			translator.finished[choice.Index] = true
			meaningful = true
		}
		if meaningful {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 && chunk.Usage == nil {
		return nil
	}
	body := map[string]any{
		"candidates":   candidates,
		"modelVersion": translator.model,
		"responseId":   "gemini-" + translator.requestID,
	}
	if chunk.Usage != nil {
		body["usageMetadata"] = geminiUsageBody(chunk.Usage)
	}
	return writeGeminiStreamData(translator.response, translator.flusher, body)
}

func (translator *geminiStreamTranslator) finish() error {
	for index, assembler := range translator.assemblers {
		if len(assembler.Snapshot()) > 0 && !translator.finished[index] {
			return normalize.InvalidUpstreamResponse()
		}
	}
	return nil
}

func handleGeminiGenerateContent(response http.ResponseWriter, request *http.Request, requestID string, body []byte, client cloudflareAIClient, stream bool) {
	prepared, err := parseGeminiRequest(request, body, stream)
	if err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	fullModel, err := client.ResolveModel(request.Context(), prepared.model)
	if err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	upstreamBody, err := prepared.chat.upstreamBody(fullModel)
	if err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	upstream, err := client.DoOpenAI(request.Context(), cloudflareai.EndpointChatCompletions, upstreamBody, prepared.stream)
	if err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	if err := validateUpstreamResponse(upstream); err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	if prepared.stream {
		streamGeminiGenerateContent(response, request, requestID, prepared.model, upstream)
		return
	}
	result, parseErr := parseChatCompletion(upstream.Body)
	closeErr := upstream.Body.Close()
	if parseErr != nil || closeErr != nil {
		writeGeminiError(response, requestID, normalize.InvalidUpstreamResponse())
		return
	}
	downstream, err := geminiGenerateContentBody(result, prepared.model, requestID)
	if err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	writeJSON(response, requestID, http.StatusOK, downstream)
}

func streamGeminiGenerateContent(response http.ResponseWriter, request *http.Request, requestID, model string, upstream *http.Response) {
	defer closeUpstreamResponse(upstream)
	flusher, err := startGeminiStream(response, requestID)
	if err != nil {
		writeGeminiError(response, requestID, err)
		return
	}
	translator := newGeminiStreamTranslator(response, flusher, model, requestID)
	err = decodeChatStream(upstream.Body, request.Context(), translator.accept)
	if err == nil {
		err = translator.finish()
	}
	if err != nil {
		if request.Context().Err() != nil {
			return
		}
		writeGeminiStreamError(response, flusher, requestID, err)
	}
}
