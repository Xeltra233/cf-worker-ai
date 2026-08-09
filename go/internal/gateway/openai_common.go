package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/jsonx"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
	"github.com/xeltra233/cf-worker-ai/internal/sse"
)

const (
	maxUpstreamJSONBytes = 16 * 1024 * 1024
	maxPublicIdentifier  = 512
)

type cloudflareAIClient interface {
	FetchCatalog(context.Context) (cloudflareai.Catalog, error)
	ResolveModel(context.Context, string) (string, error)
	DoOpenAI(context.Context, cloudflareai.Endpoint, []byte, bool) (*http.Response, error)
}

type cloudflareClientFactory func(Config) (cloudflareAIClient, error)

type openAIRequestError struct {
	problem safeError
}

func (problem *openAIRequestError) Error() string {
	return problem.problem.Message
}

func invalidOpenAIRequest() error {
	return &openAIRequestError{problem: safeError{
		Status:  http.StatusBadRequest,
		Code:    "invalid_request",
		Message: "Invalid OpenAI request.",
	}}
}

func unsupportedOpenAIFeature() error {
	return &openAIRequestError{problem: safeError{
		Status:  http.StatusBadRequest,
		Code:    "unsupported_feature",
		Message: "This feature is not supported by the gateway.",
	}}
}

func writeOpenAIError(response http.ResponseWriter, requestID string, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, cloudflareai.ErrModelNotFound) {
		writeSafeError(response, requestID, ProtocolOpenAI, safeError{
			Status:  http.StatusNotFound,
			Code:    "model_not_found",
			Message: "Model was not found.",
		})
		return
	}
	if errors.Is(err, cloudflareai.ErrModelConflict) {
		writeSafeError(response, requestID, ProtocolOpenAI, safeError{
			Status:  http.StatusConflict,
			Code:    "model_name_conflict",
			Message: "Model short name is ambiguous.",
		})
		return
	}

	var requestProblem *openAIRequestError
	if errors.As(err, &requestProblem) {
		writeSafeError(response, requestID, ProtocolOpenAI, requestProblem.problem)
		return
	}
	var upstreamProblem *normalize.Problem
	if errors.As(err, &upstreamProblem) {
		if upstreamProblem.Kind == normalize.ErrorCancelled || upstreamProblem.HTTPStatus == 0 {
			return
		}
		writeSafeError(response, requestID, ProtocolOpenAI, safeError{
			Status:  upstreamProblem.HTTPStatus,
			Code:    upstreamProblem.Code,
			Message: upstreamProblem.Message,
		})
		return
	}
	writeSafeError(response, requestID, ProtocolOpenAI, safeErrors.Internal)
}

func validateUpstreamResponse(response *http.Response) error {
	if response == nil {
		return normalize.InvalidUpstreamResponse()
	}
	if response.Body == nil {
		response.Body = http.NoBody
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
	_ = response.Body.Close()
	return normalize.FromUpstreamStatus(response.StatusCode)
}

func decodeJSONObject(value []byte, maximumBytes int64) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := jsonx.Decode(bytes.NewReader(value), maximumBytes, &object); err != nil || object == nil {
		return nil, invalidOpenAIRequest()
	}
	return object, nil
}

func decodeUpstreamJSONObject(reader io.Reader) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := jsonx.Decode(reader, maxUpstreamJSONBytes, &object); err != nil || object == nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	return object, nil
}

func requiredString(object map[string]json.RawMessage, name string) (string, error) {
	raw, found := object[name]
	if !found || isJSONNull(raw) {
		return "", invalidOpenAIRequest()
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || strings.TrimSpace(value) != value || containsUnsafeControl(value) {
		return "", invalidOpenAIRequest()
	}
	return value, nil
}

func optionalString(object map[string]json.RawMessage, name string) (string, bool, error) {
	raw, found := object[name]
	if !found || isJSONNull(raw) {
		return "", false, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || containsUnsafeControl(value) {
		return "", false, invalidOpenAIRequest()
	}
	return value, true, nil
}

func optionalBool(object map[string]json.RawMessage, name string) (bool, bool, error) {
	raw, found := object[name]
	if !found || isJSONNull(raw) {
		return false, false, nil
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return false, false, invalidOpenAIRequest()
	}
	return value, true, nil
}

func optionalInteger(object map[string]json.RawMessage, name string, minimum, maximum int) (int, bool, error) {
	raw, found := object[name]
	if !found || isJSONNull(raw) {
		return 0, false, nil
	}
	var value int
	if json.Unmarshal(raw, &value) != nil || value < minimum || value > maximum {
		return 0, false, invalidOpenAIRequest()
	}
	return value, true, nil
}

func isJSONNull(value json.RawMessage) bool {
	return len(value) == 0 || strings.TrimSpace(string(value)) == "null"
}

func containsUnsafeControl(value string) bool {
	return strings.ContainsFunc(value, func(character rune) bool {
		return unicode.IsControl(character) && character != '\n' && character != '\r' && character != '\t'
	})
}

func validPublicIdentifier(value string) bool {
	return value != "" && len(value) <= maxPublicIdentifier && strings.TrimSpace(value) == value && !containsUnsafeControl(value) && !strings.Contains(value, "@cf/")
}

func decodeUsage(value json.RawMessage) (*normalize.Usage, error) {
	if isJSONNull(value) {
		return nil, nil
	}
	var fields struct {
		PromptTokens     *int64 `json:"prompt_tokens"`
		CompletionTokens *int64 `json:"completion_tokens"`
		InputTokens      *int64 `json:"input_tokens"`
		OutputTokens     *int64 `json:"output_tokens"`
		TotalTokens      *int64 `json:"total_tokens"`
	}
	if json.Unmarshal(value, &fields) != nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	usage, err := (normalize.UsageFields{
		PromptTokens:     fields.PromptTokens,
		CompletionTokens: fields.CompletionTokens,
		InputTokens:      fields.InputTokens,
		OutputTokens:     fields.OutputTokens,
		TotalTokens:      fields.TotalTokens,
	}).Normalize()
	if err != nil {
		return nil, normalize.InvalidUpstreamResponse()
	}
	return &usage, nil
}

func usageBody(usage *normalize.Usage) any {
	if usage == nil {
		return nil
	}
	return map[string]int64{
		"prompt_tokens":     usage.InputTokens,
		"completion_tokens": usage.OutputTokens,
		"total_tokens":      usage.TotalTokens,
	}
}

func normalizedFinishReason(value string) string {
	switch normalize.ParseFinishReason(value) {
	case normalize.FinishStop:
		return "stop"
	case normalize.FinishLength:
		return "length"
	case normalize.FinishToolCalls:
		return "tool_calls"
	case normalize.FinishContentFilter:
		return "content_filter"
	default:
		return value
	}
}

func decodeFinishReason(value json.RawMessage) (*string, error) {
	if isJSONNull(value) {
		return nil, nil
	}
	var finish string
	if json.Unmarshal(value, &finish) != nil || finish == "" || containsUnsafeControl(finish) {
		return nil, normalize.InvalidUpstreamResponse()
	}
	finish = normalizedFinishReason(finish)
	return &finish, nil
}

func startOpenAIStream(response http.ResponseWriter, requestID string) (http.Flusher, error) {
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

func writeOpenAIStreamData(response http.ResponseWriter, flusher http.Flusher, body any) error {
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

func writeOpenAIStreamDone(response http.ResponseWriter, flusher http.Flusher) error {
	if err := sse.Encode(response, sse.Event{Done: true}); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeOpenAIStreamError(response http.ResponseWriter, flusher http.Flusher, requestID string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	problem := safeError{Status: http.StatusBadGateway, Code: "invalid_upstream_response", Message: "Upstream returned an invalid response."}
	var upstreamProblem *normalize.Problem
	if errors.As(err, &upstreamProblem) && upstreamProblem.Kind != normalize.ErrorCancelled && upstreamProblem.HTTPStatus != 0 {
		problem = safeError{Status: upstreamProblem.HTTPStatus, Code: upstreamProblem.Code, Message: upstreamProblem.Message}
	}
	_ = writeOpenAIStreamData(response, flusher, safeErrorBody(requestID, ProtocolOpenAI, problem))
	_ = writeOpenAIStreamDone(response, flusher)
}

func closeUpstreamResponse(response *http.Response) {
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
}

func requestCreatedAt() int64 {
	return time.Now().Unix()
}
