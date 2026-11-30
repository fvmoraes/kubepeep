// Package podhealth assesses the current Kubernetes Pod state for inventory
// and attention views.
package podhealth

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ControllingOwner returns a copy of the owner reference flagged as
// controller, or nil when there is none. Callers decide their own fallback
// (dashboard refuses to guess; the resource list falls back to the first
// reference to preserve historical behavior).
func ControllingOwner(references []metav1.OwnerReference) *metav1.OwnerReference {
	for index := range references {
		if references[index].Controller != nil && *references[index].Controller {
			selected := references[index]
			return &selected
		}
	}
	return nil
}

const (
	pendingGrace      = 5 * time.Minute
	startingGrace     = 2 * time.Minute
	readinessGrace    = 30 * time.Second
	restartProblemMin = 3
)

type Assessment struct {
	Starting      bool
	Terminating   bool
	ProblemReason string
	warningGrace  bool
}

func (assessment Assessment) Transitional() bool {
	return assessment.Starting || assessment.Terminating
}

func (assessment Assessment) SuppressWarningEvents() bool {
	return assessment.Transitional() || assessment.warningGrace
}

// A warning adds detail to an ongoing failure. A recovered or otherwise
// healthy Pod keeps warnings in its history without becoming a current problem.
func (assessment Assessment) HasOngoingFailure() bool {
	return assessment.ProblemReason != "" && !assessment.SuppressWarningEvents()
}

// ReadySince returns the latest positive Ready transition reported by Kubernetes.
func ReadySince(pod *corev1.Pod) time.Time {
	var readySince time.Time
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue && condition.LastTransitionTime.Time.After(readySince) {
			readySince = condition.LastTransitionTime.Time
		}
	}
	return readySince
}

// Assess gives deletion precedence and bounds startup by Pod age, even when a
// container sits in ContainerCreating or never passes its startup probe.
func Assess(pod *corev1.Pod, now time.Time) Assessment {
	if pod == nil {
		return Assessment{}
	}
	if pod.DeletionTimestamp != nil {
		return Assessment{Terminating: true}
	}
	phase := pod.Status.Phase
	if phase == corev1.PodSucceeded {
		return Assessment{}
	}
	if phase == corev1.PodFailed || pod.Status.Reason == "Evicted" {
		return Assessment{ProblemReason: "Failed"}
	}
	grace := startingGrace
	if phase == corev1.PodPending {
		grace = pendingGrace
	}
	created := pod.CreationTimestamp.Time
	if created.IsZero() && pod.Status.StartTime != nil {
		created = pod.Status.StartTime.Time
	}
	duringStartup := recent(created, now, grace)
	ready := 0
	restarts := int64(0)
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses} {
		for _, status := range statuses {
			if reason := containerProblem(status, duringStartup); reason != "" {
				return Assessment{ProblemReason: reason}
			}
			restarts += int64(max(status.RestartCount, 0))
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.Ready && (status.Started == nil || *status.Started) {
			ready++
		}
	}
	notReady := ready < max(len(pod.Spec.Containers), len(pod.Status.ContainerStatuses))
	recentReadinessChange := false
	for _, condition := range pod.Status.Conditions {
		switch condition.Type {
		case corev1.PodScheduled:
			if !duringStartup && condition.Status == corev1.ConditionFalse && condition.Reason == "Unschedulable" {
				return Assessment{ProblemReason: condition.Reason}
			}
		case corev1.PodReady:
			if condition.Status != corev1.ConditionTrue {
				notReady = true
				recentReadinessChange = recent(condition.LastTransitionTime.Time, now, readinessGrace)
			}
		}
	}
	if restarts >= restartProblemMin && (phase != corev1.PodRunning || notReady) {
		return Assessment{ProblemReason: "HighRestarts"}
	}
	switch phase {
	case corev1.PodPending:
		if duringStartup {
			return Assessment{Starting: true}
		}
		if !created.IsZero() && !created.After(now) {
			return Assessment{ProblemReason: "Pending"}
		}
	case corev1.PodRunning:
		if notReady {
			if duringStartup {
				return Assessment{Starting: true}
			}
			if !recentReadinessChange {
				return Assessment{ProblemReason: "NotReady"}
			}
		}
	case corev1.PodUnknown:
		return Assessment{ProblemReason: "Unknown"}
	}
	return Assessment{warningGrace: duringStartup || recentReadinessChange}
}

func containerProblem(status corev1.ContainerStatus, duringStartup bool) string {
	if waiting := status.State.Waiting; waiting != nil {
		switch waiting.Reason {
		case "CrashLoopBackOff", "ImagePullBackOff", "InvalidImageName", "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			return waiting.Reason
		case "", "ContainerCreating", "PodInitializing":
			// These are expected until the Pod's startup grace expires.
		default:
			if !duringStartup || status.RestartCount > 1 {
				return waiting.Reason
			}
		}
	}
	if terminated := status.State.Terminated; terminated != nil && terminated.ExitCode != 0 {
		if terminated.Reason == "OOMKilled" {
			return terminated.Reason
		}
		if !duringStartup || status.RestartCount > 1 {
			return "ContainerExited"
		}
	}
	return ""
}

func recent(at, now time.Time, duration time.Duration) bool {
	return !at.IsZero() && !now.Before(at) && now.Sub(at) < duration
}
