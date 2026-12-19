package cwmp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
)

// ConnectionRequestStatus is the outcome of a connection request.
type ConnectionRequestStatus string

const (
	// ConnectionRequestAccepted: the CPE answered 200 or 204. It will
	// open a session; it has not necessarily done so yet.
	ConnectionRequestAccepted ConnectionRequestStatus = "accepted"
	// ConnectionRequestRefused: the CPE answered, with anything else,
	// including a failed authentication.
	ConnectionRequestRefused ConnectionRequestStatus = "refused"
	// ConnectionRequestUnreachable: no connection could be made.
	ConnectionRequestUnreachable ConnectionRequestStatus = "unreachable"
	// ConnectionRequestTimeout: the CPE did not answer in time.
	ConnectionRequestTimeout ConnectionRequestStatus = "timeout"
)

// ConnectionRequestResult is what a connection request came to.
type ConnectionRequestResult struct {
	Status     ConnectionRequestStatus
	HTTPStatus int
	Duration   time.Duration
	Err        error
}

// ConnectionRequester asks a CPE to open a session now, with an HTTP GET
// to the ConnectionRequestURL it reported (TR-069 3.2.2), answering a
// Digest or Basic challenge with the credential the CPE was given.
//
// The URL comes from the CPE, so the request goes only to http and
// https URLs and follows no redirect: a CPE cannot point it anywhere a
// redirect would lead.
type ConnectionRequester struct {
	client *http.Client
}

// NewConnectionRequester returns a requester whose requests each take
// at most timeout. Zero is 10 seconds.
func NewConnectionRequester(timeout time.Duration) *ConnectionRequester {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &ConnectionRequester{client: &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// Request sends a connection request to rawURL.
func (c *ConnectionRequester) Request(ctx context.Context, rawURL, username, password string) ConnectionRequestResult {
	start := time.Now()
	result := c.request(ctx, rawURL, username, password)
	result.Duration = time.Since(start)
	return result
}

func (c *ConnectionRequester) request(ctx context.Context, rawURL, username, password string) ConnectionRequestResult {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ConnectionRequestResult{Status: ConnectionRequestRefused, Err: fmt.Errorf("cwmp: connection request URL %q is not an http or https URL", rawURL)}
	}

	resp, err := c.get(ctx, rawURL, "")
	if err != nil {
		return transportFailure(err)
	}
	if accepted(resp.StatusCode) {
		return ConnectionRequestResult{Status: ConnectionRequestAccepted, HTTPStatus: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: resp.StatusCode, Err: fmt.Errorf("cwmp: connection request answered %d", resp.StatusCode)}
	}

	authorization, err := answerChallenge(resp.Header.Values("WWW-Authenticate"), username, password, u.RequestURI())
	if err != nil {
		return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: resp.StatusCode, Err: err}
	}
	resp, err = c.get(ctx, rawURL, authorization)
	if err != nil {
		return transportFailure(err)
	}
	if accepted(resp.StatusCode) {
		return ConnectionRequestResult{Status: ConnectionRequestAccepted, HTTPStatus: resp.StatusCode}
	}
	return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: resp.StatusCode, Err: fmt.Errorf("cwmp: connection request answered %d after authenticating", resp.StatusCode)}
}

// get returns the response with its body drained and closed, so the
// connection can be reused.
func (c *ConnectionRequester) get(ctx context.Context, rawURL, authorization string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp, nil
}

// answerChallenge prefers Digest, which TR-069 requires a CPE to
// support, over Basic.
func answerChallenge(challenges []string, username, password, requestURI string) (string, error) {
	for _, ch := range challenges {
		if strings.HasPrefix(ch, "Digest ") {
			parsed, err := auth.ParseDigestChallenge(ch)
			if err != nil {
				return "", fmt.Errorf("cwmp: connection request challenge: %w", err)
			}
			return auth.ComputeDigestAuth(parsed, username, password, http.MethodGet, requestURI), nil
		}
	}
	for _, ch := range challenges {
		if strings.HasPrefix(ch, "Basic") {
			req := &http.Request{Header: http.Header{}}
			req.SetBasicAuth(username, password)
			return req.Header.Get("Authorization"), nil
		}
	}
	return "", errors.New("cwmp: connection request answered 401 without a Digest or Basic challenge")
}

func accepted(code int) bool { return code == http.StatusOK || code == http.StatusNoContent }

func transportFailure(err error) ConnectionRequestResult {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return ConnectionRequestResult{Status: ConnectionRequestTimeout, Err: err}
	}
	return ConnectionRequestResult{Status: ConnectionRequestUnreachable, Err: err}
}
