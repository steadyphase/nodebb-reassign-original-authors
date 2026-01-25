package nodebb

import (
	"io"
	"net/http"
)

func ioReadAllLimit(resp *http.Response, limit int64) ([]byte, error) {
	r := io.LimitReader(resp.Body, limit)
	return io.ReadAll(r)
}
