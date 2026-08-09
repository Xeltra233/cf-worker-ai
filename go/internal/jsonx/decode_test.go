package jsonx

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDecodeAcceptsOneBoundedValue(t *testing.T) {
	var value map[string]any
	if err := Decode(strings.NewReader("{\"count\":9007199254740993}\r\n"), 64, &value); err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if got := value["count"].(json.Number).String(); got != "9007199254740993" {
		t.Fatalf("decoded number = %q", got)
	}
}

func TestDecodeRejectsInvalidOrMultipleValues(t *testing.T) {
	tests := []struct {
		input string
		want  error
	}{
		{input: "", want: ErrInvalidJSON},
		{input: "{", want: ErrInvalidJSON},
		{input: "{} trailing", want: ErrInvalidJSON},
		{input: "{} []", want: ErrMultipleJSONValues},
	}
	for _, test := range tests {
		var value any
		if err := Decode(strings.NewReader(test.input), 64, &value); !errors.Is(err, test.want) {
			t.Errorf("Decode(%q) error = %v, want %v", test.input, err, test.want)
		}
	}
}

func TestDecodeEnforcesLimitIncludingWhitespace(t *testing.T) {
	var value any
	if err := Decode(strings.NewReader("{} "), 2, &value); !errors.Is(err, ErrJSONTooLarge) {
		t.Fatalf("Decode() error = %v, want %v", err, ErrJSONTooLarge)
	}
}
