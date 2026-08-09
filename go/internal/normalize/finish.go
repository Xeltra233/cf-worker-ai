package normalize

import "strings"

type FinishReason string

const (
	FinishStop          FinishReason = "stop"
	FinishLength        FinishReason = "length"
	FinishToolCalls     FinishReason = "tool_calls"
	FinishContentFilter FinishReason = "content_filter"
	FinishOther         FinishReason = "other"
)

func ParseFinishReason(value string) FinishReason {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "stop", "end_turn", "stop_sequence":
		return FinishStop
	case "length", "max_tokens", "max_token", "max_output_tokens":
		return FinishLength
	case "tool_calls", "tool_call", "function_call", "tool_use":
		return FinishToolCalls
	case "content_filter", "safety", "recitation", "prohibited_content", "blocked":
		return FinishContentFilter
	default:
		return FinishOther
	}
}
