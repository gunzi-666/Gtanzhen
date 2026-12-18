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
