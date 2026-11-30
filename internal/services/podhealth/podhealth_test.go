package podhealth

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestControllingOwnerPicksControllerAndCopies(t *testing.T) {
	controller := true
	references := []metav1.OwnerReference{
		{Kind: "ReplicaSet", Name: "rs", UID: "u1"},
		{Kind: "Deployment", Name: "deploy", UID: "u2", Controller: &controller},
	}
	selected := ControllingOwner(references)
	if selected == nil || selected.Kind != "Deployment" {
		t.Fatalf("controlling owner = %+v", selected)
	}
	selected.Name = "mutated"
	if references[1].Name != "deploy" {
		t.Fatal("ControllingOwner must return a copy")
	}
	if ControllingOwner(references[:1]) != nil {
		t.Fatal("no controller reference must yield nil")
	}
	if ControllingOwner(nil) != nil {
		t.Fatal("nil references must yield nil")
	}
}

func TestAssessUsesBoundedLifecycleAndSustainedEvidence(t *testing.T) {
	t.Parallel()
	now := time.Unix(10000, 0)
	ready := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	waiting := func(reason string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}
	}
	tests := []struct {
		name        string
		phase       corev1.PodPhase
		age         time.Duration
		container   corev1.ContainerStatus
		deleting    bool
		condition   *corev1.PodCondition
		starting    bool
		problem     string
		ignoreEvent bool
	}{
		{name: "recent healthy", phase: corev1.PodRunning, age: time.Minute, container: ready, ignoreEvent: true},
		{name: "established healthy", phase: corev1.PodRunning, age: time.Hour, container: ready},
		{name: "creating", phase: corev1.PodPending, age: time.Minute, container: waiting("ContainerCreating"), starting: true, ignoreEvent: true},
		{name: "initial image pull error", phase: corev1.PodPending, age: time.Minute, container: waiting("ErrImagePull"), starting: true, ignoreEvent: true},
		{name: "image pull backoff", phase: corev1.PodPending, age: time.Minute, container: waiting("ImagePullBackOff"), problem: "ImagePullBackOff"},
		{name: "stalled pending", phase: corev1.PodPending, age: pendingGrace, container: waiting("ContainerCreating"), problem: "Pending"},
		{name: "crash loop", phase: corev1.PodRunning, age: time.Second, container: waiting("CrashLoopBackOff"), problem: "CrashLoopBackOff"},
		{name: "terminated Pod", phase: corev1.PodFailed, age: time.Second, problem: "Failed"},
		{name: "deleting takes precedence", phase: corev1.PodFailed, age: time.Minute, container: waiting("CrashLoopBackOff"), deleting: true, ignoreEvent: true},
		{name: "warming readiness", phase: corev1.PodRunning, age: time.Minute, starting: true, ignoreEvent: true},
		{name: "sustained unready", phase: corev1.PodRunning, age: startingGrace, problem: "NotReady"},
		{name: "brief readiness transition", phase: corev1.PodRunning, age: time.Hour, container: ready, condition: &corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: metav1.NewTime(now.Add(-5 * time.Second))}, ignoreEvent: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(now.Add(-test.age))},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status:     corev1.PodStatus{Phase: test.phase, ContainerStatuses: []corev1.ContainerStatus{test.container}},
			}
			if test.deleting {
				pod.DeletionTimestamp = &metav1.Time{Time: now}
			}
			if test.condition != nil {
				pod.Status.Conditions = []corev1.PodCondition{*test.condition}
			}
			got := Assess(pod, now)
			if got.Starting != test.starting || got.Terminating != test.deleting || got.ProblemReason != test.problem || got.SuppressWarningEvents() != test.ignoreEvent {
				t.Fatalf("unexpected assessment: %+v", got)
			}
		})
	}
}
