package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/windosx/zentao-cli/pkg/zentao"
)

// skipVerify disables the read-back check that lifecycle commands run after a
// write. Set by the persistent --no-verify flag.
var skipVerify bool

// addNote attaches an operator-facing note to the current command result.
// JSON output puts it in meta.notes; text/table output prints it to stderr.
func addNote(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	msg = strings.TrimSuffix(msg, "。")
	if printer == nil {
		return
	}
	printer.Notes = append(printer.Notes, msg)
}

func formatHours(v float64) string {
	if v == 0 {
		return ""
	}
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
	return s
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func splitCSV(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func jsonStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	case bool:
		return fmt.Sprintf("%v", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func jsonInt64(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		var n int64
		if _, err := fmt.Sscanf(t, "%d", &n); err == nil {
			return n
		}
	}
	return 0
}

// lifecycleExpectation maps a lifecycle action to the task status it must end in.
var lifecycleExpectation = map[string][]string{
	"start":    {"doing"},
	"pause":    {"pause"},
	"restart":  {"doing"},
	"finish":   {"done"},
	"close":    {"closed"},
	"cancel":   {"cancel"},
	"activate": {"wait", "doing"},
	"restore":  {"wait", "doing", "pause", "done", "cancel", "closed"},
	"assign":   {"wait", "doing", "pause", "done", "cancel", "closed"},
}

var lifecyclePrerequisite = map[string]string{
	"start":    "start 仅适用于 wait 任务；禅道不允许重复启动，doing 任务续记工时请用 task edit --consumed <累计值>",
	"pause":    "pause 仅适用于 doing 任务",
	"restart":  "restart 适用于 pause/cancel/closed 任务",
	"finish":   "finish 适用于 wait/doing/pause 任务，或已 done 任务的时间修复",
	"close":    "close 适用于 done/cancel 任务",
	"cancel":   "cancel 适用于未关闭的任务",
	"activate": "activate 仅适用于 closed/cancel 任务",
	"restore":  "restore 仅适用于回收站中的任务",
}

// readTaskState returns the current server-side state of a task, or nil when it
// cannot be read (verification is then skipped rather than guessed).
func readTaskState(ctx context.Context, taskID string) *zentao.TaskState {
	st, err := client.GetTaskState(ctx, taskID)
	if err != nil {
		return nil
	}
	return st
}

// verifyLifecycle re-reads the task after a write action and fails when ZenTao
// accepted the request but did not apply it. ZenTao's web endpoints answer with
// a re-rendered form instead of an error whenever a state precondition is
// unmet, so an HTTP 200 does not mean the action happened.
func verifyLifecycle(ctx context.Context, taskID, action string) (*zentao.TaskState, error) {
	if skipVerify {
		return nil, nil
	}
	st := readTaskState(ctx, taskID)
	if st == nil {
		addNote("无法回读任务 %s 的状态，%s 的结果未经服务端校验", taskID, action)
		return nil, nil
	}
	want, ok := lifecycleExpectation[action]
	if !ok {
		return st, nil
	}
	for _, s := range want {
		if st.Status == s {
			return st, nil
		}
	}
	hint := lifecyclePrerequisite[action]
	if hint == "" {
		return st, fmt.Errorf("%s 未生效：任务 %s 状态仍为 %q，期望 %s", action, taskID, st.Status, strings.Join(want, "/"))
	}
	return st, fmt.Errorf("%s 未生效：任务 %s 状态仍为 %q，期望 %s。%s", action, taskID, st.Status, strings.Join(want, "/"), hint)
}

// lifecycleResult is the payload returned by a verified lifecycle action.
func lifecycleResult(st *zentao.TaskState, data json.RawMessage) any {
	if st == nil {
		return data
	}
	return taskSnapshot(st)
}

func taskSnapshot(st *zentao.TaskState) map[string]any {
	if st == nil {
		return nil
	}
	return map[string]any{
		"id":           st.ID,
		"name":         st.Name,
		"status":       st.Status,
		"execution":    st.Execution,
		"project":      st.Project,
		"assignedTo":   st.AssignedTo,
		"keywords":     st.Keywords,
		"realStarted":  st.RealStarted,
		"finishedDate": st.FinishedDate,
		"consumed":     st.Consumed,
		"left":         st.Left,
		"estimate":     st.Estimate,
	}
}

// resolveExecutionArg accepts either a project ID or an execution/sprint ID and
// returns the execution ID ZenTao's task endpoints actually need. ZenTao's task
// create/list/edit forms are execution-scoped: passing a project ID yields
// 「您无权访问该迭代」.
//
// Project IDs and execution IDs are numbered independently and frequently
// collide (project 58 and execution 58 both exist), so a bare number is resolved
// as a project FIRST and only treated as an execution when no such project
// exists. Callers that know they hold an execution ID should use
// resolveTaskScope, which skips the lookup for --execution/--iteration.
func resolveExecutionArg(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("需要项目 ID 或执行/迭代 ID")
	}
	if _, err := strconv.ParseInt(raw, 10, 64); err != nil {
		return "", fmt.Errorf("需要数字 ID（收到 %q）；用 `zentao project list` / `zentao execution list --project <id>` 查询", raw)
	}

	if client.ProjectExists(ctx, raw) {
		executions, err := listProjectExecutions(ctx, raw)
		if err != nil {
			return "", err
		}
		if len(executions) == 0 {
			return "", fmt.Errorf("项目 %s 下没有迭代；先用 `zentao execution create --project %s` 创建", raw, raw)
		}
		var doing []executionBrief
		for _, e := range executions {
			if e.Status == "doing" {
				doing = append(doing, e)
			}
		}
		switch {
		case len(doing) == 1:
			addNote("--project %s 是项目 ID，已解析为进行中的迭代 %s(%d)", raw, doing[0].Name, doing[0].ID)
			return fmt.Sprintf("%d", doing[0].ID), nil
		case len(doing) > 1:
			return "", fmt.Errorf("项目 %s 下有多个进行中的迭代：%s。请直接传迭代 ID（或用 --execution）", raw, describeExecutions(doing))
		default:
			newest := executions[0]
			addNote("项目 %s 没有进行中的迭代，已使用最近的迭代 %s(%d)", raw, newest.Name, newest.ID)
			return fmt.Sprintf("%d", newest.ID), nil
		}
	}

	if client.ExecutionExists(ctx, raw) {
		return raw, nil
	}
	return "", fmt.Errorf("ID %s 既不是项目也不是执行/迭代（用 `zentao project list` 或 `zentao execution list --project <id>` 查询）", raw)
}

// resolveTaskScope resolves the scope flag of a task command. --execution and
// --iteration are taken literally (the caller said "this is an execution");
// --project is resolved project-first.
func resolveTaskScope(ctx context.Context, cmd *cobra.Command, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("--project 是必填参数（项目 ID 或执行/迭代 ID）")
	}
	for _, name := range []string{"execution", "iteration"} {
		if flag := cmd.Flags().Lookup(name); flag != nil && cmd.Flags().Changed(name) {
			return value, nil
		}
	}
	return resolveExecutionArg(ctx, value)
}

type executionBrief struct {
	ID     int64
	Name   string
	Status string
}

func describeExecutions(list []executionBrief) string {
	parts := make([]string, 0, len(list))
	for _, e := range list {
		parts = append(parts, fmt.Sprintf("%s(%d,%s)", e.Name, e.ID, e.Status))
	}
	return strings.Join(parts, ", ")
}

func listProjectExecutions(ctx context.Context, projectID string) ([]executionBrief, error) {
	raw, err := client.ExecutionList(ctx, zentao.Params{"projectID": {projectID}, "status": {"all"}})
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil
	}
	if data, ok := payload["data"].(map[string]any); ok {
		payload = data
	}
	out := []executionBrief{}
	for _, key := range []string{"executions", "executionStats", "projectStats"} {
		if items := collectExecutionBriefs(payload[key]); len(items) > 0 {
			out = append(out, items...)
		}
	}
	sortExecutionsByIDDesc(out)
	return out, nil
}

func collectExecutionBriefs(v any) []executionBrief {
	out := []executionBrief{}
	switch t := v.(type) {
	case []any:
		for _, item := range t {
			if e, ok := executionFromMap(item); ok {
				out = append(out, e)
			}
		}
	case map[string]any:
		for _, item := range t {
			if e, ok := executionFromMap(item); ok {
				out = append(out, e)
			}
		}
	}
	return out
}

func executionFromMap(v any) (executionBrief, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return executionBrief{}, false
	}
	e := executionBrief{ID: jsonInt64(m["id"]), Name: jsonStr(m["name"]), Status: jsonStr(m["status"])}
	if e.ID == 0 {
		if nested, ok := m["execution"].(map[string]any); ok {
			e.ID = jsonInt64(nested["id"])
			e.Name = jsonStr(nested["name"])
			e.Status = jsonStr(nested["status"])
		}
	}
	if e.ID == 0 {
		return executionBrief{}, false
	}
	return e, true
}

func sortExecutionsByIDDesc(list []executionBrief) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].ID > list[j].ID })
}

// payloadCarriesTask reports whether a task/view payload actually contains the
// requested task object. ZenTao's legacy task/view JSON sometimes returns only
// lookup dicts (users/executions/...), which the old CLI printed as the task.
func payloadCarriesTask(raw json.RawMessage, id string) bool {
	if len(raw) == 0 {
		return false
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false
	}
	for _, candidate := range []any{payload, payload["data"]} {
		m, ok := candidate.(map[string]any)
		if !ok {
			continue
		}
		task, ok := m["task"].(map[string]any)
		if !ok || task == nil {
			continue
		}
		taskID := jsonInt64(task["id"])
		if id != "" && taskID != 0 && fmt.Sprint(taskID) != id {
			continue
		}
		if jsonStr(task["name"]) == "" && taskID == 0 {
			continue
		}
		return true
	}
	return false
}

// payloadMessage extracts the human message a ZenTao write action returns
// ("保存成功" / "Failed to save task.") for the result envelope.
func payloadMessage(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.Trim(s, `"`)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil {
		for _, key := range []string{"message", "msg"} {
			if v, ok := obj[key]; ok {
				return jsonStr(v)
			}
		}
	}
	return ""
}

// needsTimeRestore returns a human-readable reason when task/edit destroyed the
// task's time fields, or "" when they survived.
func needsTimeRestore(before, after *zentao.TaskState) string {
	if before == nil || after == nil {
		return ""
	}
	reasons := []string{}
	if before.FinishedDate != "" && after.FinishedDate != before.FinishedDate {
		reasons = append(reasons, "finishedDate")
	}
	if before.RealStarted != "" && after.RealStarted == "" {
		reasons = append(reasons, "realStarted")
	}
	if len(reasons) == 0 {
		return ""
	}
	return strings.Join(reasons, "/")
}

// restoreTaskTimes rewrites the time fields task/edit clobbered. Only settled
// tasks can be restored in place (REST finish accepts done tasks); for doing
// tasks there is no channel that preserves realStarted, so the caller has to
// carry it into the eventual finish.
func restoreTaskTimes(ctx context.Context, taskID string, before, after *zentao.TaskState) *zentao.TaskState {
	if before == nil || after == nil {
		return nil
	}
	finished := before.FinishedDate
	if finished == "" {
		finished = after.FinishedDate
	}
	started := before.RealStarted
	if started == "" {
		started = after.RealStarted
	}
	if finished == "" {
		return nil
	}
	if _, err := client.FinishTaskREST(ctx, taskID, zentao.FinishTaskRESTInput{
		CurrentConsumed: "0",
		RealStarted:     started,
		FinishedDate:    finished,
	}); err != nil {
		return nil
	}
	restored := readTaskState(ctx, taskID)
	if restored == nil {
		return nil
	}
	if !sameServerTime(restored.FinishedDate, finished) {
		return nil
	}
	return restored
}

// defaultRealStarted picks an actual-start time for a finish action: 09:00 on the
// day the task was finished (one hour before the finish time when that is
// earlier), so the server never rejects 「实际完成不能小于实际开始」.
func defaultRealStarted(finishedDate string, now time.Time) string {
	base, ok := zentao.ParseServerTime(finishedDate)
	if !ok {
		return time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, now.Location()).Format("2006-01-02 15:04:05")
	}
	day := time.Date(base.Year(), base.Month(), base.Day(), 9, 0, 0, 0, base.Location())
	if !day.Before(base) {
		day = adjustStartFor(base)
	}
	return day.Format("2006-01-02 15:04:05")
}

// adjustRealStarted moves a start time earlier than the finish time, staying
// inside the same day when possible.
func adjustRealStarted(start, end time.Time) string {
	_ = start
	return adjustStartFor(end).Format("2006-01-02 15:04:05")
}

func adjustStartFor(end time.Time) time.Time {
	adjusted := end.Add(-time.Hour)
	if adjusted.Before(dayStart(end)) {
		adjusted = dayStart(end)
	}
	return adjusted
}

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func sameServerTime(a, b string) bool {
	ta, okA := zentao.ParseServerTime(a)
	tb, okB := zentao.ParseServerTime(b)
	if !okA || !okB {
		return strings.TrimSpace(a) == strings.TrimSpace(b)
	}
	return ta.Equal(tb)
}

// preserveUnsetEditFields fills the fields task/edit requires on every submit but
// that TaskState does not carry (desc/module/story/pri/deadline/estStarted),
// reading them from the legacy task/view payload.
func preserveUnsetEditFields(cmd *cobra.Command, raw json.RawMessage) {
	var view struct {
		Task struct {
			Desc       string `json:"desc"`
			Pri        any    `json:"pri"`
			Module     any    `json:"module"`
			Story      any    `json:"story"`
			Mailto     any    `json:"mailto"`
			Deadline   any    `json:"deadline"`
			EstStarted any    `json:"estStarted"`
		} `json:"task"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		return
	}
	t := view.Task
	if t.Desc == "" && t.Pri == nil && t.Module == nil {
		return // task/view did not return the task object
	}
	str := func(v any) string {
		s := jsonStr(v)
		if s == "<nil>" || s == "null" || s == "0000-00-00" || s == "0000-00-00 00:00:00" {
			return ""
		}
		return s
	}
	if !cmd.Flags().Changed("desc") && t.Desc != "" {
		taskDesc = t.Desc
	}
	if !cmd.Flags().Changed("pri") {
		taskPri = str(t.Pri)
	}
	if !cmd.Flags().Changed("module") {
		taskModuleID = str(t.Module)
	}
	if !cmd.Flags().Changed("story") {
		taskStoryID = str(t.Story)
	}
	if !cmd.Flags().Changed("mailto") {
		taskMailto = str(t.Mailto)
	}
	if !cmd.Flags().Changed("deadline") {
		taskDeadline = str(t.Deadline)
	}
	if !cmd.Flags().Changed("est-started") {
		taskEstStarted = str(t.EstStarted)
	}
}

// findCreatedTask resolves the ID of a freshly created task by reading the
// execution's task list back (ZenTao's create endpoint only answers "保存成功").
func findCreatedTask(ctx context.Context, executionID, name string) *zentao.TaskState {
	raw, err := client.ExecutionTasksREST(ctx, executionID)
	if err != nil {
		return nil
	}
	var items []map[string]any
	var payload struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil && len(payload.Tasks) > 0 {
		items = payload.Tasks
	} else if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}

	var best *zentao.TaskState
	for _, item := range items {
		if jsonStr(item["name"]) != name {
			continue
		}
		st := zentao.ParseTaskState(item)
		if st == nil {
			continue
		}
		if best == nil || st.ID > best.ID {
			best = st
		}
	}
	return best
}

// normalizeTaskListPayload turns ZenTao's map-keyed task collections into a plain
// array. In --format json the payloads keep `tasks` as an object keyed by ID with
// `deleted: "0"` strings, which forces every caller through
// `to_entries | map(.value)` and turns a plain truthiness test into a silent
// no-op filter.
func normalizeTaskListPayload(raw json.RawMessage, includeDeleted bool) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var direct []any
	if err := json.Unmarshal(raw, &direct); err == nil {
		return mustMarshal(map[string]any{"tasks": filterDeletedTasks(direct, includeDeleted), "count": len(filterDeletedTasks(direct, includeDeleted))}), nil
	}

	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return raw, nil
	}

	tasksRaw, ok := wrapper["tasks"]
	if !ok {
		tasksRaw, ok = wrapper["taskStats"]
	}
	if !ok {
		tasksRaw, ok = wrapper["executionStats"]
	}
	if !ok {
		return raw, nil
	}

	var asArray []any
	if err := json.Unmarshal(tasksRaw, &asArray); err == nil {
		if _, hasCount := wrapper["count"]; !hasCount {
			wrapper["count"] = mustMarshal(len(asArray))
		}
		return mustMarshal(wrapper), nil
	}

	var asMap map[string]any
	if err := json.Unmarshal(tasksRaw, &asMap); err != nil {
		return raw, nil
	}

	tasks := make([]any, 0, len(asMap))
	for _, v := range asMap {
		task, ok := v.(map[string]any)
		if !ok {
			continue
		}
		tasks = append(tasks, task)
	}
	tasks = filterDeletedTasks(tasks, includeDeleted)
	sortTasksByIDDesc(tasks)
	wrapper["tasks"] = mustMarshal(tasks)
	wrapper["count"] = mustMarshal(len(tasks))
	return mustMarshal(wrapper), nil
}

func filterDeletedTasks(tasks []any, includeDeleted bool) []any {
	if includeDeleted {
		return tasks
	}
	filtered := make([]any, 0, len(tasks))
	for _, t := range tasks {
		if m, ok := t.(map[string]any); ok && isDeletedFlag(m["deleted"]) {
			continue
		}
		filtered = append(filtered, t)
	}
	return filtered
}

func sortTasksByIDDesc(tasks []any) {
	ids := make([]int64, len(tasks))
	for i, t := range tasks {
		if m, ok := t.(map[string]any); ok {
			ids[i] = jsonInt64(m["id"])
		}
	}
	sort.SliceStable(tasks, func(i, j int) bool { return ids[i] > ids[j] })
}

func mustMarshal(v any) json.RawMessage {
	out, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return out
}

func filterTasksByAssignedTo(raw json.RawMessage, account string) (json.RawMessage, error) {
	account = strings.TrimSpace(account)
	if account == "" || len(raw) == 0 {
		return raw, nil
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return raw, nil
	}
	tasksRaw, ok := wrapper["tasks"]
	if !ok {
		return raw, nil
	}
	var tasks []any
	if err := json.Unmarshal(tasksRaw, &tasks); err != nil {
		return raw, nil
	}
	filtered := make([]any, 0, len(tasks))
	for _, t := range tasks {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}
		if taskAssignedAccount(m["assignedTo"]) == account {
			filtered = append(filtered, t)
		}
	}
	wrapper["tasks"] = mustMarshal(filtered)
	wrapper["count"] = mustMarshal(len(filtered))
	return mustMarshal(wrapper), nil
}

func taskAssignedAccount(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		return strings.TrimSpace(jsonStr(t["account"]))
	default:
		return ""
	}
}

func isDeletedFlag(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		return t != "" && t != "0"
	default:
		return false
	}
}
