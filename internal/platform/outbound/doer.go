package outbound

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
)

// Doer is the shape of *http.Client.Do that the JWKS fetcher of internal/platform/auth takes.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Doer adapts c to Doer. The request's context is the context of Send (so the transaction rule holds), its body is
// read into memory first, and the response body is already read and bounded: a body over the limit is a *Failure
// of kind TooLarge instead of a truncated document. The response carries the original request.
func (c *Client) Doer() Doer { return doer{c} }

type doer struct{ c *Client }

func (d doer) Do(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("outbound: a request has a URL")
	}
	method := Request{Method: req.Method}.method()
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		read, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			f := failure(Network, method, req.URL)
			f.Cause = CauseIO
			return nil, f
		}
		body = read
	}
	resp, err := d.c.Send(req.Context(), Request{URL: req.URL, Method: req.Method, Header: req.Header, Body: body})
	if err != nil {
		return nil, err
	}
	if resp.BodyState == BodyTooLarge {
		return nil, failure(TooLarge, method, req.URL)
	}
	return &http.Response{
		Status:        strconv.Itoa(resp.Status) + " " + http.StatusText(resp.Status),
		StatusCode:    resp.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        resp.Header,
		Body:          io.NopCloser(bytes.NewReader(resp.Body)),
		ContentLength: int64(len(resp.Body)),
		Request:       req,
	}, nil
}
