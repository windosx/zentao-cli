package zentao

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNormalizeRESTTimesConvertsUTCtoLocal(t *testing.T) {
	in := map[string]any{
		"realStarted":  "2026-12-05T01:00:00Z",
		"finishedDate": "2026-12-05T10:00:00.000Z",
		"name":         "keep me",
		"nested":       []any{map[string]any{"closedDate": "2026-10-08T15:15:10Z"}},
		"consumed":     4.0,
	}
	was := RESTLocation
	RESTLocation = time.UTC // deterministic comparison regardless of the machine's zone
	defer func() { RESTLocation = was }()

	out := normalizeRESTTimes(in).(map[string]any)

	if got := out["realStarted"]; got != "2026-12-05 01:00:00" {
		t.Fatalf("realStarted = %v, want 2026-12-05 01:00:00", got)
	}
	if got := out["finishedDate"]; got != "2026-12-05 10:00:00" {
		t.Fatalf("finishedDate (millisecond form) = %v", got)
	}
	if got := out["name"]; got != "keep me" {
		t.Fatalf("non-timestamp strings must be untouched, got %v", got)
	}
	nested := out["nested"].([]any)[0].(map[string]any)
	if got := nested["closedDate"]; got != "2026-10-08 15:15:10" {
		t.Fatalf("nested timestamps must be normalized too, got %v", got)
	}
}

func TestParseServerTimeAcceptsBothForms(t *testing.T) {
	for _, in := range []string{"2026-10-08 18:00:00", "2026-10-08T18:00:00+08:00", "2026-10-08"} {
		got, ok := ParseServerTime(in)
		if !ok {
			t.Fatalf("ParseServerTime(%q) failed", in)
		}
		if got.Year() != 2026 || got.Month() != time.October || got.Day() != 8 {
			t.Fatalf("ParseServerTime(%q) = %v", in, got)
		}
	}
	if _, ok := ParseServerTime(""); ok {
		t.Fatal("empty string must not parse")
	}
	if _, ok := ParseServerTime("昨天下午"); ok {
		t.Fatal("garbage must not parse")
	}
}

func newRESTTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(Config{URL: srv.URL, Account: "tester", Password: "pw"})
	c.Cookie = "zzs=test-token"
	return c, srv
}

func TestFinishTaskRESTContract(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]string
	c, _ := newRESTTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":"保存成功"}`))
	})

	if _, err := c.FinishTaskREST(context.Background(), "1223", FinishTaskRESTInput{
		RealStarted:  "2026-10-08 08:30:00",
		FinishedDate: "2026-10-08 18:00:00",
	}); err != nil {
		t.Fatalf("FinishTaskREST: %v", err)
	}

	if gotPath != "/api.php/v1/tasks/1223/finish" {
		t.Fatalf("path = %s", gotPath)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %s, want POST", gotMethod)
	}
	// currentConsumed defaults to "0" so repairing times never inflates consumed.
	if gotBody["currentConsumed"] != "0" {
		t.Fatalf("currentConsumed = %q, want \"0\"", gotBody["currentConsumed"])
	}
	if gotBody["finishedDate"] != "2026-10-08 18:00:00" || gotBody["realStarted"] != "2026-10-08 08:30:00" {
		t.Fatalf("body = %+v", gotBody)
	}
}

func TestRestGetUnwrapsUnauthorizedEnvelope(t *testing.T) {
	c, _ := newRESTTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
	})
	_, err := c.RestGet(context.Background(), "/tasks/1")
	if err == nil {
		t.Fatal("expected an error for the Unauthorized envelope")
	}
	if !IsAuthError(err) {
		t.Fatalf("the Unauthorized envelope must be recognised as an auth problem, got %T: %v", err, err)
	}
}

func TestRestGetPermissionError(t *testing.T) {
	c, _ := newRESTTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"您没有权限访问该页面"}}`))
	})
	_, err := c.RestGet(context.Background(), "/tasks/1")
	if !IsPermissionError(err) {
		t.Fatalf("expected a permission error, got %T: %v", err, err)
	}
}

func TestParseTaskStateFromMap(t *testing.T) {
	st := ParseTaskState(map[string]any{
		"id":           float64(1230),
		"name":         "docs",
		"status":       "done",
		"execution":    float64(291),
		"keywords":     "1.5",
		"realStarted":  "2026-08-31 09:00:00",
		"finishedDate": "2026-08-31 18:00:00",
		"consumed":     float64(8),
		"left":         float64(0),
		"deleted":      "0",
	})
	if st == nil {
		t.Fatal("expected a task state")
	}
	if st.ID != 1230 || st.Status != "done" || st.Keywords != "1.5" || st.Execution != 291 {
		t.Fatalf("unexpected state: %+v", st)
	}
	if st.Deleted {
		t.Fatal(`deleted:"0" must not be treated as deleted`)
	}
	if st.FinishedDate != "2026-08-31 18:00:00" || st.Consumed != 8 {
		t.Fatalf("unexpected state: %+v", st)
	}
	if ParseTaskState(map[string]any{"name": "not a task"}) != nil {
		t.Fatal("objects without an id/name must not parse as a task")
	}

	objAssigned := ParseTaskState(map[string]any{
		"id":         1231,
		"name":       "obj assigned",
		"assignedTo": map[string]any{"id": 1, "account": "huanghao", "realname": "黄浩"},
	})
	if objAssigned == nil || objAssigned.AssignedTo != "huanghao" {
		t.Fatalf("expected assignedTo account huanghao, got %+v", objAssigned)
	}
}

func TestRESTBaseDerivesAPIRoot(t *testing.T) {
	cases := map[string]string{
		"http://host:8083":                      "http://host:8083/api.php/v1",
		"http://host:8083/":                     "http://host:8083/api.php/v1",
		"http://host:8083/index.php":            "http://host:8083/api.php/v1",
		"http://host:8083/zentao/index.php?x=1": "http://host:8083/zentao/api.php/v1",
	}
	for in, want := range cases {
		c := New(Config{URL: in})
		if got := c.restBase(); got != want {
			t.Errorf("restBase(%q) = %q, want %q", in, got, want)
		}
	}
}
