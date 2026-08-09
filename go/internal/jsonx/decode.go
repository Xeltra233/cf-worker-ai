// Package jsonx provides bounded JSON decoding helpers for gateway inputs and upstream responses.
package jsonx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

var (
	ErrInvalidJSON        = errors.New("invalid JSON value")
	ErrJSONTooLarge       = errors.New("JSON value is too large")
	ErrMultipleJSONValues = errors.New("multiple JSON values are not allowed")
)

// Decode reads at most maximumBytes and accepts exactly one JSON value followed by whitespace.
func Decode(reader io.Reader, maximumBytes int64, destination any) error {
	if reader == nil || destination == nil || maximumBytes < 0 {
		return ErrInvalidJSON
	}

	value, err := io.ReadAll(io.LimitReader(reader, maximumBytes+1))
	if err != nil {
		return ErrInvalidJSON
	}
	if int64(len(value)) > maximumBytes {
		return ErrJSONTooLarge
	}

	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	if err := decoder.Decode(destination); err != nil {
		return ErrInvalidJSON
	}

	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return ErrMultipleJSONValues
	} else if !errors.Is(err, io.EOF) {
		return ErrInvalidJSON
	}
	return nil
}
