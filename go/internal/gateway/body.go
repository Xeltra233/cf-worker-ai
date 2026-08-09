// Request body size enforcement helpers.
package gateway

import (
	"errors"
	"io"
	"net/http"
)

const MaxRequestBodyBytes int64 = 1024 * 1024

var (
	ErrRequestBodyTooLarge = errors.New("request body is too large")
	ErrInvalidRequestBody  = errors.New("request body could not be read")
)

func ReadLimitedBody(request *http.Request, maximumBytes int64) ([]byte, error) {
	if maximumBytes < 0 {
		return nil, ErrInvalidRequestBody
	}
	if request.ContentLength > maximumBytes {
		return nil, ErrRequestBodyTooLarge
	}
	if request.Body == nil {
		return []byte{}, nil
	}

	limited := io.LimitReader(request.Body, maximumBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, ErrInvalidRequestBody
	}
	if int64(len(body)) > maximumBytes {
		return nil, ErrRequestBodyTooLarge
	}
	return body, nil
}
