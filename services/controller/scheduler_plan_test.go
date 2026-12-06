package main

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func schedulerFixtureEntry(n int) schedulerEntry {
	return schedulerEntry{
		TenantID: "00000000-0000-4000-8000-000000009000",
		Task: taskRecord{
			ID:        fmt.Sprintf("00000000-0000-4000-8000-%012d", 9100+n),
			ProjectID: fmt.Sprintf("00000000-0000-4000-8000-%012d", 9200+n),
			State:     taskQueued,
			Count:     1,
			Max:       5,
			Revision:  uint64(n),
		},
		Branch:     verifiedBranch{repositoryID: int64(n + 1), branch: "main"},
		Eligible:   true,
		EnqueuedAt: time.Unix(1700000000+int64(n), 0),
	}
}

func TestSchedulerCandidateCapacityAndOrdering(t *testing.T) {
	entries := make([]schedulerEntry, 10)
	for i := range entries {
		entries[i] = schedulerFixtureEntry(i)
	}
	entries[7].Priority = 10
	entries[8].Eligible = false
	entries[9].Priority = 10
	got, err := planSchedulerCandidates(entries, defaultSchedulerSlots)
	if err != nil || len(got) != 3 {
		t.Fatal("capacity or selection failed", err)
	}
	for i, n := range []int{7, 9, 0} {
		if got[i].TaskID != entries[n].Task.ID || got[i].Revision != entries[n].Task.Revision {
			t.Fatal("priority, FIFO or revision binding failed")
		}
	}
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	again, err := planSchedulerCandidates(entries, 3)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatal("selection depends on snapshot order")
	}
}

func TestSchedulerCandidateWaitCIAndFences(t *testing.T) {
	wait := schedulerFixtureEntry(0)
	wait.Task.State = taskWaitCI
	wait.Task.CodeSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	wait.LeaseHeld = true
	active := schedulerFixtureEntry(1)
	active.Task.State = taskDeveloping
	active.LeaseHeld = true
	sameBranch := schedulerFixtureEntry(2)
	sameBranch.TenantID = "00000000-0000-4000-8000-000000009001"
	sameBranch.Branch = wait.Branch
	sameProject := schedulerFixtureEntry(3)
	sameProject.Task.ProjectID = wait.Task.ProjectID
	free := schedulerFixtureEntry(4)
	stopped := schedulerFixtureEntry(5)
	stopped.Task.State = taskStopped
	stopped.LeaseHeld = true
	other := schedulerFixtureEntry(6)
	entries := []schedulerEntry{wait, active, sameBranch, sameProject, free, stopped, other}
	got, err := planSchedulerCandidates(entries, 3)
	if err != nil || len(got) != 1 || got[0].TaskID != free.Task.ID {
		t.Fatal("CI wait slot release, retained lease or tenant fence failed", err)
	}
	stopped.LeaseHeld = false
	entries[5] = stopped
	got, err = planSchedulerCandidates(entries, 3)
	if err != nil || len(got) != 2 || got[1].TaskID != other.Task.ID {
		t.Fatal("reconciled terminal lease did not free capacity", err)
	}
}

func TestSchedulerCandidateRejections(t *testing.T) {
	a := schedulerFixtureEntry(0)
	b := schedulerFixtureEntry(1)
	b.Branch = a.Branch
	b.TenantID = "00000000-0000-4000-8000-000000009002"
	got, err := planSchedulerCandidates([]schedulerEntry{a, b}, 3)
	if err != nil || len(got) != 1 || got[0].TaskID != a.Task.ID {
		t.Fatal("same branch selected twice")
	}
	for _, state := range []taskState{taskPaused, taskOffline, taskNeedHuman, taskStopped, taskCompleted, taskCIFailed, taskAwaitApproval} {
		c := schedulerFixtureEntry(2)
		c.Task.State = state
		c.Task.CodeSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		got, err := planSchedulerCandidates([]schedulerEntry{c}, 3)
		if err != nil || len(got) != 0 {
			t.Fatal("nonqueued task selected", state, err)
		}
	}
	for _, limit := range []int{0, 4} {
		if got, err := planSchedulerCandidates([]schedulerEntry{a}, limit); err == nil || got != nil {
			t.Fatal("invalid capacity accepted")
		}
	}
	if got, err := planSchedulerCandidates([]schedulerEntry{a, a}, 3); err == nil || got != nil {
		t.Fatal("duplicate snapshot accepted")
	}
	a.TenantID = "invalid"
	if got, err := planSchedulerCandidates([]schedulerEntry{a}, 3); err == nil || got != nil {
		t.Fatal("invalid tenant accepted")
	}
}
