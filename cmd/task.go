package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/windosx/zentao-cli/pkg/zentao"
)

var taskCmd = &cobra.Command{
	Use:   "task",
	Short: "管理禅道任务",
	Long:  "查询项目/执行下的任务列表、查看任务详情、获取元数据、创建、编辑或执行生命周期操作（开始、暂停、重启、完成、关闭、取消、激活、指派、删除）。",
}

var (
	taskProjectID      string
	taskExecutionID    string
	taskParentID       string
	taskID             string
	taskStatus         string
	taskOrderBy        string
	taskName           string
	taskType           string
	taskPri            string
	taskEstimate       string
	taskLeft           string
	taskConsumed       string
	taskAssignedTo     string
	taskDesc           string
	taskModuleID       string
	taskStoryID        string
	taskKeywords       string
	taskMailto         string
	taskDeadline       string
	taskEstStarted     string
	taskRealStarted    string
	taskReal           string
	taskComment        string
	taskFinishedDate   string
	taskWithActions    bool
	taskIncludeDeleted bool
	taskViaREST        string
	taskKeepTimes      bool
	taskAdjustTimes    bool
)

var taskListCmd = &cobra.Command{
	Use:   "list",
	Short: "查询指定项目/执行的任务列表（支持按状态与指派人筛选）",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskProjectID == "" {
			return fmt.Errorf("--project 是必填参数（传入项目 ID 或执行/迭代 ID）")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		execID, err := resolveTaskScope(ctx, cmd, taskProjectID)
		if err != nil {
			return err
		}

		params := zentao.Params{
			"executionID": {execID},
			"projectID":   {execID},
			"project":     {execID},
		}
		if taskStatus != "" {
			params.Set("status", taskStatus)
		} else if !cmd.Flags().Changed("status") {
			params.Set("status", "all")
		}
		if taskOrderBy != "" {
			params.Set("orderBy", taskOrderBy)
		}
		if err := applyPagination(cmd, params); err != nil {
			return err
		}

		data, err := client.TaskList(ctx, params)
		if err != nil {
			return err
		}
		normalized, err := normalizeTaskListPayload(data, taskIncludeDeleted)
		if err != nil {
			return err
		}
		if taskAssignedTo != "" {
			normalized, err = filterTasksByAssignedTo(normalized, taskAssignedTo)
			if err != nil {
				return err
			}
		}
		return printer.Success(normalized)
	},
}

var taskViewCmd = &cobra.Command{
	Use:   "view",
	Short: "查看指定任务的详细信息",
	Long: `查看指定任务的详细信息。

默认读取网页端 task/view 接口；当该接口没有返回所请求的任务对象时自动改用
REST 接口 GET /api.php/v1/tasks/{id}。--with-actions 直接走 REST 接口并返回
actions[]（含 history[] 字段级改动记录），用于排查谁在什么时候改了哪个字段。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		if taskWithActions {
			raw, err := client.TaskDetailREST(ctx, taskID)
			if err != nil {
				return err
			}
			return printer.Success(raw)
		}

		data, webErr := client.TaskView(ctx, taskID)
		if webErr == nil && payloadCarriesTask(data, taskID) {
			return printer.SuccessEntity(data, "task")
		}

		raw, restErr := client.TaskDetailREST(ctx, taskID)
		if restErr != nil {
			if webErr != nil {
				return webErr
			}
			return restErr
		}
		if webErr == nil {
			addNote("task/view 未返回任务 %s 的对象，已改用 REST /tasks/%s", taskID, taskID)
		}
		return printer.Success(raw)
	},
}

var taskParamsCmd = &cobra.Command{
	Use:   "params",
	Short: "获取指定项目下创建任务所需的元数据与字典（模块、指派人列表等）",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskProjectID == "" {
			return fmt.Errorf("--project 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		execID, err := resolveTaskScope(ctx, cmd, taskProjectID)
		if err != nil {
			return err
		}

		data, err := client.TaskCreateParams(ctx, execID)
		if err != nil {
			return err
		}
		return printer.Success(data)
	},
}

var taskCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "在指定项目/执行下创建新任务",
	Long: `在指定项目/执行下创建新任务。

--project 既可以传执行/迭代 ID，也可以传项目 ID（后者会自动解析为该项目唯一
进行中的迭代）。创建成功后 data.task 会带上回读到的真实任务 ID 与初始状态，
无需再按「当前迭代最大 ID + 1」猜测。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskProjectID == "" && taskExecutionID == "" {
			return fmt.Errorf("--project 是必填参数")
		}
		if taskName == "" {
			return fmt.Errorf("--name 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		var execID string
		if taskExecutionID != "" {
			resolved, err := resolveTaskScope(ctx, cmd, taskExecutionID)
			if err != nil {
				return err
			}
			execID = resolved
		} else {
			resolved, err := resolveTaskScope(ctx, cmd, taskProjectID)
			if err != nil {
				return err
			}
			execID = resolved
		}

		tType := taskType
		if tType == "" {
			tType = "devel"
		}
		tPri := taskPri
		if tPri == "" {
			tPri = "3"
		}

		params := zentao.Params{
			"project":   {execID},
			"execution": {execID},
			"name":      {taskName},
			"type":      {tType},
			"pri":       {tPri},
		}
		if taskParentID != "" && taskParentID != "0" {
			params.Set("parent", taskParentID)
		}
		if taskEstimate != "" {
			params.Set("estimate", taskEstimate)
		}
		leftVal := taskLeft
		if leftVal == "" && taskEstimate != "" {
			leftVal = taskEstimate
		}
		if leftVal != "" {
			params.Set("left", leftVal)
		}
		if taskAssignedTo != "" {
			params.Set("assignedTo", taskAssignedTo)
		}
		if taskDesc != "" {
			params.Set("desc", taskDesc)
		}
		if taskModuleID != "" {
			params.Set("module", taskModuleID)
		} else {
			params.Set("module", "0")
		}
		if taskStoryID != "" {
			params.Set("story", taskStoryID)
		} else {
			params.Set("story", "0")
		}
		if taskKeywords != "" {
			params.Set("keywords", taskKeywords)
		}
		if taskMailto != "" {
			params.Set("mailto", taskMailto)
		}
		if taskDeadline != "" {
			params.Set("deadline", taskDeadline)
		}
		if taskEstStarted != "" {
			params.Set("estStarted", taskEstStarted)
		}

		data, err := client.TaskCreate(ctx, params)
		if err != nil {
			return err
		}

		result := map[string]any{"message": payloadMessage(data)}
		created := findCreatedTask(ctx, execID, taskName)
		if created != nil {
			result["task"] = taskSnapshot(created)
		} else {
			addNote("任务已提交，但未能回读到它的 ID；请用 `zentao task list --project %s --order-by id_desc` 确认", execID)
		}
		return printer.Success(result)
	},
}

var taskEditCmd = &cobra.Command{
	Use:   "edit",
	Short: "修改指定任务的信息",
	Long: `修改指定任务的信息。

⚠ 禅道 task/edit 是全量表单提交：未提交的 finishedDate/realStarted 会被服务端
重置（已完成任务会被刷成「刚刚完成」，进行中任务的 realStarted 会被清空）。
本命令会先读取任务原值自动回填，写完后回读校验；如果完成时间仍被重置且任务
处于 done/closed，会自动通过 REST finish 接口回补原时间（--keep-times 关闭）。
批量修复历史完成时间请用 ` + "`zentao task repair-times`" + `。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		before := readTaskState(ctx, taskID)
		if before == nil {
			addNote("无法读取任务 %s 的当前状态，字段回填与完成时间保护已跳过", taskID)
		}

		// ZenTao's task/edit action requires full form validation on submit
		// (including execution, type, name, status, assignedTo, estimate, left, consumed).
		// We fetch existing task details to automatically preserve non-updated required fields.
		if before != nil {
			if !cmd.Flags().Changed("name") {
				taskName = before.Name
			}
			if !cmd.Flags().Changed("type") {
				taskType = before.Type
			}
			if !cmd.Flags().Changed("left") {
				taskLeft = formatHours(before.Left)
			}
			if !cmd.Flags().Changed("consumed") {
				taskConsumed = formatHours(before.Consumed)
			}
			if !cmd.Flags().Changed("assigned-to") {
				taskAssignedTo = before.AssignedTo
			}
			if !cmd.Flags().Changed("keywords") {
				taskKeywords = before.Keywords
			}
			if !cmd.Flags().Changed("status") {
				taskStatus = before.Status
			}
			if !cmd.Flags().Changed("execution") && !cmd.Flags().Changed("project") {
				taskExecutionID = fmt.Sprintf("%d", before.Execution)
			}
			if !cmd.Flags().Changed("parent") {
				taskParentID = fmt.Sprintf("%d", before.Parent)
			}
			if !cmd.Flags().Changed("estimate") {
				taskEstimate = formatHours(before.Estimate)
			}
		}

		// Fields task/view returns in full but TaskState does not carry:
		// desc, module, story, mailto, deadline, estStarted, pri.
		if existingData, err := client.TaskView(ctx, taskID); err == nil {
			preserveUnsetEditFields(cmd, existingData)
		}

		params := zentao.Params{}
		exec := taskExecutionID
		if exec == "" {
			exec = taskProjectID
		}
		if exec != "" && cmd.Flags().Changed("project") && !cmd.Flags().Changed("execution") {
			if resolved, rerr := resolveExecutionArg(ctx, exec); rerr == nil {
				exec = resolved
			} else {
				return rerr
			}
		}
		if exec != "" {
			params.Set("execution", exec)
			params.Set("project", exec)
		}
		if taskParentID != "" {
			params.Set("parent", taskParentID)
		}
		if taskName != "" {
			params.Set("name", taskName)
		}
		if taskType != "" {
			params.Set("type", taskType)
		}
		if taskPri != "" {
			params.Set("pri", taskPri)
		}
		if taskEstimate != "" {
			params.Set("estimate", taskEstimate)
		}
		if taskLeft != "" {
			params.Set("left", taskLeft)
		}
		if taskConsumed != "" {
			params.Set("consumed", taskConsumed)
		}
		if taskAssignedTo != "" {
			params.Set("assignedTo", taskAssignedTo)
		}
		if taskDesc != "" || cmd.Flags().Changed("desc") {
			params.Set("desc", taskDesc)
		}
		if taskModuleID != "" {
			params.Set("module", taskModuleID)
		}
		if taskStoryID != "" {
			params.Set("story", taskStoryID)
		}
		if taskKeywords != "" || cmd.Flags().Changed("keywords") {
			params.Set("keywords", taskKeywords)
		}
		if taskMailto != "" || cmd.Flags().Changed("mailto") {
			params.Set("mailto", taskMailto)
		}
		if taskDeadline != "" || cmd.Flags().Changed("deadline") {
			params.Set("deadline", taskDeadline)
		}
		if taskEstStarted != "" || cmd.Flags().Changed("est-started") {
			params.Set("estStarted", taskEstStarted)
		}
		if taskStatus != "" {
			params.Set("status", taskStatus)
		}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskEdit(ctx, taskID, params)
		if err != nil {
			return err
		}

		result := map[string]any{"message": payloadMessage(data)}
		after := readTaskState(ctx, taskID)
		if after != nil {
			result["task"] = taskSnapshot(after)
		}
		if before != nil && after != nil && !taskKeepTimes {
			reason := needsTimeRestore(before, after)
			if reason != "" {
				if restored := restoreTaskTimes(ctx, taskID, before, after); restored != nil {
					result["task"] = taskSnapshot(restored)
					addNote("task/edit 重置了%s（%s → %s），已通过 REST finish 回补为 finishedDate=%s realStarted=%s",
						reason, dash(before.FinishedDate), dash(after.FinishedDate), dash(restored.FinishedDate), dash(restored.RealStarted))
				} else if after.Status == "done" || after.Status == "closed" {
					addNote("⚠ task/edit 重置了%s 且自动回补失败：请执行 zentao task repair-times --id %s --finished-date %q --real-started %q --real 0",
						reason, taskID, before.FinishedDate, before.RealStarted)
				} else {
					addNote("⚠ task/edit 清空了 realStarted（doing 任务无法即时回补）：下次 finish 时用 --real-started %q 带回原值", before.RealStarted)
				}
			}
		}
		return printer.Success(result)
	},
}

var taskStartCmd = &cobra.Command{
	Use:   "start",
	Short: "开始执行任务",
	Long: `开始执行任务（状态 wait → doing）。

禅道不允许重复启动：任务已是 doing 时会直接报错并给出替代命令
（跨日累计工时请用 ` + "`zentao task edit --id <id> --consumed <累计值> --left <剩余>`" + `，
--consumed 是累计值而不是增量）。start 只写入本次工时，不会重复累加。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		if before := readTaskState(ctx, taskID); before != nil && before.Status == "doing" {
			return fmt.Errorf("任务 %s 已是 doing 状态，禅道不允许重复启动。跨日续记请用：zentao task edit --id %s --consumed <累计工时> --left <剩余>（--consumed 为累计值）", taskID, taskID)
		}

		params := zentao.Params{}
		if taskRealStarted != "" {
			params.Set("realStarted", taskRealStarted)
		} else {
			params.Set("realStarted", time.Now().Format("2006-01-02 15:04:05"))
		}
		if taskLeft != "" {
			params.Set("left", taskLeft)
		}
		if taskConsumed != "" {
			params.Set("consumed", taskConsumed)
		}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskStart(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "start")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskPauseCmd = &cobra.Command{
	Use:   "pause",
	Short: "暂停正在执行的任务（doing → pause）",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		params := zentao.Params{}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskPause(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "pause")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskRestartCmd = &cobra.Command{
	Use:   "restart",
	Short: "继续/重启已暂停或已结束的任务（pause|cancel|closed → doing）",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		params := zentao.Params{}
		if taskLeft != "" {
			params.Set("left", taskLeft)
		}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskRestart(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "restart")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskFinishParamsCmd = &cobra.Command{
	Use:   "finish-params",
	Short: "获取完成任务所需的元数据字典与当前任务状态",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		data, err := client.TaskFinishParams(ctx, taskID)
		if err != nil {
			return err
		}
		return printer.Success(data)
	},
}

var taskFinishCmd = &cobra.Command{
	Use:   "finish",
	Short: "完成任务（doing|pause|wait → done）",
	Long: `完成任务。

时间与工时语义：
- --real 是「本次新增消耗工时」，服务端把它累加到已消耗（不是覆盖）。要补写
  历史完成时间又不想加工时，用 --real 0。
- --finished-date 省略时取当前时刻；只给日期时补当前时分秒。
- --real-started 省略时沿用任务原有 realStarted，没有则取完成日期当天 09:00，
  避免出现「实际完成不能小于实际开始」的校验失败。
- 任务已是 done/closed 时（修复历史时间场景）自动改走 REST
  POST /api.php/v1/tasks/{id}/finish，它允许对 done 任务重写时间且 currentConsumed
  传 0 不会改动已消耗。可用 --via 强制指定通道：auto(默认)|web|rest。
- 写完后回读校验状态与时间，失败时返回非零退出码（--no-verify 关闭）。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		realConsumed := taskReal
		if realConsumed == "" {
			realConsumed = "1.0"
		}

		now := time.Now()
		finishedDate := strings.TrimSpace(taskFinishedDate)
		if finishedDate == "" {
			finishedDate = now.Format("2006-01-02 15:04:05")
		} else if !strings.Contains(finishedDate, " ") && !strings.Contains(finishedDate, "T") {
			finishedDate = finishedDate + " " + now.Format("15:04:05")
		}

		before := readTaskState(ctx, taskID)

		realStarted := strings.TrimSpace(taskRealStarted)
		if realStarted == "" && before != nil {
			realStarted = before.RealStarted
		}
		if realStarted == "" {
			realStarted = defaultRealStarted(finishedDate, now)
		}

		startTime, startOK := zentao.ParseServerTime(realStarted)
		endTime, endOK := zentao.ParseServerTime(finishedDate)
		if startOK && endOK && startTime.After(endTime) {
			if !taskAdjustTimes {
				return fmt.Errorf("realStarted(%s) 晚于 finishedDate(%s)，禅道会拒绝「实际完成不能小于实际开始」。请用 --real-started 指定更早的开始时间，或加 --adjust-real-started 让 CLI 自动把开始时间提前", realStarted, finishedDate)
			}
			adjusted := adjustRealStarted(startTime, endTime)
			addNote("realStarted %s 晚于 finishedDate %s，已自动调整为 %s", realStarted, finishedDate, adjusted)
			realStarted = adjusted
		}

		via := strings.ToLower(strings.TrimSpace(taskViaREST))
		if via == "" {
			via = "auto"
		}
		alreadySettled := before != nil && (before.Status == "done" || before.Status == "closed")
		useREST := via == "rest" || (via == "auto" && alreadySettled)

		finishInput := zentao.FinishTaskRESTInput{
			CurrentConsumed: realConsumed,
			RealStarted:     realStarted,
			FinishedDate:    finishedDate,
			Comment:         taskComment,
		}

		var data json.RawMessage
		var err error
		if useREST {
			data, err = client.FinishTaskREST(ctx, taskID, finishInput)
		} else {
			params := zentao.Params{
				"currentConsumed": {realConsumed},
				"realStarted":     {realStarted},
				"finishedDate":    {finishedDate},
			}
			if taskComment != "" {
				params.Set("comment", taskComment)
			}
			data, err = client.TaskFinish(ctx, taskID, params)
		}
		if err != nil {
			return err
		}

		st, verr := verifyLifecycle(ctx, taskID, "finish")
		if verr != nil && !useREST && via != "rest" {
			// The web form re-renders instead of erroring when it refuses the
			// transition; retry once through the REST channel before giving up.
			if _, rerr := client.FinishTaskREST(ctx, taskID, finishInput); rerr == nil {
				if retry, rverr := verifyLifecycle(ctx, taskID, "finish"); rverr == nil {
					addNote("网页 finish 接口未生效，已改用 REST /tasks/%s/finish 完成", taskID)
					return printer.Success(lifecycleResult(retry, data))
				}
			}
		}
		if verr != nil {
			return verr
		}

		if st != nil {
			if taskFinishedDate != "" && st.FinishedDate != "" && !sameServerTime(st.FinishedDate, finishedDate) {
				addNote("⚠ 完成时间未按预期写入：期望 %s，实际 %s（禅道可能忽略了该字段，可用 --via rest 重试或 `zentao task repair-times`）", finishedDate, st.FinishedDate)
			}
			if taskRealStarted != "" && st.RealStarted != "" && !sameServerTime(st.RealStarted, realStarted) {
				addNote("⚠ 实际开始未按预期写入：期望 %s，实际 %s", realStarted, st.RealStarted)
			}
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskCloseCmd = &cobra.Command{
	Use:   "close",
	Short: "关闭已完成或已取消的任务",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		params := zentao.Params{}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskClose(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "close")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskCancelCmd = &cobra.Command{
	Use:   "cancel",
	Short: "取消任务",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		params := zentao.Params{}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskCancel(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "cancel")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskActivateCmd = &cobra.Command{
	Use:   "activate",
	Short: "激活已关闭或已取消的任务",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		params := zentao.Params{}
		if taskLeft != "" {
			params.Set("left", taskLeft)
		}
		if taskAssignedTo != "" {
			params.Set("assignedTo", taskAssignedTo)
		}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskActivate(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "activate")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskAssignCmd = &cobra.Command{
	Use:   "assign",
	Short: "指派任务给指定用户",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}
		if taskAssignedTo == "" {
			return fmt.Errorf("--assigned-to 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		params := zentao.Params{
			"assignedTo": {taskAssignedTo},
		}
		if taskLeft != "" {
			params.Set("left", taskLeft)
		}
		if taskConsumed != "" {
			params.Set("consumed", taskConsumed)
		}
		if taskComment != "" {
			params.Set("comment", taskComment)
		}

		data, err := client.TaskAssign(ctx, taskID, params)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "assign")
		if verr == nil && st != nil && st.AssignedTo != "" && st.AssignedTo != taskAssignedTo {
			verr = fmt.Errorf("assign 未生效：任务 %s 指派人为 %q，期望 %q", taskID, st.AssignedTo, taskAssignedTo)
		}
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskDeleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "删除指定任务",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		projectID := taskProjectID
		if projectID == "" {
			if st := readTaskState(ctx, taskID); st != nil && st.Execution > 0 {
				projectID = fmt.Sprintf("%d", st.Execution)
				addNote("未指定 --project，已按任务所属执行 %s 提交删除", projectID)
			} else {
				projectID = "0"
			}
		} else {
			if resolved, rerr := resolveExecutionArg(ctx, projectID); rerr == nil {
				projectID = resolved
			} else {
				addNote("--project %s 解析失败（%v），按原值提交", projectID, rerr)
			}
		}

		data, err := client.TaskDelete(ctx, projectID, taskID)
		if err != nil {
			return err
		}
		if !skipVerify {
			if st := readTaskState(ctx, taskID); st != nil && !st.Deleted {
				return fmt.Errorf("delete 未生效：任务 %s 仍存在（status=%s）。禅道只允许删除 wait/cancel 状态的任务，请先 `zentao task cancel --id %s` 再删", taskID, st.Status, taskID)
			}
		}
		return printer.Success(data)
	},
}

var taskRestoreCmd = &cobra.Command{
	Use:     "restore",
	Short:   "从回收站恢复指定任务",
	Example: "  zentao task restore --id 1274 --project 291",
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskID == "" {
			return fmt.Errorf("--id 是必填参数")
		}

		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		data, err := client.RestoreObject(ctx, "task", taskID)
		if err != nil {
			return err
		}
		st, verr := verifyLifecycle(ctx, taskID, "restore")
		if verr != nil {
			return verr
		}
		return printer.Success(lifecycleResult(st, data))
	},
}

var taskRepairTimesCmd = &cobra.Command{
	Use:   "repair-times",
	Short: "批量修复任务的完成时间/实际开始时间（走 REST finish，不动工时与 keywords）",
	Long: `批量修复历史任务的 finishedDate / realStarted。

这是修复「完成时间被 task edit 冲掉」的唯一可靠通道：
POST /api.php/v1/tasks/{id}/finish，currentConsumed 固定为 0（已消耗不变），
显式写入 realStarted 与 finishedDate，对 done 任务同样有效，且不会清空 keywords。

两种用法：
  zentao task repair-times --ids 1230,1231 --finished-date "2026-10-08 18:00:00"
  zentao task repair-times --file fixes.json
fixes.json 格式：[{"id":1230,"finishedDate":"2026-10-08 18:00:00","realStarted":"2026-10-08 09:00:00"}]

未指定 --real-started 时取完成日期当天 09:00（保证不早于 finishedDate）。
写完逐条回读校验，任一条失败则退出码非零。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		if err := ensureClientLoggedIn(ctx); err != nil {
			return err
		}

		type fix struct {
			ID           string
			FinishedDate string
			RealStarted  string
		}
		var fixes []fix

		if strings.TrimSpace(taskRepairFile) != "" {
			raw, err := os.ReadFile(taskRepairFile)
			if err != nil {
				return fmt.Errorf("读取 %s 失败: %w", taskRepairFile, err)
			}
			var items []map[string]any
			if err := json.Unmarshal(raw, &items); err != nil {
				return fmt.Errorf("解析 %s 失败（期望 JSON 数组）: %w", taskRepairFile, err)
			}
			for _, it := range items {
				id := jsonStr(it["id"])
				if id == "" || id == "0" {
					return fmt.Errorf("%s 中存在缺少 id 的条目", taskRepairFile)
				}
				f := fix{ID: id, FinishedDate: jsonStr(it["finishedDate"]), RealStarted: jsonStr(it["realStarted"])}
				if f.FinishedDate == "" && taskFinishedDate != "" {
					f.FinishedDate = taskFinishedDate
				}
				if f.RealStarted == "" && taskRealStarted != "" {
					f.RealStarted = taskRealStarted
				}
				fixes = append(fixes, f)
			}
		} else {
			ids := splitCSV(taskRepairIDs)
			if taskID != "" {
				ids = append([]string{taskID}, ids...)
			}
			if len(ids) == 0 {
				return fmt.Errorf("需要 --id / --ids 或 --file")
			}
			if strings.TrimSpace(taskFinishedDate) == "" {
				return fmt.Errorf("--finished-date 是必填参数（或用 --file 逐条指定）")
			}
			for _, id := range ids {
				fixes = append(fixes, fix{ID: id, FinishedDate: taskFinishedDate, RealStarted: taskRealStarted})
			}
		}

		real := taskRepairReal
		if real == "" {
			real = "0"
		}

		type report struct {
			ID           string `json:"id"`
			Name         string `json:"name,omitempty"`
			FromFinished string `json:"fromFinishedDate,omitempty"`
			ToFinished   string `json:"toFinishedDate,omitempty"`
			FromStarted  string `json:"fromRealStarted,omitempty"`
			ToStarted    string `json:"toRealStarted,omitempty"`
			OK           bool   `json:"ok"`
			Error        string `json:"error,omitempty"`
		}
		results := make([]report, 0, len(fixes))
		failed := 0

		for _, f := range fixes {
			r := report{ID: f.ID, ToFinished: f.FinishedDate}
			before := readTaskState(ctx, f.ID)
			if before != nil {
				r.Name = before.Name
				r.FromFinished = before.FinishedDate
				r.FromStarted = before.RealStarted
				if before.Status != "done" && before.Status != "closed" && !taskRepairForce {
					r.Error = fmt.Sprintf("任务状态为 %q，repair-times 默认只处理 done/closed（加 --force 强制执行）", before.Status)
				}
			}
			if r.Error == "" {
				started := f.RealStarted
				if started == "" {
					started = defaultRealStarted(f.FinishedDate, time.Now())
				}
				stTime, okStart := zentao.ParseServerTime(started)
				endTime, okEnd := zentao.ParseServerTime(f.FinishedDate)
				if okStart && okEnd && stTime.After(endTime) {
					adjusted := adjustRealStarted(stTime, endTime)
					addNote("任务 %s：realStarted %s 晚于 finishedDate %s，已调整为 %s", f.ID, started, f.FinishedDate, adjusted)
					started = adjusted
				}
				r.ToStarted = started
				if taskDryRun {
					r.OK = true
				} else {
					if _, err := client.FinishTaskREST(ctx, f.ID, zentao.FinishTaskRESTInput{
						CurrentConsumed: real,
						RealStarted:     started,
						FinishedDate:    f.FinishedDate,
						Comment:         taskComment,
					}); err != nil {
						r.Error = err.Error()
					} else if after := readTaskState(ctx, f.ID); after != nil {
						r.ToFinished = after.FinishedDate
						r.ToStarted = after.RealStarted
						if !sameServerTime(after.FinishedDate, f.FinishedDate) {
							r.Error = fmt.Sprintf("写入后 finishedDate=%s，期望 %s", after.FinishedDate, f.FinishedDate)
						} else if started != "" && !sameServerTime(after.RealStarted, started) {
							r.Error = fmt.Sprintf("写入后 realStarted=%s，期望 %s", after.RealStarted, started)
						} else {
							r.OK = true
						}
					}
				}
			}
			if !r.OK {
				failed++
			}
			results = append(results, r)
		}

		out := map[string]any{
			"total":  len(results),
			"failed": failed,
			"tasks":  results,
		}
		if taskDryRun {
			out["dryRun"] = true
		}
		if err := printer.Success(out); err != nil {
			return err
		}
		if failed > 0 {
			return fmt.Errorf("%d/%d 个任务修复失败", failed, len(results))
		}
		return nil
	},
}

var (
	taskRepairIDs   string
	taskRepairFile  string
	taskRepairReal  string
	taskRepairForce bool
	taskDryRun      bool
)

func init() {
	taskCmd.PersistentFlags().BoolVar(&skipVerify, "no-verify", false, "写完不回读校验（仅在明确知道服务端状态时使用）")

	taskListCmd.Flags().StringVar(&taskProjectID, "project", "", "项目 ID 或 执行/迭代 ID (必填；项目 ID 会自动解析为进行中的迭代)")
	taskListCmd.Flags().StringVar(&taskProjectID, "execution", "", "执行/迭代 ID (--project 的别名)")
	taskListCmd.Flags().StringVar(&taskProjectID, "iteration", "", "迭代 ID (--project 的别名)")
	taskListCmd.Flags().StringVar(&taskAssignedTo, "assigned-to", "", "指派给的用户账号筛选")
	taskListCmd.Flags().StringVar(&taskStatus, "status", "all", "任务状态过滤: all (全部), undone/unclosed (未完成), wait (未开始), doing (进行中), done (已完成), pause (已暂停), cancel (已取消), closed (已关闭), needconfirm (需求变动待确认)")
	taskListCmd.Flags().StringVar(&taskOrderBy, "order-by", "id_desc", "排序字段 (例如: id_desc, id_asc, pri_asc, deadline_asc, estimate_desc, consumed_desc)")
	taskListCmd.Flags().BoolVar(&taskIncludeDeleted, "include-deleted", false, "保留已删除（回收站）任务，默认过滤掉")
	addPaginationFlags(taskListCmd)

	taskViewCmd.Flags().StringVar(&taskID, "id", "", "要查看的任务 ID (必填)")
	taskViewCmd.Flags().BoolVar(&taskWithActions, "with-actions", false, "返回 actions[]/history[]（谁在什么时候改了哪个字段），走 REST 接口")

	taskParamsCmd.Flags().StringVar(&taskProjectID, "project", "", "项目 ID 或 执行/迭代 ID (必填)")
	taskParamsCmd.Flags().StringVar(&taskProjectID, "execution", "", "执行/迭代 ID (--project 的别名)")

	taskCreateCmd.Flags().StringVar(&taskProjectID, "project", "", "项目 ID 或 执行/迭代 ID (必填；项目 ID 会自动解析为进行中的迭代)")
	taskCreateCmd.Flags().StringVar(&taskProjectID, "iteration", "", "迭代 ID (--project 的别名)")
	taskCreateCmd.Flags().StringVar(&taskExecutionID, "execution", "", "执行/迭代 ID (与 --project 相同时可省略)")
	taskCreateCmd.Flags().StringVar(&taskParentID, "parent", "0", "所属父任务 ID")
	taskCreateCmd.Flags().StringVar(&taskName, "name", "", "任务名称 (必填)")
	taskCreateCmd.Flags().StringVar(&taskType, "type", "devel", "任务类型 (design: 设计, devel: 开发, test: 测试, study: 研究, discuss: 讨论, ui: 界面, affair: 事务, misc: 其他)")
	taskCreateCmd.Flags().StringVar(&taskPri, "pri", "3", "任务优先级 (1=最高, 2=高, 3=中, 4=低)")
	taskCreateCmd.Flags().StringVar(&taskEstimate, "estimate", "", "预计工时 (例如: 4.5)")
	taskCreateCmd.Flags().StringVar(&taskLeft, "left", "", "预计剩余工时 (若不提供，默认自动同步为 estimate 的值)")
	taskCreateCmd.Flags().StringVar(&taskAssignedTo, "assigned-to", "", "指派给的用户账号")
	taskCreateCmd.Flags().StringVar(&taskDesc, "desc", "", "任务详细描述说明")
	taskCreateCmd.Flags().StringVar(&taskModuleID, "module", "0", "所属模块 ID")
	taskCreateCmd.Flags().StringVar(&taskStoryID, "story", "0", "关联所属需求/故事 ID")
	taskCreateCmd.Flags().StringVar(&taskKeywords, "keywords", "", "任务关键词 (难度计分依据: 1.0/1.5/2.0/2.5/3.0)")
	taskCreateCmd.Flags().StringVar(&taskMailto, "mailto", "", "抄送给的用户账号列表 (逗号分隔)")
	taskCreateCmd.Flags().StringVar(&taskDeadline, "deadline", "", "截止日期 (格式: YYYY-MM-DD)")
	taskCreateCmd.Flags().StringVar(&taskEstStarted, "est-started", "", "预计开始日期 (格式: YYYY-MM-DD)")

	taskEditCmd.Flags().StringVar(&taskID, "id", "", "要修改的任务 ID (必填)")
	taskEditCmd.Flags().StringVar(&taskProjectID, "project", "", "所属项目 ID")
	taskEditCmd.Flags().StringVar(&taskExecutionID, "execution", "", "所属执行/迭代 ID")
	taskEditCmd.Flags().StringVar(&taskParentID, "parent", "", "所属父任务 ID")
	taskEditCmd.Flags().StringVar(&taskName, "name", "", "任务名称")
	taskEditCmd.Flags().StringVar(&taskType, "type", "", "任务类型")
	taskEditCmd.Flags().StringVar(&taskPri, "pri", "", "任务优先级 (1=最高, 2=高, 3=中, 4=低)")
	taskEditCmd.Flags().StringVar(&taskEstimate, "estimate", "", "预计工时")
	taskEditCmd.Flags().StringVar(&taskLeft, "left", "", "剩余工时")
	taskEditCmd.Flags().StringVar(&taskConsumed, "consumed", "", "已消耗工时（累计值，不是增量）")
	taskEditCmd.Flags().StringVar(&taskAssignedTo, "assigned-to", "", "指派给的用户账号")
	taskEditCmd.Flags().StringVar(&taskDesc, "desc", "", "任务描述")
	taskEditCmd.Flags().StringVar(&taskModuleID, "module", "", "所属模块 ID")
	taskEditCmd.Flags().StringVar(&taskStoryID, "story", "", "关联所属需求 ID")
	taskEditCmd.Flags().StringVar(&taskKeywords, "keywords", "", "任务关键词（难度计分依据）")
	taskEditCmd.Flags().StringVar(&taskMailto, "mailto", "", "抄送列表")
	taskEditCmd.Flags().StringVar(&taskDeadline, "deadline", "", "截止日期")
	taskEditCmd.Flags().StringVar(&taskEstStarted, "est-started", "", "预计开始日期")
	taskEditCmd.Flags().StringVar(&taskStatus, "status", "", "任务状态")
	taskEditCmd.Flags().StringVar(&taskComment, "comment", "", "修改备注说明")
	taskEditCmd.Flags().BoolVar(&taskKeepTimes, "keep-times", false, "不要在写完回读后自动回补被重置的完成时间")

	taskStartCmd.Flags().StringVar(&taskID, "id", "", "要开始的任务 ID (必填)")
	taskStartCmd.Flags().StringVar(&taskRealStarted, "real-started", "", "实际开始时间 (格式: YYYY-MM-DD HH:MM:SS，默认当前时刻)")
	taskStartCmd.Flags().StringVar(&taskLeft, "left", "", "预计剩余工时")
	taskStartCmd.Flags().StringVar(&taskConsumed, "consumed", "", "本次消耗工时（禅道累加，不是覆盖）")
	taskStartCmd.Flags().StringVar(&taskComment, "comment", "", "开始任务备注")

	taskPauseCmd.Flags().StringVar(&taskID, "id", "", "要暂停的任务 ID (必填)")
	taskPauseCmd.Flags().StringVar(&taskComment, "comment", "", "暂停备注说明")

	taskRestartCmd.Flags().StringVar(&taskID, "id", "", "要重启的任务 ID (必填)")
	taskRestartCmd.Flags().StringVar(&taskLeft, "left", "", "预计剩余工时")
	taskRestartCmd.Flags().StringVar(&taskComment, "comment", "", "重启备注说明")

	taskFinishParamsCmd.Flags().StringVar(&taskID, "id", "", "要完成任务所需的元数据 (必填)")

	taskFinishCmd.Flags().StringVar(&taskID, "id", "", "要完成任务的 ID (必填)")
	taskFinishCmd.Flags().StringVar(&taskReal, "real", "1.0", "本次新增消耗工时，服务端累加到已消耗 (例如: 4.0；填 0 表示不动工时)")
	taskFinishCmd.Flags().StringVar(&taskComment, "comment", "", "完成备注说明")
	taskFinishCmd.Flags().StringVar(&taskFinishedDate, "finished-date", "", "实际完成日期与时间 (格式: YYYY-MM-DD 或 YYYY-MM-DD HH:MM:SS，默认当前时刻)")
	taskFinishCmd.Flags().StringVar(&taskRealStarted, "real-started", "", "实际开始时间（默认沿用任务原值，没有则取完成当天 09:00）")
	taskFinishCmd.Flags().StringVar(&taskViaREST, "via", "auto", "提交通道: auto(默认，已 done 任务走 REST) | web | rest")
	taskFinishCmd.Flags().BoolVar(&taskAdjustTimes, "adjust-real-started", false, "当 realStarted 晚于 finishedDate 时自动把开始时间提前，避免「实际完成不能小于实际开始」")

	taskCloseCmd.Flags().StringVar(&taskID, "id", "", "要关闭的任务 ID (必填)")
	taskCloseCmd.Flags().StringVar(&taskComment, "comment", "", "关闭备注说明")

	taskCancelCmd.Flags().StringVar(&taskID, "id", "", "要取消的任务 ID (必填)")
	taskCancelCmd.Flags().StringVar(&taskComment, "comment", "", "取消备注说明")

	taskActivateCmd.Flags().StringVar(&taskID, "id", "", "要激活的任务 ID (必填)")
	taskActivateCmd.Flags().StringVar(&taskLeft, "left", "", "剩余工时")
	taskActivateCmd.Flags().StringVar(&taskAssignedTo, "assigned-to", "", "指派给的用户账号")
	taskActivateCmd.Flags().StringVar(&taskComment, "comment", "", "激活备注说明")

	taskAssignCmd.Flags().StringVar(&taskID, "id", "", "要指派的任务 ID (必填)")
	taskAssignCmd.Flags().StringVar(&taskAssignedTo, "assigned-to", "", "指派给的用户账号 (必填)")
	taskAssignCmd.Flags().StringVar(&taskLeft, "left", "", "剩余工时")
	taskAssignCmd.Flags().StringVar(&taskConsumed, "consumed", "", "已消耗工时")
	taskAssignCmd.Flags().StringVar(&taskComment, "comment", "", "指派备注说明")

	taskDeleteCmd.Flags().StringVar(&taskID, "id", "", "要删除的任务 ID (必填)")
	taskDeleteCmd.Flags().StringVar(&taskProjectID, "project", "", "执行/迭代 ID (省略时按任务所属执行自动填充)")

	taskRestoreCmd.Flags().StringVar(&taskID, "id", "", "要恢复的任务 ID (必填)")
	taskRestoreCmd.Flags().StringVar(&taskProjectID, "project", "", "执行/迭代 ID (必填)")

	taskRepairTimesCmd.Flags().StringVar(&taskID, "id", "", "单个任务 ID")
	taskRepairTimesCmd.Flags().StringVar(&taskRepairIDs, "ids", "", "任务 ID 列表，逗号分隔 (例如: 1230,1231)")
	taskRepairTimesCmd.Flags().StringVar(&taskRepairFile, "file", "", `批量修复清单 JSON 文件：[{"id":1230,"finishedDate":"2026-10-08 18:00:00","realStarted":"2026-10-08 09:00:00"}]`)
	taskRepairTimesCmd.Flags().StringVar(&taskFinishedDate, "finished-date", "", "统一写入的实际完成时间 (格式: YYYY-MM-DD HH:MM:SS)")
	taskRepairTimesCmd.Flags().StringVar(&taskRealStarted, "real-started", "", "统一写入的实际开始时间（默认取完成当天 09:00）")
	taskRepairTimesCmd.Flags().StringVar(&taskRepairReal, "real", "0", "本次新增消耗工时（默认 0：修复时间不动工时）")
	taskRepairTimesCmd.Flags().StringVar(&taskComment, "comment", "", "完成备注说明")
	taskRepairTimesCmd.Flags().BoolVar(&taskRepairForce, "force", false, "允许处理非 done/closed 状态的任务（会把任务置为 done）")
	taskRepairTimesCmd.Flags().BoolVar(&taskDryRun, "dry-run", false, "只校验并输出计划，不写入禅道")

	taskCmd.AddCommand(taskListCmd)
	taskCmd.AddCommand(taskViewCmd)
	taskCmd.AddCommand(taskParamsCmd)
	taskCmd.AddCommand(taskCreateCmd)
	taskCmd.AddCommand(taskEditCmd)
	taskCmd.AddCommand(taskStartCmd)
	taskCmd.AddCommand(taskPauseCmd)
	taskCmd.AddCommand(taskRestartCmd)
	taskCmd.AddCommand(taskFinishParamsCmd)
	taskCmd.AddCommand(taskFinishCmd)
	taskCmd.AddCommand(taskRepairTimesCmd)
	taskCmd.AddCommand(taskCloseCmd)
	taskCmd.AddCommand(taskCancelCmd)
	taskCmd.AddCommand(taskActivateCmd)
	taskCmd.AddCommand(taskAssignCmd)
	taskCmd.AddCommand(taskDeleteCmd)
	taskCmd.AddCommand(taskRestoreCmd)
}
