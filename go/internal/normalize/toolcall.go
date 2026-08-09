package normalize

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var (
	ErrInvalidToolCallDelta = errors.New("invalid tool call delta")
	ErrIncompleteToolCall   = errors.New("incomplete tool call")
)

type ToolCallDelta struct {
	Index     int
	ID        string
	Type      string
	Name      string
	Arguments string
}

type ToolCall struct {
	Index     int
	ID        string
	Type      string
	Name      string
	Arguments string
}

type ToolCallAssembler struct {
	mutex sync.Mutex
	calls map[int]*ToolCall
}

func NewToolCallAssembler() *ToolCallAssembler {
	return &ToolCallAssembler{calls: make(map[int]*ToolCall)}
}

func (assembler *ToolCallAssembler) Add(delta ToolCallDelta) error {
	if assembler == nil || delta.Index < 0 || (delta.Type != "" && delta.Type != "function") {
		return ErrInvalidToolCallDelta
	}
	assembler.mutex.Lock()
	defer assembler.mutex.Unlock()

	call := assembler.calls[delta.Index]
	if call == nil {
		call = &ToolCall{Index: delta.Index}
		assembler.calls[delta.Index] = call
	}
	if conflict(call.ID, delta.ID) || conflict(call.Type, delta.Type) || conflict(call.Name, delta.Name) {
		return ErrInvalidToolCallDelta
	}
	if delta.ID != "" {
		call.ID = delta.ID
	}
	if delta.Type != "" {
		call.Type = delta.Type
	}
	if delta.Name != "" {
		call.Name = delta.Name
	}
	call.Arguments += delta.Arguments
	return nil
}

func (assembler *ToolCallAssembler) Snapshot() []ToolCall {
	if assembler == nil {
		return nil
	}
	assembler.mutex.Lock()
	defer assembler.mutex.Unlock()
	return copyCalls(assembler.calls)
}

func (assembler *ToolCallAssembler) Finalize() ([]ToolCall, error) {
	calls := assembler.Snapshot()
	for index := range calls {
		if calls[index].Type == "" {
			calls[index].Type = "function"
		}
		if calls[index].ID == "" || calls[index].Name == "" || !json.Valid([]byte(calls[index].Arguments)) {
			return nil, ErrIncompleteToolCall
		}
	}
	return calls, nil
}

func conflict(current, incoming string) bool {
	return current != "" && incoming != "" && current != incoming
}

func copyCalls(source map[int]*ToolCall) []ToolCall {
	indexes := make([]int, 0, len(source))
	for index := range source {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	result := make([]ToolCall, 0, len(indexes))
	for _, index := range indexes {
		result = append(result, *source[index])
	}
	return result
}
