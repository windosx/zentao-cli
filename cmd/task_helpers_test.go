package cmd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/windosx/zentao-cli/pkg/zentao"
)

func TestNormalizeTaskListPayloadMapToArray(t *testing.T) {
	raw := json.RawMessage(`{"tasks":{"1274":{"id":1274,"name":"b","deleted":"0"},"1230":{"id":1230,"name":"a","deleted":"0"},"999":{"id":999,"name":"gone","deleted":"1"}}}`)

	out, err := normalizeTaskListPayloadForTest(raw, false)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	var got struct {
		Tasks []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"tasks"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("result must be an array-shaped payload: %v (%s)", err, out)
	}
	if got.Count != 2 || len(got.Tasks) != 2 {
		t.Fatalf("deleted task must be filtered out, got count=%d len=%d: %s", got.Count, len(got.Tasks), out)
	}
	if got.Tasks[0].ID != 1274 || got.Tasks[1].ID != 1230 {
		t.Fatalf("expected id_desc order, got %d,%d", got.Tasks[0].ID, got.Tasks[1].ID)
	}

	outAll, _ := normalizeTaskListPayloadForTest(raw, true)
	var all struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(outAll, &all); err != nil || all.Count != 3 {
		t.Fatalf("--include-deleted must keep all 3, got %d (%v)", all.Count, err)
	}
}

func TestNormalizeTaskListPayloadArrayPassthrough(t *testing.T) {
	raw := json.RawMessage(`{"page":1,"total":2,"limit":100,"tasks":[{"id":2,"deleted":"0"},{"id":1,"deleted":"0"}]}`)
	out, err := normalizeTaskListPayloadForTest(raw, false)
	if err != nil {
		t.Fatal(err)
	}
	var wrapper map[string]any
	if err := json.Unmarshal(out, &wrapper); err != nil {
		t.Fatal(err)
	}
	tasks, ok := wrapper["tasks"].([]any)
	if !ok || len(tasks) != 2 {
		t.Fatalf("array payload must stay an array with 2 tasks: %s", out)
	}
	if _, ok := wrapper["page"]; !ok {
		t.Fatalf("pagination fields must survive: %s", out)
	}
	if wrapper["count"].(float64) != 2 {
		t.Fatalf("count must be added: %s", out)
	}
}

func TestNormalizeTaskListPayloadBareArray(t *testing.T) {
	out, err := normalizeTaskListPayload(json.RawMessage(`[{"id":1,"deleted":"0"},{"id":2,"deleted":"1"}]`), false)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Tasks []any `json:"tasks"`
		Count int   `json:"count"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("bare array must be wrapped: %s", out)
	}
	if got.Count != 1 || len(got.Tasks) != 1 {
		t.Fatalf("expected 1 surviving task, got %s", out)
	}
}

func TestNeedsTimeRestore(t *testing.T) {
	before := &zentao.TaskState{FinishedDate: "2026-08-31 18:00:00", RealStarted: "2026-08-31 09:00:00"}
	after := &zentao.TaskState{FinishedDate: "2026-10-08 09:47:03", RealStarted: ""}
	if got := needsTimeRestore(before, after); got != "finishedDate/realStarted" {
		t.Fatalf("expected both fields reported, got %q", got)
	}
	same := &zentao.TaskState{FinishedDate: "2026-08-31 18:00:00", RealStarted: "2026-08-31 09:00:00"}
	if got := needsTimeRestore(before, same); got != "" {
		t.Fatalf("unchanged times must report nothing, got %q", got)
	}
	// A task that never had a finishedDate only lost realStarted.
	waitBefore := &zentao.TaskState{FinishedDate: "", RealStarted: "2026-12-01 09:00:00"}
	waitAfter := &zentao.TaskState{FinishedDate: "", RealStarted: ""}
	if got := needsTimeRestore(waitBefore, waitAfter); got != "realStarted" {
		t.Fatalf("expected realStarted, got %q", got)
	}
	if got := needsTimeRestore(nil, after); got != "" {
		t.Fatalf("missing snapshot must be tolerated, got %q", got)
	}
}

func TestDefaultRealStarted(t *testing.T) {
	loc := time.Local
	cases := []struct {
		finished string
		want     string
	}{
		{"2026-10-08 18:00:00", "2026-10-08 09:00:00"},
		{"2026-10-08 08:30:00", "2026-10-08 07:30:00"},
		{"2026-10-08 09:00:00", "2026-10-08 08:00:00"},
		{"2026-10-08 00:10:00", "2026-10-08 00:00:00"},
	}
	for _, c := range cases {
		got := defaultRealStarted(c.finished, time.Now())
		if got != c.want {
			t.Errorf("defaultRealStarted(%q) = %q, want %q", c.finished, got, c.want)
		}
		start, _ := time.ParseInLocation("2006-01-02 15:04:05", got, loc)
		end, _ := time.ParseInLocation("2006-01-02 15:04:05", c.finished, loc)
		if start.After(end) {
			t.Errorf("defaultRealStarted(%q) = %q is after finishedDate", c.finished, got)
		}
	}
	if got := defaultRealStarted("not-a-date", time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)); got != "2026-01-02 09:00:00" {
		t.Errorf("unparsable finishedDate should fall back to today 09:00, got %q", got)
	}
}

func TestAdjustRealStarted(t *testing.T) {
	loc := time.Local
	end := time.Date(2026, 10, 8, 9, 47, 3, 0, loc)
	if got := adjustRealStarted(time.Date(2026, 12, 7, 9, 0, 0, 0, loc), end); got != "2026-10-08 08:47:03" {
		t.Fatalf("expected one hour before finish, got %q", got)
	}
	nightEnd := time.Date(2026, 10, 8, 0, 30, 0, 0, loc)
	if got := adjustRealStarted(time.Now(), nightEnd); got != "2026-10-08 00:00:00" {
		t.Fatalf("must stay within the same day, got %q", got)
	}
}

func TestSameServerTime(t *testing.T) {
	if !sameServerTime("2026-10-08 18:00:00", "2026-10-08T18:00:00+08:00") && !sameServerTime("2026-10-08 18:00:00", "2026-10-08 18:00:00") {
		t.Fatal("identical server times must compare equal")
	}
	if sameServerTime("2026-10-08 18:00:00", "2026-10-08 10:00:00") {
		t.Fatal("different times must not compare equal")
	}
}

func TestPayloadCarriesTask(t *testing.T) {
	valid := json.RawMessage(`{"task":{"id":3362,"name":"probe","status":"doing"},"users":{"huanghao":"Huang"}}`)
	if !payloadCarriesTask(valid, "3362") {
		t.Fatal("payload with matching task must be accepted")
	}
	wrong := json.RawMessage(`{"task":{"id":111,"name":"other"}}`)
	if payloadCarriesTask(wrong, "3362") {
		t.Fatal("payload for another task must be rejected")
	}
	broken := json.RawMessage(`{"users":{"huanghao":"Huang"},"executions":{"291":"sprint"}}`)
	if payloadCarriesTask(broken, "3362") {
		t.Fatal("lookup-dict-only payload must be rejected (this is what made task view print nulls)")
	}
	empty := json.RawMessage(`{}`)
	if payloadCarriesTask(empty, "3362") {
		t.Fatal("empty payload must be rejected")
	}
}

func TestPayloadMessage(t *testing.T) {
	if got := payloadMessage(json.RawMessage(`"\u4fdd\u5b58\u6210\u529f"`)); got != "保存成功" {
		t.Fatalf("quoted message must be unwrapped, got %q", got)
	}
	if got := payloadMessage(json.RawMessage(`{"message":"ok saved"}`)); got != "ok saved" {
		t.Fatalf("object message must be extracted, got %q", got)
	}
}

func TestIsDeletedFlag(t *testing.T) {
	if !isDeletedFlag("1") || !isDeletedFlag(true) || !isDeletedFlag(float64(1)) {
		t.Fatal("1/true must count as deleted")
	}
	if isDeletedFlag("0") || isDeletedFlag("") || isDeletedFlag(false) || isDeletedFlag(nil) {
		t.Fatal(`"0"/false/nil must count as not deleted`)
	}
}

// normalizeTaskListPayloadForTest exercises the payload normalizer without a
// cobra note (tests have no printer bound).
func normalizeTaskListPayloadForTest(raw []byte, includeDeleted bool) ([]byte, error) {
	saved := printer
	printer = nil
	defer func() { printer = saved }()
	out, err := normalizeTaskListPayload(raw, includeDeleted)
	if out == nil {
		return nil, err
	}
	return out, err
}

func TestFilterTasksByAssignedTo(t *testing.T) {
	raw := json.RawMessage(`{"tasks":[{"id":1,"assignedTo":{"id":1,"account":"huanghao","realname":"黄浩"}},{"id":2,"assignedTo":"huanghao"},{"id":3,"assignedTo":{"id":2,"account":"other","realname":"Other"}}],"count":3}`)
	out, err := filterTasksByAssignedTo(raw, "huanghao")
	if err != nil {
		t.Fatalf("filterTasksByAssignedTo: %v", err)
	}
	var got struct {
		Tasks []struct {
			ID int `json:"id"`
		} `json:"tasks"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Count != 2 || len(got.Tasks) != 2 || got.Tasks[0].ID != 1 || got.Tasks[1].ID != 2 {
		t.Fatalf("expected tasks [1, 2] with count=2, got %s", out)
	}
}
