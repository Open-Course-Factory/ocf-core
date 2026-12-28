package dto

import "github.com/google/uuid"

// LaunchCheckOutput says whether one learner can launch a lab, judged as
// their own launch judges it (GET /scenarios/:id/launch-check).
type LaunchCheckOutput struct {
	UserID     string    `json:"user_id"`
	ScenarioID uuid.UUID `json:"scenario_id"`
	// OrganizationID is the organization the learner's run would be
	// launched in, whose plan pays for it; nil outside any organization.
	OrganizationID *uuid.UUID `json:"organization_id"`
	// CanLaunch: the lab fits the learner when they run nothing else. Reason
	// is the refusal's stable code when it does not, Message says it.
	CanLaunch bool   `json:"can_launch"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
	// FitsNow: a launch would go through right now, given what the learner
	// already runs. NowReason and NowMessage say why not.
	FitsNow    bool   `json:"fits_now"`
	NowReason  string `json:"now_reason,omitempty"`
	NowMessage string `json:"now_message,omitempty"`
	// Needs is what the lab's machines reserve together; absent when the
	// lab was refused before its machines were sized, or runs in the browser.
	Needs *LaunchFootprint `json:"needs,omitempty"`
	// Plan is the learner's plan there; absent without one.
	Plan *LaunchCheckPlan `json:"plan,omitempty"`
	// PathLock names the lab a locked learning path still holds the learner
	// behind; absent when none does. A trainer's start ignores it.
	PathLock *LaunchCheckPathLock `json:"path_lock,omitempty"`
}

// LaunchCheckPathLock is the path that holds a learner, and the lab they
// have to complete first.
type LaunchCheckPathLock struct {
	LearningPathID        uuid.UUID `json:"learning_path_id"`
	PreviousScenarioID    uuid.UUID `json:"previous_scenario_id"`
	PreviousScenarioTitle string    `json:"previous_scenario_title"`
	// Source is "class" for a class's path, "follow" for a path followed.
	Source string `json:"source"`
}

// LaunchFootprint is what a run's machines reserve together.
type LaunchFootprint struct {
	Machines int `json:"machines"`
	CPU      int `json:"cpu"`
	MemoryMB int `json:"memory_mb"`
}

// LaunchCheckPlan is the capacity of the plan a launch check weighed.
type LaunchCheckPlan struct {
	Name        string `json:"name"`
	MaxCPU      int    `json:"max_cpu"`
	MaxMemoryMB int    `json:"max_memory_mb"`
}
