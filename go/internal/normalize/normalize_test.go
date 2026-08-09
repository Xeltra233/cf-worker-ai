package normalize

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"
)

func int64Pointer(value int64) *int64 { return &value }

func TestUsageNormalizationAndAggregation(t *testing.T) {
	usage, err := (UsageFields{PromptTokens: int64Pointer(10), CompletionTokens: int64Pointer(4), TotalTokens: int64Pointer(14)}).Normalize()
	if err != nil || usage != (Usage{InputTokens: 10, OutputTokens: 4, TotalTokens: 14}) {
		t.Fatalf("Normalize() = %#v, %v", usage, err)
	}
	responsesUsage, err := (UsageFields{InputTokens: int64Pointer(2), OutputTokens: int64Pointer(3)}).Normalize()
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	combined, err := usage.Add(responsesUsage)
	if err != nil || combined.TotalTokens != 19 {
		t.Fatalf("Add() = %#v, %v", combined, err)
	}
	if _, err := (UsageFields{InputTokens: int64Pointer(-1)}).Normalize(); !errors.Is(err, ErrInvalidUsage) {
		t.Fatalf("negative usage error = %v", err)
	}
	if _, err := (Usage{InputTokens: math.MaxInt64, TotalTokens: math.MaxInt64}).Add(Usage{InputTokens: 1, TotalTokens: 1}); !errors.Is(err, ErrInvalidUsage) {
		t.Fatalf("overflow error = %v", err)
	}
}

func TestFinishReasonNormalization(t *testing.T) {
	tests := map[string]FinishReason{
		"STOP":       FinishStop,
		"max_tokens": FinishLength,
		"tool_use":   FinishToolCalls,
		"SAFETY":     FinishContentFilter,
		"unknown":    FinishOther,
	}
	for input, want := range tests {
		if got := ParseFinishReason(input); got != want {
			t.Errorf("ParseFinishReason(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestToolCallAssemblerHandlesInterleavedDeltas(t *testing.T) {
	assembler := NewToolCallAssembler()
	deltas := []ToolCallDelta{
		{Index: 1, ID: "call-2", Type: "function", Name: "second", Arguments: "{"},
		{Index: 0, ID: "call-1", Type: "function", Name: "first", Arguments: "{\"a\":"},
		{Index: 1, Arguments: "}"},
		{Index: 0, Arguments: "1}"},
	}
	for _, delta := range deltas {
		if err := assembler.Add(delta); err != nil {
			t.Fatalf("Add(%#v) error = %v", delta, err)
		}
	}
	calls, err := assembler.Finalize()
	if err != nil || len(calls) != 2 || calls[0].Arguments != "{\"a\":1}" || calls[1].Name != "second" {
		t.Fatalf("Finalize() = %#v, %v", calls, err)
	}
	if err := assembler.Add(ToolCallDelta{Index: 0, ID: "different"}); !errors.Is(err, ErrInvalidToolCallDelta) {
		t.Fatalf("conflicting delta error = %v", err)
	}
}

func TestSafeProblemClassificationDoesNotEchoDetails(t *testing.T) {
	secret := "secret-token @cf/vendor/full-model account-id"
	for _, problem := range []*Problem{
		FromUpstreamStatus(http.StatusUnauthorized),
		FromUpstreamStatus(http.StatusForbidden),
		FromUpstreamStatus(http.StatusTooManyRequests),
		FromUpstreamStatus(http.StatusInternalServerError),
		InvalidUpstreamResponse(),
		FromTransportError(context.Background(), context.Background(), errors.New(secret)),
	} {
		if strings.Contains(problem.Error(), secret) || strings.Contains(problem.Error(), "@cf/") {
			t.Fatalf("problem leaked details: %#v", problem)
		}
	}
	if got := FromUpstreamStatus(http.StatusForbidden); got.HTTPStatus != http.StatusForbidden || got.Kind != ErrorUpstreamAccess || got.Code != "upstream_access_denied" {
		t.Fatalf("forbidden mapping = %#v", got)
	}
}
