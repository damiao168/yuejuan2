package auth

// 不能通过通用资源解析器处理的路径变量，按方法和完整模式声明。
var additionalRouteParameterPolicies = buildAdditionalRouteParameterPolicies()

func buildAdditionalRouteParameterPolicies() map[string]map[string]string {
	policies := make(map[string]map[string]string)
	declare := func(parameter, reason string, patterns ...string) {
		for _, pattern := range patterns {
			if policies[pattern] == nil {
				policies[pattern] = make(map[string]string)
			}
			policies[pattern][parameter] = reason
		}
	}
	declare("runItemId", "学校治理守卫选择有权访问的租户；决策通过该租户的运行条目读取",
		"GET /api/v1/ai-eligibility/decisions/{runItemId}",
	)
	declare("segmentId", "已授权答案组中的成员段；读取和复核均在该组内匹配段 ID",
		"PUT /api/v1/answer-groups/{groupId}/samples/{segmentId}",
		"GET /api/v1/answer-groups/{groupId}/samples/{segmentId}/context",
		"GET /api/v1/answer-groups/{groupId}/samples/{segmentId}/segment-image",
	)
	declare("templateId", "撤回只能选择对应考试和题目的校内评分校准模板",
		"POST /api/v1/exams/{examId}/questions/{questionId}/calibration-templates/{templateId}/withdraw",
	)
	declare("goldId", "样卷须属于当前阅卷人有权读取的校准会话冻结清单",
		"GET /api/v1/calibration-sessions/{id}/samples/{goldId}/image",
		"HEAD /api/v1/calibration-sessions/{id}/samples/{goldId}/image",
	)
	declare("version", "从已授权金卷中选择版本；批准时另核对该版本可用状态",
		"GET /api/v1/gold-papers/{id}/versions/{version}/image",
		"HEAD /api/v1/gold-papers/{id}/versions/{version}/image",
		"POST /api/v1/gold-papers/{id}/versions/{version}/approve",
	)
	declare("runId", "学校治理守卫选择有权访问的租户；评估和下属数据始终按该租户及运行编号查询",
		"GET /api/v1/grading-evaluations/{runId}",
		"POST /api/v1/grading-evaluations/{runId}/observations",
		"POST /api/v1/grading-evaluations/{runId}/complete",
		"POST /api/v1/grading-evaluations/{runId}/invalidate",
		"GET /api/v1/grading-evaluations/{runId}/slice-metrics",
		"GET /api/v1/grading-evaluations/{runId}/response-difficulty",
		"GET /api/v1/grading-evaluations/{runId}/quality-summary",
	)
	declare("calibrationId", "学校治理守卫选择有权访问的租户；校准和下属证据按该租户及校准编号查询",
		"GET /api/v1/model-calibrations/{calibrationId}",
		"GET /api/v1/model-calibrations/{calibrationId}/evidence",
		"POST /api/v1/model-calibrations/{calibrationId}/evidence",
		"POST /api/v1/model-calibrations/{calibrationId}/complete",
		"POST /api/v1/model-calibrations/{calibrationId}/approve",
		"POST /api/v1/model-calibrations/{calibrationId}/invalidate",
	)
	declare("taskId", "书签写入按认证租户及本人核对阅卷任务和可保存的源材料",
		"PUT /api/v1/me/review-bookmarks/by-task/{taskId}",
	)
	declare("bookmarkId", "删除查询按认证租户和本人匹配书签，允许阅卷权撤销后清理",
		"DELETE /api/v1/me/review-bookmarks/{bookmarkId}",
	)
	declare("id", "账号撤销会话时，目标会话必须属于同一租户及当前账号",
		"DELETE /api/v1/auth/sessions/{id}",
	)
	declare("id", "人员管理入口检查目标账号及学校管理范围；请求不能通过全局对象解析跨账号取得权限",
		"DELETE /api/v1/users/{id}/sessions",
		"POST /api/v1/users/{id}/activation",
		"PATCH /api/v1/users/{id}/status",
		"PATCH /api/v1/users/{id}/access",
		"PATCH /api/v1/users/{id}/profile",
		"POST /api/v1/users/{id}/credential-reset",
	)
	declare("pageNo", "页号只替换认证租户下指定提交中的同一页，领域入口检查业务页序",
		"PUT /api/v1/submissions/{id}/pages/{pageNo}",
	)
	declare("commandId", "命令键是回执选择条件；回执按当前租户、操作者及目标考试或题目核对",
		"GET /api/v1/exams/{examId}/capture-batches/commands/{commandId}",
		"GET /api/v1/exams/{examId}/scoring-runs/commands/{commandId}",
		"GET /api/v1/exams/{examId}/reference-material-commands/{commandId}",
		"POST /api/v1/exams/{examId}/questions/{questionId}/reference-material-commands/{commandId}/resume",
	)
	declare("id", "兼容端点只返回退役状态，不查询目标或修改模型配置",
		"PATCH /api/v1/model-providers/{id}/status",
		"PATCH /api/v1/model-deployments/{id}/state",
	)
	declare("id", "平台模型权限保护托管配置，目标 ID 由平台配置存储选择",
		"PATCH /api/v1/platform/model-api-configs/{id}",
		"DELETE /api/v1/platform/model-api-configs/{id}",
		"POST /api/v1/platform/model-api-configs/{id}/probe",
	)
	declare("id", "模型治理操作按已授权租户和请求中的配置审批或评估对象定位",
		"POST /api/v1/model-sandbox-approvals/{id}/revoke",
		"POST /api/v1/model-evaluation-runs/{id}/candidates",
		"POST /api/v1/model-evaluation-runs/{id}/complete",
		"POST /api/v1/model-evaluation-runs/{id}/invalidate",
		"POST /api/v1/model-approvals/{id}/revoke",
	)
	declare("itemId", "材料项从已授权评分任务、阅卷任务或题库版本的材料上下文选择",
		"GET /api/v1/scoring-runs/{runId}/questions/{questionId}/reference-materials/{itemId}/image",
		"GET /api/v1/review-tasks/{id}/reference-materials/{itemId}/image",
		"GET /api/v1/question-bank/versions/{versionId}/reference-materials/{itemId}/image",
	)
	declare("caseId", "样例必须属于已授权的 OMR 校准记录",
		"POST /api/v1/omr-calibrations/{id}/cases/{caseId}/label",
	)
	declare("trialId", "试跑须属于已授权评分运行；操作由该运行及试跑记录的状态约束",
		"POST /api/v1/scoring-runs/{runId}/ai-trials/{trialId}/enqueue",
		"POST /api/v1/scoring-runs/{runId}/ai-trials/{trialId}/decision",
	)
	declare("commandId", "命令恢复读取认证租户、当前操作者和该命令键对应的回执",
		"GET /api/v1/subjective-grading-batch-commands/{commandId}",
		"GET /api/v1/review-commands/{commandId}",
		"GET /api/v1/score-commands/{commandId}",
		"GET /api/v1/report-commands/{commandId}",
	)
	declare("id", "平台租户管理员守卫授权跨租户更新，目标由租户存储核对",
		"PATCH /api/v1/tenants/{id}",
	)
	declare("pageRef", "材料页引用按当前租户及考试的源文件上下文解出",
		"GET /api/v1/exams/{examId}/reference-material-sources/{pageRef}/image",
	)
	declare("cropRef", "裁切引用按当前租户及考试题目的候选源材料解出",
		"GET /api/v1/exams/{examId}/questions/{questionId}/reference-material-crops/{cropRef}/image",
	)
	declare("manifestId", "撤回只匹配当前租户的同一考试题目材料清单",
		"POST /api/v1/exams/{examId}/questions/{questionId}/reference-materials/{manifestId}/withdraw",
	)
	declare("libraryId", "复用资格取决于当前考试及学校可用的模板库条目",
		"POST /api/v1/exams/{examId}/answer-sheet-template-library/{libraryId}/instantiate",
	)
	declare("jobId", "作业查询和取消绑定已授权考试，领域层再核验冻结时的对象范围",
		"GET /api/v1/exams/{examId}/rubric-draft-jobs/{jobId}",
		"POST /api/v1/exams/{examId}/rubric-draft-jobs/{jobId}/cancel",
	)
	declare("code", "公开学校目录只按已知代码返回名称，并独立限流",
		"GET /api/v1/public/schools/{code}",
	)
	declare("tenant_id", "平台管理员守卫授予跨租户读模型权限，学校 ID 只用作目标查询",
		"GET /api/v1/platform/schools/{tenant_id}",
		"GET /api/v1/platform/schools/{tenant_id}/members",
		"GET /api/v1/platform/schools/{tenant_id}/usage",
		"GET /api/v1/platform/schools/{tenant_id}/model-health",
		"GET /api/v1/platform/schools/{tenant_id}/activity",
	)
	declare("bankId", "题库存储按认证租户、学校范围和动作 ACL 核对题库",
		"GET /api/v1/question-banks/{bankId}",
		"PATCH /api/v1/question-banks/{bankId}",
		"GET /api/v1/question-banks/{bankId}/items",
		"POST /api/v1/question-banks/{bankId}/items",
		"POST /api/v1/question-banks/{bankId}/reviewers",
		"GET /api/v1/question-banks/{bankId}/metadata-schema",
		"PUT /api/v1/question-banks/{bankId}/metadata-schema",
		"POST /api/v1/question-banks/{bankId}/metadata-schema/validate",
		"GET /api/v1/question-banks/{bankId}/acl",
		"GET /api/v1/question-banks/{bankId}/members",
		"PUT /api/v1/question-banks/{bankId}/acl",
	)
	declare("itemId", "先按已认证租户取条目归属题库，再检查学校范围和动作 ACL",
		"GET /api/v1/question-bank/items/{itemId}",
		"GET /api/v1/question-bank/items/{itemId}/versions",
		"POST /api/v1/question-bank/items/{itemId}/versions",
		"POST /api/v1/question-bank/items/{itemId}/retire",
	)
	declare("versionId", "题库版本通过所属题库核对租户、学校和动作 ACL",
		"GET /api/v1/question-bank/versions/{versionId}",
		"GET /api/v1/question-bank/versions/{versionId}/reference-materials/{itemId}/image",
		"PATCH /api/v1/question-bank/versions/{versionId}",
		"PUT /api/v1/question-bank/versions/{versionId}/scoring",
		"GET /api/v1/question-bank/versions/{versionId}/reviews",
		"GET /api/v1/question-bank/versions/{versionId}/handoff-events",
		"POST /api/v1/question-bank/versions/{versionId}/handoff",
		"POST /api/v1/question-bank/versions/{versionId}/claim-review",
		"POST /api/v1/question-bank/versions/{versionId}/claim-publish",
		"POST /api/v1/question-bank/versions/{versionId}/submit-review",
		"POST /api/v1/question-bank/versions/{versionId}/approve",
		"POST /api/v1/question-bank/versions/{versionId}/return-to-draft",
		"POST /api/v1/question-bank/versions/{versionId}/publish",
	)
	declare("questionId", "导入检查来源试题的考试读权限和目的题库的写入 ACL",
		"POST /api/v1/question-bank/items/import-from-question/{questionId}",
	)
	declare("examId", "题库复制事务校验目标考试及学校管理范围，重放时重新核对考试和来源题库权限",
		"POST /api/v1/exams/{examId}/questions/materialize-from-bank",
	)
	declare("id", "OCR Worker 按持久租约核对来源类型 ocr_task 和路径任务 ID；完成重试使用同一任务的持久回执",
		"GET /api/v1/ocr-tasks/{id}/input",
		"POST /api/v1/ocr-tasks/{id}/start",
		"POST /api/v1/ocr-tasks/{id}/results",
		"POST /api/v1/ocr-tasks/{id}/failure",
		"POST /api/v1/ocr-tasks/{id}/fail",
	)
	declare("first", "by-task 是固定分派值，否则按认证租户和本人读取书签",
		"GET /api/v1/me/review-bookmarks/{first}/{second}",
	)
	declare("second", "by-task 分支核对本人的任务，其他分支只接受 context 或 image",
		"GET /api/v1/me/review-bookmarks/{first}/{second}",
	)
	declare("taskId", "任务入口由 Worker 持久租约核验任务主体；数学处理器再检查所属队列",
		"GET /api/v1/internal/worker/tasks/{taskId}",
		"POST /api/v1/internal/worker/tasks/{taskId}/heartbeat",
		"POST /api/v1/internal/worker/tasks/{taskId}/ocr-vision",
		"POST /api/v1/internal/worker/tasks/{taskId}/complete",
		"POST /api/v1/internal/worker/tasks/{taskId}/fail",
		"POST /api/v1/internal/worker/tasks/{taskId}/failure",
		"POST /api/v1/internal/worker/tasks/{taskId}/cancel",
		"POST /api/v1/internal/worker/tasks/{taskId}/requeue",
		"GET /api/v1/internal/math-understanding/tasks/{taskId}/input",
		"POST /api/v1/internal/math-understanding/tasks/{taskId}/complete",
		"GET /api/v1/internal/math-verification/tasks/{taskId}/input",
		"POST /api/v1/internal/math-verification/tasks/{taskId}/complete",
		"POST /api/v1/internal/math-verification/tasks/{taskId}/failure",
		"POST /api/v1/internal/math-verification/tasks/{taskId}/fail",
	)
	declare("fileId", "下载票据只允许当前租约任务清单内的文件",
		"POST /api/v1/internal/worker/files/{fileId}/download-ticket",
	)
	declare("fileId", "只允许当前租户、任务与尝试提交其持久上传意图，存储核验后事务内再次检查租约",
		"POST /api/v1/internal/worker/files/{fileId}/commit",
	)
	declare("id", "Worker 租约核对任务来源对象 ID 及对应类型",
		"POST /api/v1/internal/paper-imports/{id}/decode-result",
		"POST /api/v1/internal/paper-imports/{id}/ocr-result",
		"POST /api/v1/internal/paper-imports/{id}/formula-result",
		"POST /api/v1/internal/paper-imports/{id}/failure",
		"POST /api/v1/internal/page-registration-corrections/{id}/result",
		"POST /api/v1/internal/page-registration-corrections/{id}/failure",
	)
	declare("id", "答题段 ID 来自当前任务的 answer_segment_id 载荷",
		"GET /api/v1/internal/answer-segments/{id}/image",
	)
	declare("fileId", "文件 ID 必须是 Worker 租约绑定的采集文件来源",
		"POST /api/v1/internal/capture/files/{fileId}/result",
		"POST /api/v1/internal/capture/files/{fileId}/upload-intents",
		"POST /api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit",
		"POST /api/v1/internal/capture/files/{fileId}/fail",
		"POST /api/v1/internal/capture/files/{fileId}/failure",
	)
	declare("intentId", "上传意图按当前租户、采集文件、任务和尝试在事务内匹配，核验后再次检查租约",
		"POST /api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit",
	)
	declare("runId", "Worker 回调核对持久租约的运行 ID 及来源类型",
		"POST /api/v1/internal/image-quality/runs/{runId}/normalized-assets",
		"POST /api/v1/internal/image-quality/runs/{runId}/result",
		"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents",
		"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit",
		"POST /api/v1/internal/page-registration-runs/{runId}/result",
		"POST /api/v1/internal/page-registration-runs/{runId}/fail",
		"POST /api/v1/internal/page-registration-runs/{runId}/failure",
		"POST /api/v1/internal/page-template-match-runs/{runId}/result",
		"POST /api/v1/internal/page-template-match-runs/{runId}/fail",
		"POST /api/v1/internal/page-template-match-runs/{runId}/failure",
		"POST /api/v1/internal/omr-runs/{runId}/result",
		"POST /api/v1/internal/omr-runs/{runId}/failure",
		"POST /api/v1/internal/subjective-grading/runs/{runId}/result",
		"POST /api/v1/internal/subjective-grading/runs/{runId}/failure",
	)
	declare("intentId", "配准上传意图按当前租户、配准运行、任务和尝试匹配，核验摘要后事务再次检查租约",
		"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit",
	)
	declare("runId", "签名和持久许可记录均绑定评分运行",
		"POST /api/v1/internal/subjective-grading/runs/{runId}/material-permits/{permitId}/record",
	)
	declare("permitId", "签名和持久许可记录均绑定材料许可",
		"POST /api/v1/internal/subjective-grading/runs/{runId}/material-permits/{permitId}/record",
	)
	return policies
}
