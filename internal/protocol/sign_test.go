package protocol

import "testing"

func TestSignTaskCoversEntireOperation(t *testing.T) {
	task := TaskDispatch{TaskID: "test", Type: TaskExecCommand, Target: "one\ntwo", Timeout: 3, Nonce: "n", SignTs: 1234}
	task.Sign = SignTask("fixture", task)
	if !VerifyTask("fixture", task) || VerifyTask("different", task) || VerifyTask("", TaskDispatch{}) {
		t.Fatal("unexpected verification result")
	}
	for _, mutate := range []func(*TaskDispatch){
		func(t *TaskDispatch) { t.TaskID = "changed" },
		func(t *TaskDispatch) { t.TaskSession = "changed" },
		func(t *TaskDispatch) { t.Type = TaskUpgrade },
		func(t *TaskDispatch) { t.Target = "one" },
		func(t *TaskDispatch) { t.Timeout++ },
		func(t *TaskDispatch) { t.Nonce = "changed" },
		func(t *TaskDispatch) { t.SignTs++ },
		func(t *TaskDispatch) { t.TaskID += "\none"; t.Target = "two" },
		func(t *TaskDispatch) { t.Sign = t.Sign[3:] },
	} {
		copy := task
		mutate(&copy)
		if VerifyTask("fixture", copy) {
			t.Fatalf("accepted altered task: %+v", copy)
		}
	}
}

// 旧 Agent 按 task_id\n目标\nnonce\n时间戳 校验，期望值由独立实现算出。
// 格式一旦漂移，存量节点会收到验签失败的任务。
func TestLegacySignMatchesOldAgentFormat(t *testing.T) {
	task := TaskDispatch{TaskID: "task1", Type: TaskExecCommand, Target: "cmd", Timeout: 60, Nonce: "nonce1", SignTs: 1700000000}
	const want = "d8de27ab0e42b614e46cad8ac4ba546783956ef512627f2630741f4c937a7463"
	if got := SignTaskLegacy("fixture", task); got != want {
		t.Fatalf("legacy signature drifted: %s", got)
	}
	// 新版 Agent 不接受旧格式。
	task.Sign = SignTaskLegacy("fixture", task)
	if VerifyTask("fixture", task) || SignTaskLegacy("", task) != "" {
		t.Fatal("legacy signature must not pass v2 verification")
	}
}
