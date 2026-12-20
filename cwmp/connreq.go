package cwmp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
	"github.com/ispx-limited/muster/internal/egress"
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
	// ConnectionRequestThrottled: the CPE answered 503 because it took a
	// connection request moments ago, which TR-069 3.2.2 lets it limit.
	// It is reachable and has said when to ask again (RetryAfter).
	ConnectionRequestThrottled ConnectionRequestStatus = "throttled"
)

// ConnectionRequestResult is what a connection request came to.
type ConnectionRequestResult struct {
	Status     ConnectionRequestStatus
	HTTPStatus int
	Duration   time.Duration
	// RetryAfter is when a throttled CPE asked to be asked again, from
	// its Retry-After, between a second and a minute.
	RetryAfter time.Duration
	// Credential is the index of the credential the CPE accepted, or -1
	// when it asked for none or accepted none.
	Credential int
	Err        error
}

// ConnectionRequestCredential is one user name and password a CPE may
// expect on a connection request.
type ConnectionRequestCredential struct {
	Username string
	Password string
}

// ConnectionRequester asks a CPE to open a session now, with an HTTP GET
// to the ConnectionRequestURL it reported (TR-069 3.2.2), answering a
// Digest or Basic challenge with the credential the CPE was given.
//
// The URL comes from the CPE, so the request goes only to http and
// https URLs, never to a loopback, link-local or multicast address
// (checked against the address dialled), and follows no redirect.
type ConnectionRequester struct {
	client *http.Client

	// DigestOnly answers only a Digest challenge, read from the first
	// WWW-Authenticate header, as Herder does. By default every header is
	// read, Digest is preferred, and Basic is answered when it is all the
	// CPE offers.
	DigestOnly bool
}

// NewConnectionRequester returns a requester whose requests each take
// at most timeout (zero is 10 seconds). allow lists prefixes to reach
// despite the address rules, such as a lab's loopback.
func NewConnectionRequester(timeout time.Duration, allow ...string) (*ConnectionRequester, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	policy, err := egress.New(allow...)
	if err != nil {
		return nil, err
	}
	return &ConnectionRequester{client: policy.Client(timeout)}, nil
}

// Request sends a connection request to rawURL with one credential.
func (c *ConnectionRequester) Request(ctx context.Context, rawURL, username, password string) ConnectionRequestResult {
	return c.RequestWith(ctx, rawURL, []ConnectionRequestCredential{{Username: username, Password: password}})
}

// RequestWith sends a connection request to rawURL, answering the CPE's
// challenge with each credential in turn until one is accepted, as for
// a CPE whose credential is being rotated. Each retry answers the
// challenge the CPE sent with its last refusal.
func (c *ConnectionRequester) RequestWith(ctx context.Context, rawURL string, creds []ConnectionRequestCredential) ConnectionRequestResult {
	start := time.Now()
	result := c.request(ctx, rawURL, creds)
	result.Duration = time.Since(start)
	return result
}

func (c *ConnectionRequester) request(ctx context.Context, rawURL string, creds []ConnectionRequestCredential) ConnectionRequestResult {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ConnectionRequestResult{Status: ConnectionRequestRefused, Credential: -1, Err: fmt.Errorf("cwmp: connection request URL %q is not an http or https URL", rawURL)}
	}

	resp, err := c.get(ctx, rawURL, "")
	if err != nil {
		return transportFailure(err)
	}
	if accepted(resp.StatusCode) {
		return ConnectionRequestResult{Status: ConnectionRequestAccepted, HTTPStatus: resp.StatusCode, Credential: -1}
	}
	if resp.StatusCode == http.StatusServiceUnavailable {
		return throttled(resp)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: resp.StatusCode, Credential: -1, Err: fmt.Errorf("cwmp: connection request answered %d", resp.StatusCode)}
	}
	if len(creds) == 0 {
		creds = []ConnectionRequestCredential{{}}
	}

	challenges := resp.Header.Values("WWW-Authenticate")
	for i, cred := range creds {
		authorization, err := c.answerChallenge(challenges, cred, u.RequestURI())
		if err != nil {
			return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: http.StatusUnauthorized, Credential: -1, Err: err}
		}
		resp, err = c.get(ctx, rawURL, authorization)
		if err != nil {
			return transportFailure(err)
		}
		if accepted(resp.StatusCode) {
			return ConnectionRequestResult{Status: ConnectionRequestAccepted, HTTPStatus: resp.StatusCode, Credential: i}
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			return throttled(resp)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: resp.StatusCode, Credential: -1, Err: fmt.Errorf("cwmp: connection request answered %d after authenticating", resp.StatusCode)}
		}
		if next := resp.Header.Values("WWW-Authenticate"); len(next) > 0 {
			challenges = next
		}
	}
	return ConnectionRequestResult{Status: ConnectionRequestRefused, HTTPStatus: http.StatusUnauthorized, Credential: -1,
		Err: fmt.Errorf("cwmp: the CPE accepted none of the %d credentials", len(creds))}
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
// support, over Basic. With DigestOnly, only the first challenge is
// read and it must be Digest.
func (c *ConnectionRequester) answerChallenge(challenges []string, cred ConnectionRequestCredential, requestURI string) (string, error) {
	if c.DigestOnly && len(challenges) > 1 {
		challenges = challenges[:1]
	}
	for _, ch := range challenges {
		if strings.HasPrefix(ch, "Digest ") {
			parsed, err := auth.ParseDigestChallenge(ch)
			if err != nil {
				return "", fmt.Errorf("cwmp: connection request challenge: %w", err)
			}
			return auth.ComputeDigestAuth(parsed, cred.Username, cred.Password, http.MethodGet, requestURI), nil
		}
	}
	if !c.DigestOnly {
		for _, ch := range challenges {
			if strings.HasPrefix(ch, "Basic") {
				req := &http.Request{Header: http.Header{}}
				req.SetBasicAuth(cred.Username, cred.Password)
				return req.Header.Get("Authorization"), nil
			}
		}
	}
	return "", errors.New("cwmp: connection request answered 401 without a challenge this requester answers")
}

// throttled reads how long a 503 asks the caller to wait, from
// Retry-After as seconds or as an HTTP date, between a second and a
// minute; five seconds when it names none.
func throttled(resp *http.Response) ConnectionRequestResult {
	after := 5 * time.Second
	if v := strings.TrimSpace(resp.Header.Get("Retry-After")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			after = time.Duration(secs) * time.Second
		} else if at, err := http.ParseTime(v); err == nil {
			after = time.Until(at)
		}
	}
	after = min(max(after, time.Second), time.Minute)
	return ConnectionRequestResult{
		Status: ConnectionRequestThrottled, HTTPStatus: resp.StatusCode, RetryAfter: after, Credential: -1,
		Err: fmt.Errorf("cwmp: the CPE is limiting connection requests; ask again in %s", after),
	}
}

func accepted(code int) bool { return code == http.StatusOK || code == http.StatusNoContent }

func transportFailure(err error) ConnectionRequestResult {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return ConnectionRequestResult{Status: ConnectionRequestTimeout, Credential: -1, Err: err}
	}
	return ConnectionRequestResult{Status: ConnectionRequestUnreachable, Credential: -1, Err: err}
}
