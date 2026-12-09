package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/windosx/zentao-cli/internal/config"
)

// resetTaskFlags resets package-level task flag variables to their declared
// defaults by reading DefValue from the relevant cobra commands.
func resetTaskFlags() {
	taskProjectID = ""
	taskExecutionID = ""
	taskParentID = ""
	taskID = ""
	taskStatus = taskListCmd.Flags().Lookup("status").DefValue
	taskOrderBy = taskListCmd.Flags().Lookup("order-by").DefValue
	taskName = ""
	taskType = taskCreateCmd.Flags().Lookup("type").DefValue
	taskPri = taskCreateCmd.Flags().Lookup("pri").DefValue
	taskEstimate = ""
	taskLeft = ""
	taskConsumed = ""
	taskAssignedTo = ""
	taskDesc = ""
	taskModuleID = taskCreateCmd.Flags().Lookup("module").DefValue
	taskStoryID = taskCreateCmd.Flags().Lookup("story").DefValue
	taskKeywords = ""
	taskMailto = ""
	taskDeadline = ""
	taskEstStarted = ""
	taskRealStarted = ""
	taskReal = taskFinishCmd.Flags().Lookup("real").DefValue
	taskComment = ""
	taskFinishedDate = ""
	taskKeepTimes = false
	taskAdjustTimes = false
	taskViaREST = "auto"
	taskWithActions = false
	taskIncludeDeleted = false
	skipVerify = false
}

// fakeTaskState is the shared state of the fake server below: lifecycle writes
// mutate it and the v1 GET endpoints read it, which is what lets the post-write
// verification be exercised in tests.
var fakeTaskState = map[string]map[string]any{}

var fakeLifecycleStatus = map[string]string{
	"start": "doing", "pause": "pause", "restart": "doing", "finish": "done",
	"close": "closed", "cancel": "cancel", "activate": "doing",
}

var restTaskIDRegex = regexp.MustCompile(`/api\.php/v1/tasks/(\d+)`)
var webTaskIDRegex = regexp.MustCompile(`/task/(\d+)`)

func TestTaskCommands_ValidationAndExecution(t *testing.T) {
	fakeTaskState = map[string]map[string]any{
		"101": {"id": 101, "name": "Task 1", "status": "wait", "execution": 109},
	}
	t.Cleanup(func() { fakeTaskState = nil })

	t.Setenv("HOME", t.TempDir())
	t.Setenv("ZENTAO_NO_KEYRING", "1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Query().Get("m")
		f := r.URL.Query().Get("f")

		// v1 REST surface. The fake task is stateful: project/execution
		// resolution, post-write verification read-back, and the finish
		// endpoint all go through it, so a fake reply cannot pretend a
		// lifecycle call worked when the server ignored it.
		// v1 REST surface. The fake task store is STATEFUL: lifecycle writes
		// (web or REST) mutate it and every read reflects that, so the
		// post-write verification can tell a real write from an ignored request.
		if strings.HasPrefix(r.URL.Path, "/api.php/v1/") {
			if r.URL.Path == "/api.php/v1/tasks" {
				// Create read-back: the store has no "wait" task until the POST
				// below files one, so a create that never landed cannot be
				// mistaken for success.
				tasks := []any{}
				for _, st := range fakeTaskState {
					if st["deleted"] != "1" {
						tasks = append(tasks, st)
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "total": len(tasks), "limit": 100, "tasks": tasks})
				return
			}
			id := ""
			if m2 := restTaskIDRegex.FindStringSubmatch(r.URL.Path); len(m2) == 2 {
				id = m2[1]
			}
			state := fakeTaskState[id]
			switch {
			case strings.HasSuffix(r.URL.Path, "/finish") && r.Method == http.MethodPost:
				if state == nil {
					state = fakeTaskState["101"]
				}
				_ = r.ParseForm()
				state["status"] = "done"
				if v := r.FormValue("realStarted"); v != "" {
					state["realStarted"] = v
				}
				if v := r.FormValue("finishedDate"); v != "" {
					state["finishedDate"] = v
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			case id != "" && strings.HasSuffix(r.URL.Path, "/actions"):
				_ = json.NewEncoder(w).Encode(map[string]any{"actions": []any{}})
			case id != "" && r.Method == http.MethodGet:
				if state == nil || state["deleted"] == "1" {
					http.Error(w, `{"error":"task not found"}`, http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(state)
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/109/tasks"):
				tasks := []any{}
				for _, st := range fakeTaskState {
					if st["deleted"] != "1" {
						tasks = append(tasks, st)
					}
				}
				_ = json.NewEncoder(w).Encode(tasks)
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/109"):
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 109, "name": "Sprint 1", "status": "doing"})
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/projects/"):
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{})
			}
			return
		}

		switch {
		case m == "api" && f == "getSessionID":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data":   `{"sessionName":"zentaosid","sessionID":"task-sess-1","rand":"task-rand-1"}`,
			})
		case m == "user" && f == "login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"user":   map[string]any{"id": "1", "account": "admin"},
			})
		case (m == "execution" || m == "project" || m == "task") && f == "task":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `[{"id":"101","name":"Task 1"}]`})
		case m == "task" && f == "view":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `{"id":"101","name":"Task 1"}`})
		case m == "task" && f == "create":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `{"projects":[]}`})
			} else {
				_ = r.ParseForm()
				fakeTaskState["102"] = map[string]any{"id": 102, "name": r.FormValue("name"), "status": "wait", "execution": 109}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "message": "created"})
			}
		case m == "task" && f == "finish":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `{"task":{"id":"101"}}`})
			} else {
				_ = r.ParseForm()
				if st := fakeTaskState["101"]; st != nil {
					st["status"] = "done"
					if v := r.FormValue("realStarted"); v != "" {
						st["realStarted"] = v
					}
					if v := r.FormValue("finishedDate"); v != "" {
						st["finishedDate"] = v
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "message": "finished"})
			}
		case m == "task" && (f == "edit" || f == "start" || f == "pause" || f == "restart" || f == "close" || f == "cancel" || f == "activate" || f == "assign" || f == "delete"):
			_ = r.ParseForm()
			if st := fakeTaskState["101"]; st != nil {
				if next, ok := fakeLifecycleStatus[f]; ok {
					st["status"] = next
				}
				if f == "assign" {
					st["assignedTo"] = r.FormValue("assignedTo")
				}
				if f == "delete" {
					st["deleted"] = "1"
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "message": "ok"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `{}`})
		}
	}))
	defer server.Close()

	// Initial auth login
	flagOpts = config.Options{}
	buf := new(bytes.Buffer)
	RootCmd.SetOut(buf)
	RootCmd.SetErr(buf)
	RootCmd.SetArgs([]string{"auth", "login", "-u", server.URL, "-a", "admin", "-p", "123456", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("auth login failed: %v", err)
	}

	tests := []struct {
		name      string
		args      []string
		expectErr bool
	}{
		// Validation errors (missing required flags)
		{"list missing project", []string{"task", "list"}, true},
		{"view missing id", []string{"task", "view"}, true},
		{"params missing project", []string{"task", "params"}, true},
		{"create missing project", []string{"task", "create", "--name", "Task 1"}, true},
		{"create missing name", []string{"task", "create", "--project", "109"}, true},
		{"edit missing id", []string{"task", "edit", "--name", "Updated"}, true},
		{"start missing id", []string{"task", "start"}, true},
		{"pause missing id", []string{"task", "pause"}, true},
		{"restart missing id", []string{"task", "restart"}, true},
		{"finish missing id", []string{"task", "finish"}, true},
		{"finish-params missing id", []string{"task", "finish-params"}, true},
		{"close missing id", []string{"task", "close"}, true},
		{"cancel missing id", []string{"task", "cancel"}, true},
		{"activate missing id", []string{"task", "activate"}, true},
		{"assign missing id", []string{"task", "assign", "--assigned-to", "dev"}, true},
		{"assign missing assigned-to", []string{"task", "assign", "--id", "101"}, true},
		{"delete missing id", []string{"task", "delete"}, true},

		// Execution tests for all 15 subcommands
		{"list success", []string{"task", "list", "--project", "109", "--status", "doing", "--limit", "10", "--page", "1", "-o", "json"}, false},
		{"view success", []string{"task", "view", "--id", "101", "-o", "json"}, false},
		{"params success", []string{"task", "params", "--project", "109", "-o", "json"}, false},
		{"create full", []string{"task", "create", "--project", "109", "--name", "Dev API", "--type", "devel", "--pri", "2", "--estimate", "4.0", "--assigned-to", "admin", "--desc", "detail", "--keywords", "api,jwt", "--mailto", "dev1", "--deadline", "2026-09-01", "--est-started", "2026-08-30", "-o", "json"}, false},
		{"edit full", []string{"task", "edit", "--id", "101", "--name", "Dev API V2", "--keywords", "api,v2", "--comment", "update", "-o", "json"}, false},
		{"start full", []string{"task", "start", "--id", "101", "--real-started", "2026-08-28 09:00:00", "-o", "json"}, false},
		{"pause success", []string{"task", "pause", "--id", "101", "--comment", "pause", "-o", "json"}, false},
		{"restart success", []string{"task", "restart", "--id", "101", "--comment", "restart", "-o", "json"}, false},
		{"finish-params success", []string{"task", "finish-params", "--id", "101", "-o", "json"}, false},
		{"finish success", []string{"task", "finish", "--id", "101", "--real", "3.0", "--comment", "done", "-o", "json"}, false},
		{"close success", []string{"task", "close", "--id", "101", "-o", "json"}, false},
		{"cancel success", []string{"task", "cancel", "--id", "101", "--comment", "cancel", "-o", "json"}, false},
		{"activate success", []string{"task", "activate", "--id", "101", "-o", "json"}, false},
		{"assign success", []string{"task", "assign", "--id", "101", "--assigned-to", "admin", "-o", "json"}, false},
		{"delete success", []string{"task", "delete", "--id", "101", "--project", "109", "-o", "json"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetTaskFlags()
			buf.Reset()
			flagOpts = config.Options{}
			RootCmd.SetArgs(tt.args)

			err := RootCmd.Execute()
			if tt.expectErr {
				if err == nil {
					t.Fatalf("expected validation error for %v, got nil", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error executing %v: %v\nOutput: %s", tt.args, err, buf.String())
			}

			var resp map[string]any
			if err := json.Unmarshal(buf.Bytes(), &resp); err != nil || resp["ok"] != true {
				t.Fatalf("expected ok=true response for %v, got: %s", tt.args, buf.String())
			}
		})
	}
}

func TestTaskCreate_LeftFieldAndAlertError(t *testing.T) {
	fakeTaskState = map[string]map[string]any{
		"101": {"id": 101, "name": "Task 1", "status": "wait", "execution": 101},
	}
	t.Cleanup(func() { fakeTaskState = nil })

	t.Setenv("HOME", t.TempDir())
	t.Setenv("ZENTAO_NO_KEYRING", "1")

	var lastReceivedLeft string
	var lastReceivedEstimate string
	var returnAlert bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Query().Get("m")
		f := r.URL.Query().Get("f")

		// v1 REST surface. The fake task is stateful: project/execution
		// resolution, post-write verification read-back, and the finish
		// endpoint all go through it, so a fake reply cannot pretend a
		// lifecycle call worked when the server ignored it.
		if strings.HasPrefix(r.URL.Path, "/api.php/v1/") {
			id := ""
			if m := restTaskIDRegex.FindStringSubmatch(r.URL.Path); len(m) == 2 {
				id = m[1]
			}
			state := fakeTaskState[id]
			if state == nil {
				state = map[string]any{"id": 101, "name": "Task 1", "status": "done", "execution": 109}
				fakeTaskState[id] = state
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/finish") && r.Method == http.MethodPost:
				_ = r.ParseForm()
				state["status"] = "done"
				if v := r.FormValue("realStarted"); v != "" {
					state["realStarted"] = v
				}
				if v := r.FormValue("finishedDate"); v != "" {
					state["finishedDate"] = v
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			case id != "" && r.Method == http.MethodGet:
				_ = json.NewEncoder(w).Encode(state)
			case strings.HasSuffix(r.URL.Path, "/actions"):
				_ = json.NewEncoder(w).Encode(map[string]any{"actions": []any{}})
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/tasks"):
				_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "total": 1, "limit": 100, "tasks": []any{state}})
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/101/tasks"), strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/109/tasks"):
				_ = json.NewEncoder(w).Encode([]any{state})
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/101"), strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/109"):
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 101, "name": "Sprint 1", "status": "doing"})
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/projects/"):
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{})
			}
			return
		}

		switch {
		case m == "api" && f == "getSessionID":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data":   `{"sessionName":"zentaosid","sessionID":"task-sess-2","rand":"task-rand-2"}`,
			})
		case m == "user" && f == "login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"user":   map[string]any{"id": "1", "account": "admin"},
			})
		case m == "task" && f == "create" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			lastReceivedLeft = r.FormValue("left")
			lastReceivedEstimate = r.FormValue("estimate")

			if returnAlert {
				w.Write([]byte("<script>window.alert('『预计剩余』应当是数字，可以是小数。')</script>"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "message": "created"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `{}`})
		}
	}))
	defer server.Close()

	// 1. Login
	flagOpts = config.Options{}
	buf := new(bytes.Buffer)
	RootCmd.SetOut(buf)
	RootCmd.SetErr(buf)
	RootCmd.SetArgs([]string{"auth", "login", "-u", server.URL, "-a", "admin", "-p", "123456", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("auth login failed: %v", err)
	}

	// 2. Create task with explicit --estimate only -> left should default to estimate value
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	RootCmd.SetArgs([]string{"task", "create", "--project", "101", "--name", "Auto Left Task", "--estimate", "3.5", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("task create with estimate failed: %v", err)
	}
	if lastReceivedEstimate != "3.5" || lastReceivedLeft != "3.5" {
		t.Errorf("expected estimate=3.5 and left=3.5, got estimate=%s, left=%s", lastReceivedEstimate, lastReceivedLeft)
	}

	// 3. Create task with explicit --left override
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	RootCmd.SetArgs([]string{"task", "create", "--project", "101", "--name", "Custom Left Task", "--estimate", "5.0", "--left", "2.5", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("task create with explicit left failed: %v", err)
	}
	if lastReceivedEstimate != "5.0" || lastReceivedLeft != "2.5" {
		t.Errorf("expected estimate=5.0 and left=2.5, got estimate=%s, left=%s", lastReceivedEstimate, lastReceivedLeft)
	}

	// 4. Server returns JS alert -> CLI should return cleanly parsed error message without hanging
	returnAlert = true
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	RootCmd.SetArgs([]string{"task", "create", "--project", "101", "--name", "Alert Task", "-o", "json"})
	err := RootCmd.Execute()
	if err == nil {
		t.Fatalf("expected error on alert response, got nil")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("『预计剩余』应当是数字，可以是小数。")) {
		t.Errorf("expected error message to contain parsed alert, got: %v", err)
	}
}

func TestTaskDefects_ViewFallback_AssignedToFilter_EditKeepTimes_FinishPastDate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ZENTAO_NO_KEYRING", "1")

	state := map[string]any{
		"id":           101,
		"name":         "Parent Task",
		"status":       "done",
		"type":         "devel",
		"execution":    109,
		"keywords":     "5",
		"assignedTo":   map[string]any{"id": 1, "account": "huanghao", "realname": "黄浩"},
		"realStarted":  "2026-09-21 09:00:00",
		"finishedDate": "2026-09-21 18:36:45",
		"consumed":     4.0,
		"estimate":     4.0,
		"left":         0.0,
	}
	var lastEditKeywords string
	var editSentKeywords bool
	var lastRestFinishBody map[string]string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Query().Get("m")
		f := r.URL.Query().Get("f")

		if strings.HasPrefix(r.URL.Path, "/api.php/v1/") {
			switch {
			case r.URL.Path == "/api.php/v1/tasks/101/finish" && r.Method == http.MethodPost:
				_ = json.NewDecoder(r.Body).Decode(&lastRestFinishBody)
				state["status"] = "done"
				if v := lastRestFinishBody["realStarted"]; v != "" {
					state["realStarted"] = v
				}
				if v := lastRestFinishBody["finishedDate"]; v != "" {
					state["finishedDate"] = v
				}
				_ = json.NewEncoder(w).Encode(state)
			case r.URL.Path == "/api.php/v1/tasks/101" && r.Method == http.MethodGet:
				_ = json.NewEncoder(w).Encode(state)
			case strings.HasPrefix(r.URL.Path, "/api.php/v1/executions/109"):
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 109, "name": "Sprint 1", "status": "doing"})
			default:
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			}
			return
		}

		switch {
		case m == "api" && f == "getSessionID":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data":   `{"sessionName":"zentaosid","sessionID":"def-sess","rand":"def-rand"}`,
			})
		case m == "user" && f == "login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"user":   map[string]any{"id": "1", "account": "admin"},
			})
		case m == "task" && f == "view":
			// Simulate ZenTao bug: task/view returns execution/lookup dicts instead of task object
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data":   `{"executions":{"109":"Sprint 1"},"users":{"huanghao":"黄浩"}}`,
			})
		case (m == "execution" || m == "project" || m == "task") && f == "task":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data": `{"tasks":{
					"101":{"id":101,"name":"Mine","assignedTo":{"id":1,"account":"huanghao","realname":"黄浩"},"deleted":"0"},
					"102":{"id":102,"name":"Other","assignedTo":{"id":2,"account":"other","realname":"Other"},"deleted":"0"}
				}}`,
			})
		case m == "task" && f == "edit":
			_ = r.ParseForm()
			_, editSentKeywords = r.PostForm["keywords"]
			lastEditKeywords = r.FormValue("keywords")
			state["keywords"] = lastEditKeywords
			// Simulate ZenTao edit bug: clobbers finishedDate and clears realStarted
			state["finishedDate"] = "2026-12-09 14:00:00"
			state["realStarted"] = ""
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "message": "saved"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": `{}`})
		}
	}))
	defer server.Close()

	flagOpts = config.Options{}
	buf := new(bytes.Buffer)
	RootCmd.SetOut(buf)
	RootCmd.SetErr(buf)
	RootCmd.SetArgs([]string{"auth", "login", "-u", server.URL, "-a", "admin", "-p", "123456", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("auth login failed: %v", err)
	}

	// 1. task view falls back to REST when task/view lacks task object
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	RootCmd.SetArgs([]string{"task", "view", "--id", "101", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("task view fallback failed: %v", err)
	}
	var viewResp map[string]any
	if err := json.Unmarshal(buf.Bytes(), &viewResp); err != nil || viewResp["ok"] != true {
		t.Fatalf("unexpected task view output: %s", buf.String())
	}
	viewData, _ := viewResp["data"].(map[string]any)
	if viewData["name"] != "Parent Task" || viewData["status"] != "done" {
		t.Fatalf("expected REST task data, got: %v", viewData)
	}

	// 2. task list --assigned-to filters by assignedTo.account
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	RootCmd.SetArgs([]string{"task", "list", "--execution", "109", "--assigned-to", "huanghao", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("task list --assigned-to failed: %v", err)
	}
	var listResp struct {
		OK   bool `json:"ok"`
		Data struct {
			Count int              `json:"count"`
			Tasks []map[string]any `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(buf.Bytes(), &listResp); err != nil || !listResp.OK {
		t.Fatalf("unexpected task list output: %s", buf.String())
	}
	if listResp.Data.Count != 1 || len(listResp.Data.Tasks) != 1 || listResp.Data.Tasks[0]["name"] != "Mine" {
		t.Fatalf("expected only huanghao's task, got: %+v", listResp.Data)
	}

	// 3. task edit --keywords "" clears keywords AND restores finishedDate/realStarted via REST finish
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	RootCmd.SetArgs([]string{"task", "edit", "--id", "101", "--keywords", "", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("task edit --keywords '' failed: %v", err)
	}
	if !editSentKeywords || lastEditKeywords != "" {
		t.Fatalf("expected empty keywords to be submitted, sent=%v val=%q", editSentKeywords, lastEditKeywords)
	}
	if state["finishedDate"] != "2026-09-21 18:36:45" || state["realStarted"] != "2026-09-21 09:00:00" {
		t.Fatalf("expected times to be restored, got finishedDate=%v realStarted=%v", state["finishedDate"], state["realStarted"])
	}
	if lastRestFinishBody["currentConsumed"] != "0" {
		t.Fatalf("expected currentConsumed=0 during time restore, got %+v", lastRestFinishBody)
	}

	// 4. task finish --finished-date on a past date sets default realStarted (09:00) and routes done task to REST
	resetTaskFlags()
	buf.Reset()
	flagOpts = config.Options{}
	state["realStarted"] = ""
	RootCmd.SetArgs([]string{"task", "finish", "--id", "101", "--real", "0", "--finished-date", "2026-09-20 18:00:00", "-o", "json"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("task finish past date failed: %v", err)
	}
	if lastRestFinishBody["realStarted"] != "2026-09-20 09:00:00" || lastRestFinishBody["finishedDate"] != "2026-09-20 18:00:00" {
		t.Fatalf("expected REST finish with 09:00 realStarted, got %+v", lastRestFinishBody)
	}
}
