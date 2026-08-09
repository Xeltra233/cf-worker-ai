package normalize

import (
	"errors"
	"math"
)

var ErrInvalidUsage = errors.New("invalid token usage")

type Usage struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
}

type UsageFields struct {
	PromptTokens     *int64
	CompletionTokens *int64
	InputTokens      *int64
	OutputTokens     *int64
	TotalTokens      *int64
}

func (fields UsageFields) Normalize() (Usage, error) {
	input, err := chooseTokenCount(fields.InputTokens, fields.PromptTokens)
	if err != nil {
		return Usage{}, err
	}
	output, err := chooseTokenCount(fields.OutputTokens, fields.CompletionTokens)
	if err != nil || input > math.MaxInt64-output {
		return Usage{}, ErrInvalidUsage
	}
	total := input + output
	if fields.TotalTokens != nil {
		if *fields.TotalTokens < total {
			return Usage{}, ErrInvalidUsage
		}
		total = *fields.TotalTokens
	}
	return Usage{InputTokens: input, OutputTokens: output, TotalTokens: total}, nil
}

func (usage Usage) Add(other Usage) (Usage, error) {
	if !usage.valid() || !other.valid() ||
		usage.InputTokens > math.MaxInt64-other.InputTokens ||
		usage.OutputTokens > math.MaxInt64-other.OutputTokens ||
		usage.TotalTokens > math.MaxInt64-other.TotalTokens {
		return Usage{}, ErrInvalidUsage
	}
	return Usage{
		InputTokens:  usage.InputTokens + other.InputTokens,
		OutputTokens: usage.OutputTokens + other.OutputTokens,
		TotalTokens:  usage.TotalTokens + other.TotalTokens,
	}, nil
}

func chooseTokenCount(primary, alias *int64) (int64, error) {
	if primary != nil && *primary < 0 {
		return 0, ErrInvalidUsage
	}
	if alias != nil && *alias < 0 {
		return 0, ErrInvalidUsage
	}
	if primary != nil && alias != nil && *primary != *alias {
		return 0, ErrInvalidUsage
	}
	if primary != nil {
		return *primary, nil
	}
	if alias != nil {
		return *alias, nil
	}
	return 0, nil
}

func (usage Usage) valid() bool {
	if usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.InputTokens > math.MaxInt64-usage.OutputTokens {
		return false
	}
	return usage.TotalTokens >= usage.InputTokens+usage.OutputTokens
}
