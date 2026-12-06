package main

import (
	"sort"
	"strings"
	"time"
)

const defaultSchedulerSlots = 3
const maxSchedulerSnapshot = 10000

// Trusted internal snapshot of a task and its verified branch identity.
// LeaseHeld includes expired leases: expiry does not establish safe release.
// Eligible means dependencies and authorization were checked by the caller.
// This is a planning input, never an HTTP request or a send authorization.
type schedulerEntry struct {
	TenantID   string
	Task       taskRecord
	Branch     verifiedBranch
	LeaseHeld  bool
	Eligible   bool
	Priority   int
	EnqueuedAt time.Time
}

type schedulerCandidate struct {
	TenantID   string
	ProjectID  string
	TaskID     string
	Revision   uint64
	Branch     verifiedBranch
}

type schedulerProject struct {
	tenant  string
	project string
}

// A CI wait frees an execution slot, not the branch or project fence.
// Unknown or suspended execution is conservatively counted until the
// trusted owner reconciles it. Terminal tasks with retained leases also
// count: STOPPED does not imply that an external writer has stopped.
func schedulerOccupiesSlot(e schedulerEntry) bool {
	switch e.Task.State {
	case taskReady, taskAwaitApproval, taskDeveloping, taskHandoffRequired, taskHandoffReady:
		return true
	case taskQueued, taskPaused, taskOffline, taskNeedHuman, taskStopped, taskCompleted:
		return e.LeaseHeld
	default:
		return false
	}
}

// Deterministic selection from a complete, consistent internal snapshot.
// No lease acquisition, browser interaction, state transition or approval
// happens here. A transactional coordinator must revalidate all facts and
// capacity under locks before reserving any selected candidate.
func planSchedulerCandidates(entries []schedulerEntry, limit int) ([]schedulerCandidate, error) {
	if limit < 1 || limit > defaultSchedulerSlots || len(entries) > maxSchedulerSnapshot {
		return nil, errResourceInvalid
	}
	seen := make(map[string]bool, len(entries))
	occupied := make(map[schedulerProject]bool)
	blockedProjects := make(map[schedulerProject]bool)
	blockedBranches := make(map[verifiedBranch]bool)
	queue := make([]schedulerEntry, 0, len(entries))
	for _, e := range entries {
		if !resourceUUID.MatchString(e.TenantID) || !resourceUUID.MatchString(e.Task.ID) ||
			!resourceUUID.MatchString(e.Task.ProjectID) || !e.Task.snapshot().valid() ||
			e.Task.Revision >= uint64(1<<63-1) || e.Branch.repositoryID <= 0 ||
			e.Branch.branch == "" || len(e.Branch.branch) > 255 ||
			strings.TrimSpace(e.Branch.branch) != e.Branch.branch ||
			e.EnqueuedAt.IsZero() || e.Priority < 0 || e.Priority > 100 || seen[e.Task.ID] {
			return nil, errResourceInvalid
		}
		seen[e.Task.ID] = true
		p := schedulerProject{e.TenantID, e.Task.ProjectID}
		if schedulerOccupiesSlot(e) {
			occupied[p] = true
		}
		if e.LeaseHeld || (e.Task.State != taskQueued && !e.Task.snapshot().terminal()) {
			blockedProjects[p] = true
			blockedBranches[e.Branch] = true
		}
		if e.Task.State == taskQueued && e.Eligible && !e.LeaseHeld {
			queue = append(queue, e)
		}
	}
	sort.Slice(queue, func(i, j int) bool {
		a, b := queue[i], queue[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if !a.EnqueuedAt.Equal(b.EnqueuedAt) {
			return a.EnqueuedAt.Before(b.EnqueuedAt)
		}
		return a.Task.ID < b.Task.ID
	})
	out := make([]schedulerCandidate, 0, limit)
	for _, e := range queue {
		if len(occupied) >= limit {
			break
		}
		p := schedulerProject{e.TenantID, e.Task.ProjectID}
		if blockedProjects[p] || blockedBranches[e.Branch] {
			continue
		}
		out = append(out, schedulerCandidate{
			TenantID: e.TenantID, ProjectID: e.Task.ProjectID,
			TaskID: e.Task.ID, Revision: e.Task.Revision, Branch: e.Branch,
		})
		occupied[p] = true
		blockedProjects[p] = true
		blockedBranches[e.Branch] = true
	}
	return out, nil
}
