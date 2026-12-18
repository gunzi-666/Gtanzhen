package protocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// SignTask 签名覆盖除签名本身以外的完整任务，包含类型和超时。
// 固定结构 JSON 保留字段边界，不会因为命令含换行而混淆参数。
func SignTask(secret string, task TaskDispatch) string {
	task.Sign = ""
	data, err := json.Marshal(task)
	if err != nil || secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("probe/task/v2\x00"))
	mac.Write(data)
	return "v2:" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyTask 只接受 v2 签名，新版 Agent 不回退到旧格式。
func VerifyTask(secret string, task TaskDispatch) bool {
	expected := SignTask(secret, task)
	return expected != "" && hmac.Equal([]byte(expected), []byte(task.Sign))
}

// SignTaskLegacy 生成 v1 签名，仅用于面板向尚未升级的 Agent 下发任务。
// 覆盖 task_id、target、nonce、时间戳，与旧版 Agent 的校验格式一致。
func SignTaskLegacy(secret string, task TaskDispatch) string {
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s\n%s\n%s\n%d", task.TaskID, task.Target, task.Nonce, task.SignTs)
	return hex.EncodeToString(mac.Sum(nil))
}
