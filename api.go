package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Product is one of the two Hostwolf APIs the CLI talks to.
type Product struct {
	Key        string // "apps" or "games"
	Name       string // "Hostwolf Apps"
	DefaultURL string
	Prefix     string // "/api/v1" or "/api/client"
	TokenEnv   []string
	URLEnv     string
	TokenHelp  string // where to create a token
}

var (
	productApps = &Product{
		Key: "apps", Name: "Hostwolf Apps", DefaultURL: "https://console.hostwolf.net", Prefix: "/api/v1",
		TokenEnv: []string{"HOSTWOLF_APPS_TOKEN"}, URLEnv: "HOSTWOLF_APPS_URL",
		TokenHelp: "Create one in the console: https://console.hostwolf.net/security/api-tokens",
	}
	productGames = &Product{
		Key: "games", Name: "Hostwolf games", DefaultURL: "https://panel.hostwolf.net", Prefix: "/api/client",
		TokenEnv: []string{"HOSTWOLF_GAMES_TOKEN", "HOSTWOLF_API_KEY"}, URLEnv: "HOSTWOLF_GAMES_URL",
		TokenHelp: "Create one in the game panel: https://panel.hostwolf.net/account/api",
	}
)

var userAgent = "hostwolf-cli/" + version

// sleepFn is swapped in tests.
var sleepFn = time.Sleep

// APIError is an error answer from an API (or a transport failure, Status 0).
type APIError struct {
	Product         *Product
	Method, Path    string
	Status          int
	Message         string
	Code            string
	Fields          map[string][]string
	Body            any
	RetryAfter      int
	ConfirmRequired bool
	Quote           map[string]any
	// Region and RegionsWithRoom come with a 409 capacity refusal. RegionsWithRoom is nil when the API
	// does not know the regions with room (never guessed), empty when it knows there are none.
	Region          string
	RegionsWithRoom []string
}

// IsCapacity is true for the 409 refusal of an order the region has no room for: nothing was ordered, created or charged.
func (e *APIError) IsCapacity() bool { return e.Status == 409 && e.Code == "capacity" }

// IsCapacityRateLimited is true for the 429 refusal while the hourly worker purchase cap holds: nothing was created or charged; RetryAfter is the seconds to the next slot.
func (e *APIError) IsCapacityRateLimited() bool { return e.Status == 429 && e.Code == "capacity_rate_limited" }

// IsPricingUnavailable is true for the 503 refusal while the price of a product is not available (dynamic pricing: the engine has no current price): nothing was ordered or charged; RetryAfter is the seconds to wait.
func (e *APIError) IsPricingUnavailable() bool { return e.Status == 503 && e.Code == "pricing_unavailable" }

// IsCapacityCheckUnavailable is true for the 503 answer when the account limits could not be checked just now: nothing was ordered or
// charged, and the same order (same --idempotency-key) is asked again after RetryAfter seconds.
func (e *APIError) IsCapacityCheckUnavailable() bool {
	return e.Status == 503 && e.Code == "capacity_check_unavailable"
}

// IsNoWorkerShape is true for the 422 refusal of an order no machine type the platform runs can ever hold (a platform configuration error).
func (e *APIError) IsNoWorkerShape() bool { return e.Status == 422 && e.Code == "no_worker_shape" }

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if e.Status == 0 {
		return msg
	}
	return fmt.Sprintf("%s (HTTP %d)", msg, e.Status)
}

// Hint is an extra line telling the user what to do next.
func (e *APIError) Hint() string {
	switch {
	case e.IsCapacity():
		hint := "Nothing was ordered or charged."
		switch {
		case len(e.RegionsWithRoom) > 0:
			hint += " Regions with room: " + strings.Join(e.RegionsWithRoom, ", ") + ". Order there instead (choose one as the region), or try again later."
		case e.RegionsWithRoom != nil:
			hint += " No other region has room right now: try again later."
		default:
			hint += " Try again later, or pick another region."
		}
		return hint
	case e.IsCapacityRateLimited():
		hint := "New capacity is limited right now (an hourly cap on adding servers); nothing was created or charged."
		if e.RetryAfter > 0 {
			hint += fmt.Sprintf(" Try again in about %d minutes with the same command and the same --idempotency-key.", (e.RetryAfter+59)/60)
		}
		return hint
	case e.IsPricingUnavailable():
		hint := "The price of this product is not available right now, so it cannot be ordered or quoted; nothing was ordered or charged."
		if e.RetryAfter > 0 {
			hint += fmt.Sprintf(" Try again in about %d seconds.", e.RetryAfter)
		} else {
			hint += " Try again in a minute."
		}
		return hint
	case e.IsCapacityCheckUnavailable():
		wait := e.RetryAfter
		if wait <= 0 {
			wait = 60
		}
		return fmt.Sprintf("The account limits could not be checked right now; nothing was ordered or charged. Try again in about %d seconds with the same command and the same --idempotency-key.", wait)
	case e.IsNoWorkerShape():
		return "This is a platform configuration problem, not something to retry: Hostwolf has been alerted. Try a smaller size, or contact support if you need this one."
	case e.Status == 402:
		return "Add credit to your account, then try again."
	case e.Status == 409:
		return "Check the conflict or capacity and try again when it is resolved."
	case e.Status == 422 && e.Code == "ssh_not_allowed":
		return "Nothing was changed. Add a rule that lets tcp port 22 (SSH) in, or run the command again with --confirm-no-ssh if you want to lose SSH access. 'firewall clear' lets you in again."
	case e.Status == 422:
		return "Check the request fields and try again."
	case e.Status == 401:
		return fmt.Sprintf("The %s token was not accepted. Run 'hostwolf login %s' again, or check %s. %s", e.Product.Name, e.Product.Key, strings.Join(e.Product.TokenEnv, "/"), e.Product.TokenHelp)
	case e.Status == 403 && e.Product == productApps:
		return "The token may lack a permission this needs (logs, variable values and connection strings need a token with read:sensitive; changes need write; deploys, restarts and rollbacks need deploy)."
	case e.Status == 429 && e.Code == "resize_cooldown":
		return "" // its own message already says when the bucket can be resized again (60 minutes, not "a minute")
	case e.Status == 429:
		if e.RetryAfter > 0 {
			return "Too many requests: try again in " + waitText(e.RetryAfter) + "."
		}
		return "Too many requests: try again in a minute."
	}
	return ""
}

// Client calls one product's API.
type Client struct {
	Product *Product
	Base    string
	Token   string
	HTTP    *http.Client
	// Sleep is swapped in tests.
	Sleep      func(time.Duration)
	MaxRetries int
	MaxWait    time.Duration
	Language   string
}

func newClient(p *Product, base, token string) *Client {
	return &Client{
		Product: p, Base: strings.TrimRight(base, "/"), Token: strings.TrimSpace(token),
		HTTP:  &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		Sleep: sleepFn, MaxRetries: 2, MaxWait: 10 * time.Second,
	}
}

// Req describes one API call.
type Req struct {
	Method string
	Path   string
	Query  url.Values
	Body   any
	// RawBody is sent as is (with ContentType) instead of Body, e.g. a file's bytes.
	RawBody     []byte
	ContentType string
	Headers     map[string]string
	// Idempotent allows retrying a non-GET call on 502/503/504.
	Idempotent bool
}

// sameKeyHint names the Idempotency-Key a change was sent with (the CLI makes one up when none is given).
func sameKeyHint(r Req) string {
	if k := r.Headers["Idempotency-Key"]; k != "" {
		return " If the command takes --idempotency-key, run it again with --idempotency-key " + k + " so it is not done twice."
	}
	return ""
}

// Resp is a decoded answer.
type Resp struct {
	Status int
	Data   any
	Raw    []byte
}

func (c *Client) url(path string, q url.Values) string {
	u := c.Base + c.Product.Prefix + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

func (c *Client) Do(r Req) (*Resp, error) {
	u, err := url.Parse(c.Base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !(u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, fmt.Errorf("base URL must use HTTPS (HTTP is allowed only for localhost)")
	}
	var body []byte
	if r.Body != nil {
		b, err := json.Marshal(r.Body)
		if err != nil {
			return nil, err
		}
		body = b
	}
	if r.RawBody != nil {
		body = r.RawBody
	}
	canRetry := r.Method == "GET" || r.Method == "HEAD" || r.Idempotent
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest(r.Method, c.url(r.Path, r.Query), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		if c.Language != "" {
			req.Header.Set("Accept-Language", c.Language)
		}
		if body != nil {
			req.Header.Set("Content-Type", firstNonEmpty(r.ContentType, "application/json"))
		}
		for k, v := range r.Headers {
			req.Header.Set(k, v)
		}
		res, err := c.HTTP.Do(req)
		if err != nil {
			var ne net.Error
			timedOut := errors.As(err, &ne) && ne.Timeout()
			if canRetry && !timedOut && attempt < c.MaxRetries {
				c.Sleep(time.Duration(float64(time.Duration(500*(1<<attempt))*time.Millisecond) * (0.5 + mathrand.Float64()*0.5)))
				continue
			}
			msg := fmt.Sprintf("could not reach %s (%s): %s", c.Product.Name, c.Base, scrub(err.Error(), c.Token))
			if timedOut {
				msg = fmt.Sprintf("%s did not answer in time (%s %s).", c.Product.Name, r.Method, r.Path)
				if r.Method != "GET" {
					msg += " It may still finish; check before trying again." + sameKeyHint(r)
				}
			}
			return nil, &APIError{Product: c.Product, Method: r.Method, Path: r.Path, Message: msg, Code: "network_error"}
		}
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, 64<<20))
		res.Body.Close()
		if readErr != nil && res.StatusCode < 300 {
			if canRetry && attempt < c.MaxRetries {
				c.Sleep(time.Duration(500*(1<<attempt)) * time.Millisecond)
				continue
			}
			msg := fmt.Sprintf("the answer from %s was cut off (%s %s); nothing was saved.", c.Product.Name, r.Method, r.Path)
			if r.Method != "GET" {
				msg = fmt.Sprintf("the answer from %s was cut off (%s %s); it may have been done: check before you try again.", c.Product.Name, r.Method, r.Path) + sameKeyHint(r)
			}
			return nil, &APIError{Product: c.Product, Method: r.Method, Path: r.Path, Message: msg, Code: "network_error"}
		}
		retryAfter, parseErr := strconv.Atoi(res.Header.Get("Retry-After"))
		if parseErr != nil {
			if when, err := http.ParseTime(res.Header.Get("Retry-After")); err == nil {
				retryAfter = int(time.Until(when).Seconds()) + 1
				if retryAfter < 0 {
					retryAfter = 0
				}
			}
		}
		wait := time.Duration(retryAfter) * time.Second
		if wait <= 0 {
			wait = time.Duration(float64(time.Duration(1<<attempt)*time.Second) * (0.5 + mathrand.Float64()*0.5))
		}
		retryable := res.StatusCode == 429 || (canRetry && (res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504))
		if retryable && attempt < c.MaxRetries && wait <= c.MaxWait {
			c.Sleep(wait)
			continue
		}
		if res.StatusCode >= 400 {
			e := c.parseError(r, res.StatusCode, raw, retryAfter)
			e.Message = scrub(e.Message, c.Token)
			return nil, e
		}
		if res.StatusCode >= 300 || strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") && r.Method == "GET" && !strings.Contains(r.Path, "/files") {
			return nil, &APIError{Product: c.Product, Method: r.Method, Path: r.Path, Status: res.StatusCode, Message: fmt.Sprintf("%s answered with a web page or a redirect instead of data (%s %s, HTTP %d). Check the server address.", c.Product.Name, r.Method, r.Path, res.StatusCode), Code: "bad_response"}
		}
		out := &Resp{Status: res.StatusCode, Raw: raw}
		if len(bytes.TrimSpace(raw)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&out.Data); err != nil {
				out.Data = string(raw)
			}
		}
		return out, nil
	}
}

func (c *Client) parseError(r Req, status int, raw []byte, retryAfter int) *APIError {
	e := &APIError{Product: c.Product, Method: r.Method, Path: r.Path, Status: status, RetryAfter: retryAfter, Fields: map[string][]string{}}
	var body any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&body) != nil {
		text := strings.TrimSpace(string(raw))
		if text != "" && !strings.HasPrefix(text, "<") && len(text) < 300 {
			e.Message = text
		}
		e.Body = text
		return e
	}
	e.Body = body
	m, _ := body.(map[string]any)
	if m == nil {
		return e
	}
	if s, ok := m["message"].(string); ok {
		e.Message = s
	}
	if s, ok := m["code"].(string); ok {
		e.Code = s
	}
	if s, ok := m["error_code"].(string); ok && e.Code == "" {
		e.Code = s
	}
	if s, ok := m["error"].(string); ok && e.Code == "" {
		e.Code = s
	}
	if e.Status == 409 && e.Code == "capacity" {
		e.Region, _ = m["region"].(string)
		if rooms, ok := m["regions_with_room"].([]any); ok {
			e.RegionsWithRoom = []string{}
			for _, r := range rooms {
				if s, ok := r.(string); ok {
					e.RegionsWithRoom = append(e.RegionsWithRoom, s)
				}
			}
		}
	}
	// 422 confirm_required: the flag, or (a new database server ordered with a database) the error code with the quote.
	if b, ok := m["confirm_required"].(bool); (ok && b) || (e.Status == 422 && e.Code == "confirm_required") {
		e.ConfirmRequired = true
		e.Code = "confirm_required"
		e.Quote, _ = m["quote"].(map[string]any)
	}
	if e.ConfirmRequired {
		// The API's own hint names the JSON field; the CLI's is --confirm.
		e.Message = strings.TrimSpace(confirmHint.ReplaceAllString(e.Message, ""))
		return e
	}
	switch errs := m["errors"].(type) {
	case map[string]any: // Laravel validation (Apps)
		var parts []string
		for k, v := range errs {
			for _, s := range asSlice(v) {
				e.Fields[k] = append(e.Fields[k], fmt.Sprint(s))
			}
			parts = append(parts, k+": "+strings.Join(e.Fields[k], " "))
		}
		// Not when the message already says every sentence of the fields (a 422 whose message is its only error): said twice otherwise.
		said := len(e.Fields) > 0
		for _, texts := range e.Fields {
			for _, t := range texts {
				said = said && strings.Contains(e.Message, t)
			}
		}
		if len(parts) > 0 && !strings.Contains(e.Message, parts[0]) && !said {
			if e.Message == "" {
				e.Message = strings.Join(parts, "; ")
			} else {
				e.Message += " (" + strings.Join(parts, "; ") + ")"
			}
		}
	case []any: // games panel
		var parts []string
		for _, it := range errs {
			if em, ok := it.(map[string]any); ok {
				if d, _ := em["detail"].(string); d != "" {
					parts = append(parts, d)
				}
				if code, _ := em["code"].(string); code != "" && e.Code == "" {
					e.Code = code
				}
			}
		}
		if len(parts) > 0 && e.Message == "" {
			e.Message = strings.Join(parts, " ")
		}
	}
	if e.Message == "" {
		if s, ok := m["error"].(string); ok {
			e.Message = s
		}
	}
	return e
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return []any{v}
}

// scrub removes the token from a message, just in case.
func scrub(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, "<token>")
	}
	return s
}

func (c *Client) Get(path string, q url.Values) (any, error) {
	r, err := c.Do(Req{Method: "GET", Path: path, Query: q})
	if err != nil {
		return nil, err
	}
	return r.Data, nil
}

func (c *Client) Send(method, path string, body any) (any, error) {
	r, err := c.Do(Req{Method: method, Path: path, Body: body})
	if err != nil {
		return nil, err
	}
	return r.Data, nil
}

// jsonNull encodes as a JSON null, which clears a server firewall.
type jsonNull struct{}

func (jsonNull) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// unwrap turns games-panel output ({object, attributes} and
// {object: list, data}) into plain values, recursively.
func unwrap(v any) any {
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = unwrap(x)
		}
		return out
	case map[string]any:
		if obj, ok := t["object"].(string); ok {
			if obj == "list" {
				if d, ok := t["data"].([]any); ok {
					return unwrap(d)
				}
			}
			if a, ok := t["attributes"].(map[string]any); ok {
				return unwrap(a)
			}
		}
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = unwrap(x)
		}
		return out
	}
	return v
}

var confirmHint = regexp.MustCompile(`\s*(Send|Pass|Add) "?confirm"?: ?true[^.]*\.`)

// waitText says a wait the way a person reads it: "45 seconds", "5 minutes", "23 hours 55 minutes" (a limit of 24 hours answers Retry-After 86045).
func waitText(seconds int) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", unit)
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case seconds < 90:
		return plural(seconds, "second")
	case seconds < 3600:
		return plural((seconds+30)/60, "minute")
	}
	minutes := (seconds + 30) / 60
	hours, rest := minutes/60, minutes%60
	if rest == 0 {
		return plural(hours, "hour")
	}
	return plural(hours, "hour") + " " + plural(rest, "minute")
}
