package workerruntime

import "edugrade-enterprise/services/api-gateway/internal/auth"

const subjectiveGradingQueue = "subjective-grading"

type queueIdentity struct {
	role    string
	service string
}

// 队列所有权来自登录后加载的角色。请求里的 worker_service 必须与该队列的固定服务名一致。
var queueIdentities = map[string]queueIdentity{
	"page-processing":      {auth.RolePageProcessingWorker, "page-processing"},
	"ocr":                  {auth.RoleOCRWorker, "ocr-worker"},
	"math-understanding":   {auth.RoleOCRWorker, "ocr-worker"},
	"paper-formula":        {auth.RoleOCRWorker, "ocr-worker"},
	"math-verification":    {auth.RoleOCRWorker, "ocr-worker"},
	"image-quality":        {auth.RoleImageQualityWorker, "image-quality-worker"},
	subjectiveGradingQueue: {auth.RoleSubjectiveGradingWorker, "subjective-grading-worker"},
}

func workerRoleOwnsQueue(user auth.User, queueName string) bool {
	identity, known := queueIdentities[queueName]
	return known && auth.WorkerRole(user) == identity.role
}

func workerIdentityAllows(user auth.User, queueName, workerService string) bool {
	return workerRoleOwnsQueue(user, queueName) && queueIdentities[queueName].service == workerService
}

func workerIdentityAllowsTask(user auth.User, task Task) bool {
	return (task.TenantID == user.TenantID || auth.IsPlatformWorker(user)) &&
		workerIdentityAllows(user, task.QueueName, task.WorkerService)
}
