package zentao

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// This file implements the ZenTao REST v1 API (/api.php/v1/...), which is used
// for the operations the legacy ?m=&f= endpoints cannot perform:
//
//   - reading a task together with its action history (actions[].history),
//   - writing realStarted / finishedDate on an already finished task,
//   - listing tasks of an execution as a plain JSON array.
//
// Two behavioural differences from the legacy endpoints are handled here:
//
//  1. REST returns datetimes as ISO-8601 UTC ("2026-12-05T10:00:00Z") while the
//     legacy endpoints and the web UI show naive server-local time
//     ("2026-12-05 18:00:00"). normalizeRESTTimes converts every value back to
//     the server-local wall clock so the whole CLI speaks one format.
//  2. Auth failures come back as HTTP 401 with {"error":"Unauthorized"} and can
//     happen intermittently even while the legacy session still works, so
//     requests are re-authenticated (and empty bodies retried) transparently.

// RESTLocation is the time zone ZenTao stores its naive datetimes in. The REST
// layer serialises those naive times as UTC, so converting them into this zone
// reproduces exactly what the web UI shows. The default (the machine's local
// zone) is correct whenever the CLI runs in the same zone as the server, which
// is the normal deployment case.
var RESTLocation = time.Local

// ServerTimeLayouts are the accepted naive (server-local) datetime formats.
var ServerTimeLayouts = []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"}

// ParseServerTime parses a naive server-local datetime in any of
// ServerTimeLayouts. A zero time or a "0000-00-00" placeholder reports false.
func ParseServerTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "0000-00-00") {
		return time.Time{}, false
	}
	for _, layout := range ServerTimeLayouts {
		if t, err := time.ParseInLocation(layout, s, RESTLocation); err == nil {
			return t, true
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(RESTLocation), true
	}
	return time.Time{}, false
}

// FormatServerTime renders a time in the naive server-local layout the API
// expects when writing datetimes.
func FormatServerTime(t time.Time) string {
	return t.In(RESTLocation).Format("2006-01-02 15:04:05")
}

var isoUTCRegex = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$`)

// normalizeRESTTimes rewrites every ISO-8601 "Z" timestamp found in a decoded
// JSON value into the naive server-local layout used by the rest of the CLI.
func normalizeRESTTimes(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeRESTTimes(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeRESTTimes(val)
		}
		return t
	case string:
		if isoUTCRegex.MatchString(t) {
			if ts, err := time.Parse(time.RFC3339, t); err == nil {
				return ts.In(RESTLocation).Format("2006-01-02 15:04:05")
			}
		}
	}
	return v
}

// restBase derives the REST root from BaseURL, tolerating base URLs that point
// at index.php or carry a query string.
func (c *Client) restBase() string {
	base := strings.TrimRight(c.BaseURL, "/")
	if i := strings.IndexAny(base, "?#"); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(strings.TrimSuffix(base, "/index.php"), "/")
	return base + "/api.php/v1"
}

func (c *Client) restDoOnce(ctx context.Context, method, path string, body any, query url.Values) ([]byte, error) {
	endpoint := c.restBase() + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("%w: encode REST body: %v", ErrValidation, err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Referer", c.BaseURL)
	if c.Cookie != "" {
		req.Header.Set("Cookie", c.Cookie)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 400 || restBodyIsError(raw) {
		msg := extractErrorMessage(raw)
		if resp.StatusCode == http.StatusUnauthorized || isUnauthenticatedError(msg) ||
			strings.EqualFold(msg, "Unauthorized") || strings.EqualFold(restErrorEnvelope(raw), "unauthorized") {
			return nil, authError(fmt.Sprintf("REST %s %s: %s", method, path, msg))
		}
		if resp.StatusCode == http.StatusForbidden {
			return nil, permissionError(msg)
		}
		return nil, apiError(fmt.Sprintf("REST %s %s (HTTP %d): %s", method, path, resp.StatusCode, msg))
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("REST %s %s: empty response", method, path)
	}
	return raw, nil
}

// restErrorEnvelope returns the literal value of the {"error":"..."} envelope,
// or "" when the body is not such an envelope. extractErrorMessage is HTML- and
// alert-oriented, so it mangles a plain JSON error document; the envelope value
// is what tells us whether this is an authentication failure.
func restErrorEnvelope(raw []byte) string {
	var probe struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &probe); err != nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(probe.Error), "\"")
}

// restBodyIsError detects the {"error":"..."} envelope, which ZenTao also
// returns with a 200 status for some failures.
func restBodyIsError(raw []byte) bool {
	var probe struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &probe); err != nil {
		return false
	}
	return len(probe.Error) > 0 && string(probe.Error) != "null" && string(probe.Error) != `""`
}

// restCall performs a REST request with transparent re-login and one retry on
// an empty/flaky response, then normalizes datetimes to server-local time.
func (c *Client) restCall(ctx context.Context, method, path string, body any, query url.Values) (json.RawMessage, error) {
	raw, err := c.restDoOnce(ctx, method, path, body, query)
	if err != nil && IsAuthError(err) && c.Account != "" && c.Password != "" {
		if loginErr := c.Login(ctx); loginErr == nil {
			raw, err = c.restDoOnce(ctx, method, path, body, query)
		}
	}
	if err != nil && strings.Contains(err.Error(), "empty response") {
		// Observed intermittently on the actions/v1 endpoints: retry once.
		raw, err = c.restDoOnce(ctx, method, path, body, query)
	}
	if err != nil {
		return nil, err
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		// Not JSON (e.g. a PHP fatal page): surface it as an API error.
		return nil, apiError(extractErrorMessage(raw))
	}
	normalized := normalizeRESTTimes(decoded)
	out, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RestGet performs an authenticated GET against the REST v1 API.
func (c *Client) RestGet(ctx context.Context, path string) (json.RawMessage, error) {
	return c.restCall(ctx, http.MethodGet, path, nil, nil)
}

// RestPost performs an authenticated JSON POST against the REST v1 API.
func (c *Client) RestPost(ctx context.Context, path string, body map[string]string) (json.RawMessage, error) {
	if body == nil {
		body = map[string]string{}
	}
	return c.restCall(ctx, http.MethodPost, path, body, nil)
}

// ---- Typed task helpers -------------------------------------------------

// TaskState is the task snapshot the CLI verifies mutations against. Datetime
// fields are naive server-local strings ("2026-12-05 18:00:00") and empty when
// the task has no such timestamp.
type TaskState struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	Status       string  `json:"status"`
	Type         string  `json:"type"`
	Execution    int     `json:"execution"`
	Project      int     `json:"project"`
	Parent       int     `json:"parent"`
	AssignedTo   string  `json:"assignedTo"`
	Keywords     string  `json:"keywords"`
	RealStarted  string  `json:"realStarted"`
	FinishedDate string  `json:"finishedDate"`
	Consumed     float64 `json:"consumed"`
	Left         float64 `json:"left"`
	Estimate     float64 `json:"estimate"`
	Deleted      bool    `json:"deleted"`
}

func jsonStr(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strings.TrimSuffix(fmt.Sprintf("%.0f", t), ".0")
	case bool:
		if t {
			return "1"
		}
		return "0"
	}
	return fmt.Sprint(v)
}

func jsonFloat(m map[string]any, key string) float64 {
	switch t := m[key].(type) {
	case float64:
		return t
	case string:
		var f float64
		if _, err := fmt.Sscanf(t, "%f", &f); err == nil {
			return f
		}
	}
	return 0
}

func jsonInt(m map[string]any, key string) int {
	return int(jsonFloat(m, key))
}

func truthyField(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s != "" && s != "0" && s != "false"
	case float64:
		return t != 0
	}
	return false
}

func jsonAccount(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if obj, ok := v.(map[string]any); ok {
		if acc := jsonStr(obj, "account"); acc != "" {
			return acc
		}
		return jsonStr(obj, "realname")
	}
	return jsonStr(m, key)
}

func parseTaskState(raw json.RawMessage) (*TaskState, bool) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	if _, ok := m["id"]; !ok {
		return nil, false
	}
	return &TaskState{
		ID:           jsonInt(m, "id"),
		Name:         jsonStr(m, "name"),
		Status:       jsonStr(m, "status"),
		Type:         jsonStr(m, "type"),
		Execution:    jsonInt(m, "execution"),
		Project:      jsonInt(m, "project"),
		Parent:       jsonInt(m, "parent"),
		AssignedTo:   jsonAccount(m, "assignedTo"),
		Keywords:     jsonStr(m, "keywords"),
		RealStarted:  jsonStr(m, "realStarted"),
		FinishedDate: jsonStr(m, "finishedDate"),
		Consumed:     jsonFloat(m, "consumed"),
		Left:         jsonFloat(m, "left"),
		Estimate:     jsonFloat(m, "estimate"),
		Deleted:      truthyField(m["deleted"]),
	}, true
}

// extractEntity returns the object stored under key inside a legacy payload,
// following the same rules as decodeData for double-encoded "data" fields.
func extractEntity(raw json.RawMessage, key string) (json.RawMessage, bool) {
	data, err := decodeData(raw)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, false
	}
	v, ok := m[key]
	if !ok {
		return nil, false
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	return out, true
}

// TaskDetailREST returns a task with its full action history (REST
// GET /tasks/{id}; the actions[] array carries every field-level change).
func (c *Client) TaskDetailREST(ctx context.Context, taskID string) (json.RawMessage, error) {
	if taskID == "" {
		return nil, fmt.Errorf("%w: task detail: taskID is required", ErrValidation)
	}
	return c.restCall(ctx, http.MethodGet, "tasks/"+taskID, nil, nil)
}

// GetTaskState returns the current task snapshot, preferring the REST endpoint
// (authoritative, includes actions) and falling back to the legacy view.
func (c *Client) GetTaskState(ctx context.Context, taskID string) (*TaskState, error) {
	if taskID == "" {
		return nil, fmt.Errorf("%w: task state: taskID is required", ErrValidation)
	}
	raw, restErr := c.TaskDetailREST(ctx, taskID)
	if restErr == nil {
		if st, ok := parseTaskState(raw); ok {
			return st, nil
		}
	}
	web, err := c.TaskView(ctx, taskID)
	if err != nil {
		if restErr != nil {
			return nil, restErr
		}
		return nil, err
	}
	entity, ok := extractEntity(web, "task")
	if !ok {
		if restErr != nil {
			return nil, restErr
		}
		return nil, fmt.Errorf("task view payload did not contain a task object")
	}
	st, ok := parseTaskState(entity)
	if !ok {
		return nil, fmt.Errorf("task view payload did not contain a readable task object")
	}
	return st, nil
}

// FinishTaskRESTInput carries the fields accepted by REST
// POST /tasks/{id}/finish. Unlike the web form this endpoint can be called on
// an already finished task and writes realStarted / finishedDate verbatim.
// CurrentConsumed is ADDITIVE ("0" leaves the recorded hours untouched).
type FinishTaskRESTInput struct {
	CurrentConsumed string
	RealStarted     string
	FinishedDate    string
	Comment         string
}

// FinishTaskREST restores or sets completion data through the REST endpoint.
func (c *Client) FinishTaskREST(ctx context.Context, taskID string, in FinishTaskRESTInput) (json.RawMessage, error) {
	if taskID == "" {
		return nil, fmt.Errorf("%w: task finish: taskID is required", ErrValidation)
	}
	consumed := strings.TrimSpace(in.CurrentConsumed)
	if consumed == "" {
		consumed = "0"
	}
	body := map[string]string{"currentConsumed": consumed}
	if in.RealStarted != "" {
		body["realStarted"] = in.RealStarted
	}
	if in.FinishedDate != "" {
		body["finishedDate"] = in.FinishedDate
	}
	if in.Comment != "" {
		body["comment"] = in.Comment
	}
	return c.restCall(ctx, http.MethodPost, "tasks/"+taskID+"/finish", body, nil)
}

// ExecutionTasksREST lists the tasks of an execution as a JSON array
// ({"page":..,"total":..,"tasks":[...]}), independent of the legacy paging.
func (c *Client) ExecutionTasksREST(ctx context.Context, executionID string) (json.RawMessage, error) {
	if executionID == "" {
		return nil, fmt.Errorf("%w: execution tasks: executionID is required", ErrValidation)
	}
	return c.restCall(ctx, http.MethodGet, "executions/"+executionID+"/tasks", nil, nil)
}

// ExecutionExists reports whether id refers to an execution (迭代/执行) rather
// than a project.
func (c *Client) ExecutionExists(ctx context.Context, id string) bool {
	if id == "" {
		return false
	}
	raw, err := c.restCall(ctx, http.MethodGet, "executions/"+id, nil, nil)
	if err != nil {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return jsonStr(obj, "id") == id
}

// ProjectExists reports whether id refers to a project (项目). ZenTao's
// /projects/{id} endpoint returns the parent project when given an execution ID,
// so we verify the returned object's id actually matches.
func (c *Client) ProjectExists(ctx context.Context, id string) bool {
	if id == "" {
		return false
	}
	raw, err := c.restCall(ctx, http.MethodGet, "projects/"+id, nil, nil)
	if err != nil {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return jsonStr(obj, "id") == id
}

// ParseTaskState builds a TaskState from any task-shaped JSON object, so command
// layers can reuse the same field mapping as GetTaskState.
func ParseTaskState(item map[string]any) *TaskState {
	raw, err := json.Marshal(item)
	if err != nil {
		return nil
	}
	st, ok := parseTaskState(raw)
	if !ok {
		return nil
	}
	return st
}
