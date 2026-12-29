package checkly

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Sentinel errors for the API failures callers commonly branch on. An
// *APIError matches them with errors.Is according to its status code (and,
// for ErrAccountNotAccessible, ErrValidation, ErrSlackIntegrationNotConnected,
// ErrUnresolvableSlackDestinations and ErrUnresolvableSlackHandles, its body),
// also when wrapped:
//
//	if errors.Is(err, checkly.ErrNotFound) { ... }
var (
	// ErrBadRequest matches any 400 response.
	ErrBadRequest = errors.New("bad request")
	// ErrValidation matches a 400 response whose body has a validation block,
	// which the API sends when a request fails schema validation, such as a
	// missing field or a value of the wrong type. [APIError].Details lists
	// the fields it names, if any. Such an error also matches ErrBadRequest.
	// Most other rule failures, such as a date range that ends before it
	// starts, have no block, so they match only ErrBadRequest and only their
	// Message says what is wrong.
	ErrValidation = errors.New("validation failed")
	// ErrNotFound matches a 404 response.
	ErrNotFound = errors.New("not found")
	// ErrUnauthorized matches a 401 response: the server rejected the API
	// key. A client without an API key fails with ErrMissingAPIKey instead,
	// before sending the request.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrForbidden matches any 403 response.
	ErrForbidden = errors.New("forbidden")
	// ErrAccountNotAccessible matches a 403 response with the error code
	// ERR_ACCOUNT_NOT_ACCESSIBLE: the API key has no access to the account
	// passed to WithAuth. Such an error also matches ErrForbidden.
	ErrAccountNotAccessible = errors.New("account not accessible")
	// ErrPlanLimit matches a 402 response: the action exceeds the account's
	// plan. [APIError].PlanLimits lists the plan rules that refused it, if
	// the API names them.
	ErrPlanLimit = errors.New("plan limit reached")
	// ErrConflict matches a 409 response, such as creating a resource that
	// already exists.
	ErrConflict = errors.New("conflict")
	// ErrRateLimited matches a 429 response that was still rate limited after
	// the client's retries.
	ErrRateLimited = errors.New("rate limited")
	// ErrSlackIntegrationNotConnected matches a 400 response with the error
	// code ERR_SLACK_INTEGRATION_NOT_CONNECTED, or
	// slack_integration_not_connected as the API sends it today: a Slack App
	// alert channel was created or updated on an account without a connected
	// Slack workspace. The error is a [*SlackIntegrationNotConnectedError].
	// Such an error also matches ErrBadRequest.
	ErrSlackIntegrationNotConnected = errors.New("slack integration not connected")
	// ErrUnresolvableSlackDestinations matches a 400 response with the error
	// code ERR_UNRESOLVABLE_SLACK_DESTINATIONS: a Slack App alert channel
	// names #channels or @handles that the connected Slack workspace cannot
	// resolve. The error is an [*UnresolvableSlackDestinationsError], which
	// lists them. Such an error also matches ErrBadRequest.
	ErrUnresolvableSlackDestinations = errors.New("unresolvable slack destinations")
	// ErrUnresolvableSlackHandles matches a 400 response with the code
	// unresolvable_handles, or ERR_UNRESOLVABLE_SLACK_HANDLE: a Slack App
	// alert channel names @handles that the connected Slack workspace has no
	// single member for. The error is an [*UnresolvableSlackHandlesError],
	// which lists them. Such an error also matches ErrBadRequest. Versions of
	// the API that report unresolvable #channels too answer with
	// [ErrUnresolvableSlackDestinations] instead, for handles and channels
	// alike, so handle both.
	ErrUnresolvableSlackHandles = errors.New("unresolvable slack handles")
)

// Sentinel errors for auth that cannot authenticate a request. They are not
// *APIError values and do not match ErrUnauthorized, which means the server
// rejected the key.
var (
	// ErrMissingAPIKey is matched by the error an authenticated method of a
	// client without auth returns, without sending the request, prefixed
	// with the request as in "GET /v1/checks/abc: no API key configured; set
	// one with WithAuth". It also matches the error NewClient returns for
	// WithAuth with an empty API key and for WithAuthFromEnv when
	// CHECKLY_API_KEY is not set.
	ErrMissingAPIKey = errors.New("no API key configured; set one with WithAuth")
	// ErrMissingAccountID is matched by the error NewClient returns for
	// WithAuth with an empty account ID and for WithAuthFromEnv when
	// CHECKLY_ACCOUNT_ID is not set.
	ErrMissingAccountID = errors.New("an API key needs an account ID")
	// ErrInvalidAPIKey is matched by the error NewClient returns when
	// WithAuth or WithAuthFromEnv gets an API key with a character that HTTP
	// headers do not allow, such as a trailing newline.
	ErrInvalidAPIKey = errors.New("the API key contains a character that HTTP headers do not allow")
	// ErrInvalidAccountID is matched by the error NewClient returns when
	// WithAuth or WithAuthFromEnv gets an account ID that is not a UUID, such
	// as an API key passed in its place.
	ErrInvalidAccountID = errors.New("the account ID is not a UUID")
)

// ErrCheckTypeMismatch is matched by the error a check or monitor getter, such
// as GetAPICheck or GetURLMonitor, returns when the ID belongs to a check of
// another type, prefixed with the request and naming both types as in
// "GET /v1/checks/abc: check is of type \"BROWSER\", not \"API\"". It is not
// an *APIError: the API answered successfully.
var ErrCheckTypeMismatch = errors.New("check type mismatch")

// ErrUnsupportedCheckType is matched by the [*UnsupportedCheckTypeError] that
// GetCheck returns for a check of a type the SDK has no resource type for.
var ErrUnsupportedCheckType = errors.New("unsupported check type")

// UnsupportedCheckTypeError is returned by GetCheck for a check of a type the
// SDK has no resource type for, such as [CheckTypeAgentic]. It matches
// [ErrUnsupportedCheckType]. It is not an *APIError: the API answered
// successfully.
type UnsupportedCheckTypeError struct {
	// ID is the check's UUID.
	ID string
	// Type is the check type the API returned.
	Type CheckType
}

func (e *UnsupportedCheckTypeError) Error() string {
	return fmt.Sprintf("GET %s: check is of unsupported type %q", errorPath("/v1/checks/"+e.ID), e.Type)
}

// Unwrap returns [ErrUnsupportedCheckType].
func (e *UnsupportedCheckTypeError) Unwrap() error { return ErrUnsupportedCheckType }

// IsNotFound reports whether err is, or wraps, an API error for a 404
// response. It is equivalent to errors.Is(err, ErrNotFound).
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// Error codes of the backend that the SDK classifies.
const (
	// errorCodeAccountNotAccessible is the code for a request whose API key
	// has no access to the selected account.
	errorCodeAccountNotAccessible = "ERR_ACCOUNT_NOT_ACCESSIBLE"
	// errorCodeSlackIntegrationNotConnected is the code for a Slack App
	// alert channel write on an account without a connected Slack
	// workspace.
	errorCodeSlackIntegrationNotConnected = "ERR_SLACK_INTEGRATION_NOT_CONNECTED"
	// errorCodeUnresolvableSlackDestinations is the code for a Slack App
	// alert channel write whose #channels or @handles the Slack workspace
	// cannot resolve.
	errorCodeUnresolvableSlackDestinations = "ERR_UNRESOLVABLE_SLACK_DESTINATIONS"
	// errorCodeUnresolvableSlackHandle is an errorCode name for @handles the
	// Slack workspace cannot resolve. The API has not sent it: it went from
	// unresolvable_handles to errorCodeUnresolvableSlackDestinations. It is
	// still recognised, as earlier versions of the SDK did.
	errorCodeUnresolvableSlackHandle = "ERR_UNRESOLVABLE_SLACK_HANDLE"
)

// Versions of the API before ERR_UNRESOLVABLE_SLACK_DESTINATIONS send the
// Slack App alert channel codes in lower snake case in the code field instead
// of errorCode. These are those names for the codes above; both are
// recognised.
const (
	snakeErrorCodeSlackIntegrationNotConnected = "slack_integration_not_connected"
	snakeErrorCodeUnresolvableSlackHandle      = "unresolvable_handles"
)

// isSlackIntegrationNotConnected reports whether code is either name of the
// code for an account without a connected Slack workspace.
func isSlackIntegrationNotConnected(code string) bool {
	return code == errorCodeSlackIntegrationNotConnected || code == snakeErrorCodeSlackIntegrationNotConnected
}

// isUnresolvableSlackHandle reports whether code is either name of the code
// for @handles the Slack workspace cannot resolve.
func isUnresolvableSlackHandle(code string) bool {
	return code == errorCodeUnresolvableSlackHandle || code == snakeErrorCodeUnresolvableSlackHandle
}

// slackIntegrationNotConnectedHint says how to resolve a Slack App alert
// channel write on an account without a connected Slack workspace.
const slackIntegrationNotConnectedHint = "Connect a Slack workspace in the Checkly web app under Account settings > Integrations, then try again."

// SlackIntegrationNotConnectedError is returned for a Slack App alert channel
// write on an account without a connected Slack workspace. It matches
// [ErrSlackIntegrationNotConnected] and [ErrBadRequest], and errors.As finds
// the embedded *APIError too. Unlike the *APIError, its text leaves out the
// request and the response, as the failure is a setting of the account and
// the text says how to fix it.
type SlackIntegrationNotConnectedError struct {
	*APIError
}

func (e *SlackIntegrationNotConnectedError) Error() string {
	return "no Slack workspace is connected to the Checkly account. " + slackIntegrationNotConnectedHint
}

// Unwrap returns the embedded *APIError.
func (e *SlackIntegrationNotConnectedError) Unwrap() error { return e.APIError }

// UnresolvableSlackHandlesError is returned for a Slack App alert channel
// write that names @handles the connected Slack workspace could not resolve.
// It matches [ErrUnresolvableSlackHandles] and [ErrBadRequest], and
// errors.As finds the embedded *APIError too, so code that only handles
// *APIError keeps working. Its text names the handles and why each failed,
// and leaves out the request and the response.
type UnresolvableSlackHandlesError struct {
	*APIError
	// Handles are the unresolved handles, from the details field of the
	// response. It is nil when the details have another shape.
	Handles []UnresolvedSlackHandle
}

func (e *UnresolvableSlackHandlesError) Error() string {
	if len(e.Handles) == 0 {
		return "the connected Slack workspace cannot resolve some of the Slack handles. " + unresolvableSlackHandleHint
	}
	handles := make([]string, len(e.Handles))
	for i, h := range e.Handles {
		handles[i] = fmt.Sprintf("%s (%s)", h.Handle, slackDestinationReason(h.Reason))
	}
	return fmt.Sprintf("the connected Slack workspace cannot resolve the Slack handles %s. %s", strings.Join(handles, ", "), unresolvableSlackHandleHint)
}

// unresolvableSlackHandleHint says how to resolve a Slack App alert channel
// write with handles the Slack workspace cannot resolve.
const unresolvableSlackHandleHint = "Use the Slack handles of members of the connected Slack workspace."

// slackDestinationReason describes a reason of an [UnresolvedSlackDestination]
// or an [UnresolvedSlackHandle] in words, or returns an unknown reason as it
// is.
func slackDestinationReason(reason string) string {
	switch reason {
	case "channel_not_found":
		return "not in the workspace; it may be archived, or private without the Checkly app invited"
	case "handle_not_found":
		return "no member has it"
	case "handle_ambiguous":
		return "several members have it"
	case "handle_reserved":
		return "reserved by Slack"
	}
	return reason
}

// Unwrap returns the embedded *APIError.
func (e *UnresolvableSlackHandlesError) Unwrap() error { return e.APIError }

// UnresolvedSlackHandle is a Slack @handle of a Slack App alert channel that
// the connected Slack workspace could not resolve to a single member, in
// [UnresolvableSlackHandlesError].Handles.
type UnresolvedSlackHandle struct {
	// Handle is the handle as the alert channel names it, such as "@alice".
	Handle string `json:"handle"`
	// Reason is the API's reason: "handle_not_found" when no member has the
	// handle, "handle_ambiguous" when several do, and "handle_reserved" for
	// @everyone, @here and @channel.
	Reason string `json:"reason"`
}

// UnresolvableSlackDestinationsError is returned for a Slack App alert
// channel write that names #channels or @handles the connected Slack
// workspace could not resolve. It matches [ErrUnresolvableSlackDestinations]
// and [ErrBadRequest], and errors.As finds the embedded *APIError too. Its
// text names the channels and handles and why each failed, and leaves out the
// request and the response.
type UnresolvableSlackDestinationsError struct {
	*APIError
	// Destinations are the unresolved channels and handles, from the details
	// field of the response. It is nil when the details have another shape.
	Destinations []UnresolvedSlackDestination
}

func (e *UnresolvableSlackDestinationsError) Error() string {
	if len(e.Destinations) == 0 {
		return "the connected Slack workspace cannot resolve some of the Slack channels and handles. " + unresolvableSlackDestinationHint
	}
	entries := make([]string, len(e.Destinations))
	for i, d := range e.Destinations {
		entries[i] = fmt.Sprintf("%s (%s)", d.Entry, slackDestinationReason(d.Reason))
	}
	return fmt.Sprintf("the connected Slack workspace cannot resolve the Slack channels and handles %s. %s", strings.Join(entries, ", "), unresolvableSlackDestinationHint)
}

// Unwrap returns the embedded *APIError.
func (e *UnresolvableSlackDestinationsError) Unwrap() error { return e.APIError }

// unresolvableSlackDestinationHint says how to resolve a Slack App alert
// channel write with channels or handles the Slack workspace cannot resolve.
const unresolvableSlackDestinationHint = "Use channels and the handles of members of the connected Slack workspace, and invite the Checkly app to private channels."

// UnresolvedSlackDestination is a #channel or @handle of a Slack App alert
// channel that the connected Slack workspace could not resolve, in
// [UnresolvableSlackDestinationsError].Destinations.
type UnresolvedSlackDestination struct {
	// Entry is the channel or handle as the alert channel names it, such as
	// "#alerts" or "@alice".
	Entry string `json:"entry"`
	// Reason is the API's reason: "channel_not_found" for a channel the
	// workspace does not list, which may be archived, or private without the
	// Checkly app invited; "handle_not_found" when no member has the handle,
	// "handle_ambiguous" when several do, and "handle_reserved" for
	// @everyone, @here and @channel.
	Reason string `json:"reason"`
}

// maxMessageExcerpt is the number of bytes of an error message kept in
// APIError.Message: the message field of a JSON error body, or a body that is
// not JSON, typically an HTML page from a proxy. Real messages are rarely
// longer, and the cap limits how much of an echoed request the error shows.
const maxMessageExcerpt = 500

// APIError is returned when the API answers with a status the method does not
// accept, wrapped in a [SlackIntegrationNotConnectedError], an
// [UnresolvableSlackDestinationsError] or an [UnresolvableSlackHandlesError]
// for those Slack App alert channel errors.
// Use errors.As to inspect it, or errors.Is with the sentinel errors above to
// classify it.
//
// The error text has the form
//
//	METHOD /v1/path: 404 Not Found[ [ERROR_CODE]][: message][ (keys: ...)]
//
// and may end with a sentence suggesting what to check. It never contains the
// API key, request headers, the request body or, for an unexpected success
// status, the response body. Message is the backend's own error text, which
// for a validation error can quote a submitted value.
type APIError struct {
	// Method is the HTTP method of the request, such as "GET".
	Method string
	// Path is the request path without the query string, such as
	// "/v1/checks/abc".
	Path string
	// StatusCode is the HTTP status of the response.
	StatusCode int
	// Code is the machine-readable error code from the response body, such
	// as "ERR_ACCOUNT_NOT_ACCESSIBLE", if any. It is the body's errorCode
	// field, or its code field when errorCode is absent, as some endpoints,
	// such as the Slack App alert channel writes, send it there.
	Code string
	// Message is the error message from the response body, or the body
	// itself if it is not JSON, with whitespace collapsed and truncated to
	// 500 bytes.
	Message string
	// Details lists the request fields a validation error refers to, from
	// the validation.keys field of the response body. It is non-nil, though
	// possibly empty, when the body has a validation block, and that is
	// what [ErrValidation] matches.
	Details []string
	// PlanLimits lists the plan rules that refused the request, from the
	// validationErrors field of a 402 response, which the API sends when a
	// setting such as the frequency or a location is not part of the
	// account's plan. It is empty when the account reached a quantity limit,
	// such as its number of uptime monitors, and for versions of the API
	// that don't name the rule.
	PlanLimits []PlanLimit
	// RetryAfter is how long the server asked the client to wait before
	// retrying a rate-limited (429) request, if it said so in a Retry-After
	// or X-RateLimit-Reset header. It is the server's value, not capped like
	// the client's own waits between retries.
	RetryAfter time.Duration

	// reason is the status reason phrase from the response body, used in
	// place of http.StatusText when set.
	reason string
	// want lists the statuses the method accepts. It is only used to
	// describe an unexpected success status.
	want []int
	// retries is how many times the request was re-sent, after a 429 or a
	// failure that got no response.
	retries int
	// hint is a sentence suggesting what to check.
	hint string
}

// Rules of the account's plan that the API names in [PlanLimit].Rule. The API
// may name others.
const (
	// PlanRuleUptimeCheckFrequency, PlanRuleAPICheckFrequency and
	// PlanRuleBrowserCheckFrequency refuse a frequency that the plan does not
	// include.
	PlanRuleUptimeCheckFrequency  = "uptime-check-frequency"
	PlanRuleAPICheckFrequency     = "api-check-frequency"
	PlanRuleBrowserCheckFrequency = "browser-check-frequency"
	// PlanRuleUptimeRetryStrategy refuses the retry strategy of a monitor.
	PlanRuleUptimeRetryStrategy = "uptime-retry-strategy"
	// PlanRuleUptimeSchedulingStrategy refuses running a monitor in all its
	// locations in parallel.
	PlanRuleUptimeSchedulingStrategy = "uptime-scheduling-strategy"
	// PlanRuleRunLocation refuses the public locations of a check, or how
	// many there are.
	PlanRuleRunLocation = "run-location"
)

// PlanLimit is a rule of the account's plan that refused a request.
type PlanLimit struct {
	// Rule names the rule, such as [PlanRuleRunLocation].
	Rule string `json:"rule"`
	// Reason says why the rule refused the request.
	Reason string `json:"reason"`
	// DeniedLocations are the requested locations that the plan does not
	// include. Only set for [PlanRuleRunLocation], and empty when there are
	// more locations than MaxLocations.
	DeniedLocations []string `json:"deniedLocations"`
	// AllowedLocations are the locations that the plan includes. Only set
	// for [PlanRuleRunLocation].
	AllowedLocations []string `json:"allowedLocations"`
	// MaxLocations is how many locations a check can run from on the plan.
	// Only set for [PlanRuleRunLocation].
	MaxLocations int `json:"maxLocations"`
}

// Error implements the error interface.
func (e *APIError) Error() string {
	var b strings.Builder
	if prefix := strings.TrimSpace(e.Method + " " + e.Path); prefix != "" {
		b.WriteString(prefix)
		b.WriteString(": ")
	}
	if e.StatusCode >= 200 && e.StatusCode < 300 {
		fmt.Fprintf(&b, "unexpected %s response", statusLine(e.StatusCode, ""))
		for i, status := range e.want {
			if i == 0 {
				b.WriteString(", want ")
			} else {
				b.WriteString(" or ")
			}
			b.WriteString(statusLine(status, ""))
		}
		return b.String()
	}
	b.WriteString(statusLine(e.StatusCode, e.reason))
	if e.Code != "" {
		fmt.Fprintf(&b, " [%s]", e.Code)
	}
	// Some endpoints send the error code as the message too; it is shown
	// once, as the code.
	if e.Message != "" && !strings.EqualFold(e.Message, e.reasonPhrase()) && e.Message != e.Code {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if len(e.Details) > 0 {
		fmt.Fprintf(&b, " (keys: %s)", strings.Join(e.Details, ", "))
	}
	// The retry count explains, for example, a 404 from a re-sent DELETE
	// whose first attempt succeeded but lost its response.
	var parts []string
	if e.retries > 0 {
		parts = append(parts, fmt.Sprintf("retried %d %s", e.retries, plural(e.retries, "time", "times")))
	}
	if e.StatusCode == http.StatusTooManyRequests && e.RetryAfter > 0 {
		parts = append(parts, fmt.Sprintf("retry after %v", ceilSeconds(e.RetryAfter)))
	}
	if len(parts) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(parts, "; "))
	}
	if e.hint != "" {
		// The hint is a sentence of its own. The message usually is one
		// too, so only add a full stop when it lacks one.
		if s := b.String(); !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "!") && !strings.HasSuffix(s, "?") {
			b.WriteString(".")
		}
		b.WriteString(" ")
		b.WriteString(e.hint)
	}
	return b.String()
}

// Is reports whether e matches one of the sentinel errors of this package.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrBadRequest:
		return e.StatusCode == http.StatusBadRequest
	case ErrValidation:
		return e.StatusCode == http.StatusBadRequest && e.Details != nil
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized
	case ErrForbidden:
		return e.StatusCode == http.StatusForbidden
	case ErrAccountNotAccessible:
		return e.StatusCode == http.StatusForbidden && e.Code == errorCodeAccountNotAccessible
	case ErrPlanLimit:
		return e.StatusCode == http.StatusPaymentRequired
	case ErrConflict:
		return e.StatusCode == http.StatusConflict
	case ErrRateLimited:
		return e.StatusCode == http.StatusTooManyRequests
	case ErrSlackIntegrationNotConnected:
		return e.StatusCode == http.StatusBadRequest && isSlackIntegrationNotConnected(e.Code)
	case ErrUnresolvableSlackDestinations:
		return e.StatusCode == http.StatusBadRequest && e.Code == errorCodeUnresolvableSlackDestinations
	case ErrUnresolvableSlackHandles:
		return e.StatusCode == http.StatusBadRequest && isUnresolvableSlackHandle(e.Code)
	}
	return false
}

// reasonPhrase returns the reason phrase of the response status.
func (e *APIError) reasonPhrase() string {
	if e.reason != "" {
		return e.reason
	}
	return http.StatusText(e.StatusCode)
}

// statusLine renders a status as "404 Not Found", using reason if set.
func statusLine(status int, reason string) string {
	if reason == "" {
		reason = http.StatusText(status)
	}
	return strings.TrimSpace(strconv.Itoa(status) + " " + reason)
}

// ceilSeconds rounds a positive d up to whole seconds, so that a short wait is
// never shown as "0s". A d too close to the maximum Duration to round up, as
// for a hint dated centuries ahead, is returned unchanged.
func ceilSeconds(d time.Duration) time.Duration {
	secs := d / time.Second
	if d%time.Second != 0 {
		secs++
	}
	if secs > math.MaxInt64/time.Second {
		return d
	}
	return secs * time.Second
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// errorBody is the error response body of the API: a Boom error payload,
// optionally with an error code and, for validation errors, the offending
// keys. Code, Details and ValidationErrors are raw because their shape is not the same on
// every endpoint: they are decoded only where the SDK knows it, so that an
// unexpected shape does not make the whole body undecodable.
type errorBody struct {
	Error      string          `json:"error"`
	Message    string          `json:"message"`
	ErrorCode  string          `json:"errorCode"`
	Code       json.RawMessage `json:"code"`
	Details    json.RawMessage `json:"details"`
	Validation *struct {
		Keys []string `json:"keys"`
	} `json:"validation"`
	ValidationErrors json.RawMessage `json:"validationErrors"`
}

// newAPIError describes res, a response whose status the method does not
// accept. want lists the accepted statuses and accountID is the account the
// client selected, if any; both only feed the error text. The error is an
// *APIError, or a *SlackIntegrationNotConnectedError,
// *UnresolvableSlackDestinationsError or *UnresolvableSlackHandlesError
// wrapping one.
func newAPIError(res rawResponse, want []int, accountID string) error {
	status, header, body := res.status, res.header, res.body
	e := &APIError{
		Method:     res.method,
		Path:       res.path,
		StatusCode: status,
		want:       want,
		retries:    res.retries,
	}
	if status >= 200 && status < 300 {
		// A success body is a resource, not an error message, and may
		// hold secrets.
		return e
	}

	var parsed errorBody
	if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
		if err := json.Unmarshal(body, &parsed); err == nil {
			e.reason = parsed.Error
			e.Code = parsed.ErrorCode
			if e.Code == "" {
				// A code that is not a string is left out.
				_ = json.Unmarshal(parsed.Code, &e.Code)
			}
			e.Message = excerpt(parsed.Message)
			if parsed.Validation != nil {
				e.Details = emptyIfNil(parsed.Validation.Keys)
			}
			if status == http.StatusPaymentRequired {
				// Plan limits of another shape are left out entirely.
				var limits []PlanLimit
				if json.Unmarshal(parsed.ValidationErrors, &limits) == nil {
					e.PlanLimits = limits
				}
			}
		} else {
			e.Message = excerpt(trimmed)
		}
	}

	switch status {
	case http.StatusBadRequest:
		switch {
		case isSlackIntegrationNotConnected(e.Code):
			e.hint = slackIntegrationNotConnectedHint
			return &SlackIntegrationNotConnectedError{APIError: e}
		case e.Code == errorCodeUnresolvableSlackDestinations:
			e.hint = unresolvableSlackDestinationHint
			slackErr := &UnresolvableSlackDestinationsError{APIError: e}
			// Details of another shape are left out entirely.
			var destinations []UnresolvedSlackDestination
			if json.Unmarshal(parsed.Details, &destinations) == nil {
				slackErr.Destinations = destinations
			}
			return slackErr
		case isUnresolvableSlackHandle(e.Code):
			e.hint = unresolvableSlackHandleHint
			slackErr := &UnresolvableSlackHandlesError{APIError: e}
			// Details of another shape are left out entirely.
			var handles []UnresolvedSlackHandle
			if json.Unmarshal(parsed.Details, &handles) == nil {
				slackErr.Handles = handles
			}
			return slackErr
		}
	case http.StatusUnauthorized:
		e.hint = "Check the API key."
	case http.StatusForbidden:
		// Every refusal for an inaccessible account also carries the
		// refused-by header, so the error code takes precedence.
		if e.Code == errorCodeAccountNotAccessible {
			if accountID != "" {
				e.hint = fmt.Sprintf("Check the account ID %q.", accountID)
			}
		} else if e.Code == "" && header.Get("X-Checkly-Refused-By") == "permission" {
			e.hint = "The API key's role does not permit this action."
		}
	case http.StatusTooManyRequests:
		e.RetryAfter, _ = rateLimitHint(header, time.Now())
	}
	return e
}

// excerpt collapses the whitespace in s and truncates it to
// maxMessageExcerpt bytes, without splitting a UTF-8 sequence.
func excerpt(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxMessageExcerpt {
		return s
	}
	cut := maxMessageExcerpt
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "… (truncated)"
}

// transportError is returned when a request gets no response: the connection
// failed, the context ended, or the like. It names the API host, which helps
// to spot a misconfigured base URL, and unwraps to the *url.Error, so that
// errors.Is(err, context.DeadlineExceeded) and errors.As with a *url.Error
// both work.
type transportError struct {
	method string
	path   string
	host   string
	err    *url.Error
}

func (e *transportError) Error() string {
	return fmt.Sprintf("%s %s: request to %s failed: %v", e.method, e.path, e.host, e.err.Err)
}

func (e *transportError) Unwrap() error {
	return e.err
}

// responseReadError is returned when the body of a response could not be
// read, for example because the connection broke while it arrived.
type responseReadError struct {
	method string
	path   string
	status int
	err    error
}

func (e *responseReadError) Error() string {
	return fmt.Sprintf("%s %s: reading %d response: %v", e.method, e.path, e.status, e.err)
}

func (e *responseReadError) Unwrap() error {
	return e.err
}

// messageError is an error with its own text that wraps another error, so
// that errors.Is and errors.As find the wrapped one while Error() shows only
// msg. It lets an error match a sentinel with a more specific text, and keeps
// a wrapped error's text, which may quote secrets, out of the message.
type messageError struct {
	msg     string
	wrapped error
}

func (e *messageError) Error() string { return e.msg }

func (e *messageError) Unwrap() error { return e.wrapped }
