package store

import "testing"

func TestDeleteServerDisablesOrphanedJobs(t *testing.T) {
	s, id := trafficStore(t)
	if id != 1 {
		t.Fatal(id)
	}
	monitorID, err := s.CreateMonitor(Monitor{Name: "probe", ServerID: id, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateMonitor(Monitor{Name: "other", ServerID: 2, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, job := range []CronTask{
		{Name: "one", ServerIDs: " 01 , 1", Enabled: true},
		{Name: "mixed", ServerIDs: "10, 1，2,1", Enabled: true},
		{Name: "other", ServerIDs: "10", Enabled: true},
		{Name: "paused", ServerIDs: "1,2", Enabled: false},
	} {
		if _, err = s.CreateCronTask(job); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.DeleteServer(id); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.ListCronTasks()
	if err != nil || len(jobs) != 4 {
		t.Fatal(jobs, err)
	}
	for i, ids := range []string{"", "10,2", "10", "2"} {
		wantEnabled := i == 1 || i == 2
		if jobs[i].ServerIDs != ids || jobs[i].Enabled != wantEnabled {
			t.Fatal(jobs[i])
		}
	}
	monitors, err := s.ListMonitors()
	if err != nil || len(monitors) != 2 || monitors[0].ID != monitorID || monitors[0].Enabled || monitors[0].Revision != 1 || !monitors[1].Enabled {
		t.Fatal(monitors, err)
	}
}
