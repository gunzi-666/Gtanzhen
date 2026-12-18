package protocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// VerifyTask 不回退到未绑定任务类型、超时的旧版签名。
func VerifyTask(secret string, task TaskDispatch) bool {
	expected := SignTask(secret, task)
	return expected != "" && hmac.Equal([]byte(expected), []byte(task.Sign))
}
