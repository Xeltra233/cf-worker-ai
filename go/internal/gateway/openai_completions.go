package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"

	"github.com/xeltra233/cf-worker-ai/internal/cloudflareai"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
)

const maxCompletionPrompts = 32

type preparedCompletionRequest struct {
	model        string
	prompts      []string
	stream       bool
	echo         bool
	n            int
	includeUsage bool
	options      map[string]any
}

func parseCompletionRequest(body []byte) (preparedCompletionRequest, error) {
	object, err := decodeJSONObject(body, MaxRequestBodyBytes)
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	model, err := requiredString(object, "model")
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	promptRaw, found := object["prompt"]
	if !found || isJSONNull(promptRaw) {
		return preparedCompletionRequest{}, invalidOpenAIRequest()
	}
	prompts, err := parseCompletionPrompts(promptRaw)
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	if len(prompts) == 0 || len(prompts) > maxCompletionPrompts {
		return preparedCompletionRequest{}, invalidOpenAIRequest()
	}
	stream, _, err := optionalBool(object, "stream")
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	echo, _, err := optionalBool(object, "echo")
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	n, present, err := optionalInteger(object, "n", 1, maxChatChoices)
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	if !present {
		n = 1
	}
	for _, name := range []string{"tools", "tool_choice", "parallel_tool_calls", "functions", "function_call", "response_format"} {
		if raw, found := object[name]; found && !isJSONNull(raw) {
			return preparedCompletionRequest{}, unsupportedOpenAIFeature()
		}
	}
	for _, name := range []string{"suffix", "logprobs"} {
		if raw, found := object[name]; found && !isJSONNull(raw) {
			return preparedCompletionRequest{}, unsupportedOpenAIFeature()
		}
	}
	if bestOf, present, err := optionalInteger(object, "best_of", 1, maxChatChoices); err != nil {
		return preparedCompletionRequest{}, err
	} else if present && bestOf != 1 {
		return preparedCompletionRequest{}, unsupportedOpenAIFeature()
	}

	chatFields := make(map[string]json.RawMessage)
	for _, name := range []string{
		"frequency_penalty", "presence_penalty", "temperature", "top_p", "max_tokens",
		"seed", "n", "user", "logit_bias", "stop", "stream_options",
	} {
		if raw, found := object[name]; found {
			chatFields[name] = raw
		}
	}
	options, err := parseChatOptions(chatFields, stream)
	if err != nil {
		return preparedCompletionRequest{}, err
	}
	includeUsage := false
	if streamOptions, ok := options["stream_options"].(map[string]any); ok {
		includeUsage, _ = streamOptions["include_usage"].(bool)
	}
	return preparedCompletionRequest{
		model: model, prompts: prompts, stream: stream, echo: echo, n: n,
		includeUsage: includeUsage, options: options,
	}, nil
}

func parseCompletionPrompts(raw json.RawMessage) ([]string, error) {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return []string{single}, nil
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return nil, invalidOpenAIRequest()
	}
	if len(values) == 0 {
		return nil, invalidOpenAIRequest()
	}
	prompts := make([]string, 0, len(values))
	for _, value := range values {
		var prompt string
		if json.Unmarshal(value, &prompt) == nil {
			prompts = append(prompts, prompt)
			continue
		}
		var tokenID json.Number
		if json.Unmarshal(value, &tokenID) == nil || (len(value) > 0 && value[0] == '[') {
			return nil, unsupportedOpenAIFeature()
		}
		return nil, invalidOpenAIRequest()
	}
	return prompts, nil
}

func (request preparedCompletionRequest) chatBody(fullModel, prompt string) ([]byte, error) {
	body := make(map[string]any, len(request.options)+3)
	body["model"] = fullModel
	body["messages"] = []map[string]string{{"role": "user", "content": prompt}}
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

func handleOpenAICompletions(response http.ResponseWriter, request *http.Request, requestID string, body []byte, client cloudflareAIClient) {
	prepared, err := parseCompletionRequest(body)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	fullModel, err := client.ResolveModel(request.Context(), prepared.model)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	bodies := make([][]byte, len(prepared.prompts))
	for index, prompt := range prepared.prompts {
		bodies[index], err = prepared.chatBody(fullModel, prompt)
		if err != nil {
			writeOpenAIError(response, requestID, err)
			return
		}
	}
	if prepared.stream {
		streamOpenAICompletions(response, request, requestID, prepared, bodies, client)
		return
	}
	completeOpenAICompletions(response, request, requestID, prepared, bodies, client)
}

func completeOpenAICompletions(response http.ResponseWriter, request *http.Request, requestID string, prepared preparedCompletionRequest, bodies [][]byte, client cloudflareAIClient) {
	operationContext, cancel := context.WithCancel(request.Context())
	defer cancel()
	results := make([]chatCompletionResult, len(bodies))
	failures := make([]error, len(bodies))
	var wait sync.WaitGroup
	for index := range bodies {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			upstream, err := client.DoOpenAI(operationContext, cloudflareai.EndpointChatCompletions, bodies[index], false)
			if err != nil {
				failures[index] = err
				cancel()
				return
			}
			if err = validateUpstreamResponse(upstream); err != nil {
				failures[index] = err
				cancel()
				return
			}
			result, parseErr := parseChatCompletion(upstream.Body)
			closeErr := upstream.Body.Close()
			if parseErr != nil || closeErr != nil {
				failures[index] = normalize.InvalidUpstreamResponse()
				cancel()
				return
			}
			results[index] = result
		}(index)
	}
	wait.Wait()
	if err := preferredCompletionError(failures); err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}

	choices := make([]map[string]any, 0, len(prepared.prompts)*prepared.n)
	totalUsage := normalize.Usage{}
	for promptIndex, result := range results {
		if result.Usage == nil {
			writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
			return
		}
		var err error
		totalUsage, err = totalUsage.Add(*result.Usage)
		if err != nil {
			writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
			return
		}
		seen := make(map[int]struct{}, len(result.Choices))
		for _, choice := range result.Choices {
			if choice.Index < 0 || choice.Index >= prepared.n || len(choice.ToolCalls) > 0 || choice.Content == nil {
				writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
				return
			}
			if _, duplicate := seen[choice.Index]; duplicate {
				writeOpenAIError(response, requestID, normalize.InvalidUpstreamResponse())
				return
			}
			seen[choice.Index] = struct{}{}
			text := *choice.Content
			if prepared.echo {
				text = prepared.prompts[promptIndex] + text
			}
			var finish any
			if choice.FinishReason != nil {
				finish = *choice.FinishReason
			}
			choices = append(choices, map[string]any{
				"text":          text,
				"index":         promptIndex*prepared.n + choice.Index,
				"logprobs":      nil,
				"finish_reason": finish,
			})
		}
	}
	sort.Slice(choices, func(left, right int) bool {
		return choices[left]["index"].(int) < choices[right]["index"].(int)
	})
	writeJSON(response, requestID, http.StatusOK, map[string]any{
		"id":      "cmpl-" + requestID,
		"object":  "text_completion",
		"created": requestCreatedAt(),
		"model":   prepared.model,
		"choices": choices,
		"usage":   usageBody(&totalUsage),
	})
}

func preferredCompletionError(failures []error) error {
	var cancelled error
	for _, err := range failures {
		if err == nil {
			continue
		}
		var problem *normalize.Problem
		if errors.As(err, &problem) && problem.Kind == normalize.ErrorCancelled {
			cancelled = err
			continue
		}
		return err
	}
	return cancelled
}

type completionStreamMessage struct {
	promptIndex int
	chunk       *chatStreamChunk
	err         error
	done        bool
}

func streamOpenAICompletions(response http.ResponseWriter, request *http.Request, requestID string, prepared preparedCompletionRequest, bodies [][]byte, client cloudflareAIClient) {
	operationContext, cancel := context.WithCancel(request.Context())
	defer cancel()
	upstreams, err := startCompletionStreams(operationContext, cancel, bodies, client)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	defer func() {
		for _, upstream := range upstreams {
			closeUpstreamResponse(upstream)
		}
	}()
	flusher, err := startOpenAIStream(response, requestID)
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}

	messages := make(chan completionStreamMessage, len(upstreams)*4)
	var readers sync.WaitGroup
	for promptIndex, upstream := range upstreams {
		readers.Add(1)
		go func(promptIndex int, upstream *http.Response) {
			defer readers.Done()
			err := decodeChatStream(upstream.Body, operationContext, func(chunk chatStreamChunk) error {
				select {
				case messages <- completionStreamMessage{promptIndex: promptIndex, chunk: &chunk}:
					return nil
				case <-operationContext.Done():
					return operationContext.Err()
				}
			})
			select {
			case messages <- completionStreamMessage{promptIndex: promptIndex, err: err, done: true}:
			case <-operationContext.Done():
			}
		}(promptIndex, upstream)
	}

	created := requestCreatedAt()
	active := len(upstreams)
	echoed := make(map[int]bool)
	usages := make([]*normalize.Usage, len(upstreams))
	for active > 0 {
		message := <-messages
		if message.done {
			active--
			if message.err != nil {
				cancel()
				for _, upstream := range upstreams {
					closeUpstreamResponse(upstream)
				}
				readers.Wait()
				if request.Context().Err() == nil {
					writeOpenAIStreamError(response, flusher, requestID, message.err)
				}
				return
			}
			continue
		}
		chunk := *message.chunk
		if chunk.Usage != nil {
			if usages[message.promptIndex] != nil {
				cancel()
				for _, upstream := range upstreams {
					closeUpstreamResponse(upstream)
				}
				readers.Wait()
				writeOpenAIStreamError(response, flusher, requestID, normalize.InvalidUpstreamResponse())
				return
			}
			usageCopy := *chunk.Usage
			usages[message.promptIndex] = &usageCopy
		}
		choices, convertErr := completionStreamChoices(prepared, message.promptIndex, chunk, echoed)
		if convertErr != nil {
			cancel()
			for _, upstream := range upstreams {
				closeUpstreamResponse(upstream)
			}
			readers.Wait()
			writeOpenAIStreamError(response, flusher, requestID, convertErr)
			return
		}
		if len(choices) == 0 {
			continue
		}
		if err := writeOpenAIStreamData(response, flusher, map[string]any{
			"id":      "cmpl-" + requestID,
			"object":  "text_completion",
			"created": created,
			"model":   prepared.model,
			"choices": choices,
		}); err != nil {
			cancel()
			for _, upstream := range upstreams {
				closeUpstreamResponse(upstream)
			}
			readers.Wait()
			return
		}
	}
	readers.Wait()
	if prepared.includeUsage {
		total := normalize.Usage{}
		for _, usage := range usages {
			if usage == nil {
				writeOpenAIStreamError(response, flusher, requestID, normalize.InvalidUpstreamResponse())
				return
			}
			var addErr error
			total, addErr = total.Add(*usage)
			if addErr != nil {
				writeOpenAIStreamError(response, flusher, requestID, normalize.InvalidUpstreamResponse())
				return
			}
		}
		if err := writeOpenAIStreamData(response, flusher, map[string]any{
			"id":      "cmpl-" + requestID,
			"object":  "text_completion",
			"created": created,
			"model":   prepared.model,
			"choices": []any{},
			"usage":   usageBody(&total),
		}); err != nil {
			return
		}
	}
	_ = writeOpenAIStreamDone(response, flusher)
}

func startCompletionStreams(operationContext context.Context, cancel context.CancelFunc, bodies [][]byte, client cloudflareAIClient) ([]*http.Response, error) {
	upstreams := make([]*http.Response, len(bodies))
	failures := make([]error, len(bodies))
	var wait sync.WaitGroup
	for index := range bodies {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			upstream, err := client.DoOpenAI(operationContext, cloudflareai.EndpointChatCompletions, bodies[index], true)
			if err == nil {
				err = validateUpstreamResponse(upstream)
			}
			if err != nil {
				failures[index] = err
				cancel()
				return
			}
			upstreams[index] = upstream
		}(index)
	}
	wait.Wait()
	if err := preferredCompletionError(failures); err != nil {
		for _, upstream := range upstreams {
			closeUpstreamResponse(upstream)
		}
		return nil, err
	}
	return upstreams, nil
}

func completionStreamChoices(prepared preparedCompletionRequest, promptIndex int, chunk chatStreamChunk, echoed map[int]bool) ([]map[string]any, error) {
	choices := make([]map[string]any, 0, len(chunk.Choices))
	for _, choice := range chunk.Choices {
		if choice.Index < 0 || choice.Index >= prepared.n || len(choice.ToolCalls) > 0 {
			return nil, normalize.InvalidUpstreamResponse()
		}
		text := ""
		if choice.Content != nil {
			text = *choice.Content
		}
		index := promptIndex*prepared.n + choice.Index
		if prepared.echo && !echoed[index] {
			text = prepared.prompts[promptIndex] + text
			echoed[index] = true
		}
		var finish any
		if choice.FinishReason != nil {
			finish = *choice.FinishReason
		}
		choices = append(choices, map[string]any{
			"text":          text,
			"index":         index,
			"logprobs":      nil,
			"finish_reason": finish,
		})
	}
	return choices, nil
}
