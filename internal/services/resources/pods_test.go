package resources

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestPodInventoryContainerStatesAndStartup(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	notStarted := false
	for _, tt := range []struct {
		name              string
		phase             corev1.PodPhase
		state             corev1.ContainerState
		started           *bool
		age               time.Duration
		wantStatus        string
		starting, problem bool
	}{
		{"running", corev1.PodRunning, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, nil, 10 * time.Minute, "running", false, false},
		{"startup probe", corev1.PodRunning, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, &notStarted, time.Minute, "starting", true, false},
		{"startup probe stalled", corev1.PodRunning, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, &notStarted, 5 * time.Minute, "problem", false, true},
		{"readiness warming up", corev1.PodRunning, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, nil, time.Second, "starting", true, false},
		{"readiness failed", corev1.PodRunning, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, nil, 10 * time.Minute, "problem", false, true},
		{"slow image pull", corev1.PodPending, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}, nil, 10 * time.Minute, "problem", false, true},
		{"creating", corev1.PodPending, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}, nil, time.Second, "starting", true, false},
		{"crash loop", corev1.PodPending, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}, nil, time.Second, "problem", false, true},
		{"image error", corev1.PodPending, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}, nil, time.Second, "problem", false, true},
		{"failed", corev1.PodFailed, corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}}, nil, time.Second, "problem", false, true},
		{"completed", corev1.PodSucceeded, corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}, nil, time.Second, "inactive", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(now.Add(-tt.age))}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Env: []corev1.EnvVar{{Name: "TOKEN", Value: "must-not-appear"}}}}}, Status: corev1.PodStatus{Phase: tt.phase, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: tt.state, Started: tt.started, Ready: tt.name == "running"}}}}
			result := ConvertPod(pod, now)
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(encoded, []byte("must-not-appear")) {
				t.Fatal("inventory exposed container environment")
			}
			if result.Starting != tt.starting || result.Problematic != tt.problem {
				t.Fatalf("starting=%v problem=%v", result.Starting, result.Problematic)
			}
			if result.ContainerCount != 1 || len(result.Containers) != 1 || result.Containers[0].Status != tt.wantStatus {
				t.Fatalf("containers = %#v", result.Containers)
			}
		})
	}
}

func TestPodInventoryAndOverviewReportTerminatingBeforeFailure(t *testing.T) {
	t.Parallel()
	now := time.Unix(4000, 0)
	deleting := metav1.NewTime(now.Add(-time.Second))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(now.Add(-time.Hour)), DeletionTimestamp: &deleting},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{ExitCode: 143},
			}}},
		},
	}
	if summary := PodDetail(pod, nil, now).Summary; !summary.Terminating || summary.Problematic || summary.Starting || summary.Status != "Failed" || summary.Containers[0].Status != "inactive" {
		t.Fatalf("unexpected terminating Pod summary: %+v", summary)
	}
}

func TestPodOwnerRetainsAPIIdentity(t *testing.T) {
	t.Parallel()
	controller := true
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{
		{APIVersion: "example.com/v1", Kind: "Job", Name: "same-name", UID: "not-controller"},
		{APIVersion: "batch/v1", Kind: "Job", Name: "same-name", UID: "batch-job-uid", Controller: &controller},
	}}}
	owner := ConvertPod(pod, time.Now()).Owner
	if owner == nil || owner.APIVersion != "batch/v1" || owner.UID != "batch-job-uid" || owner.Name != "same-name" || owner.Kind != "Job" {
		t.Fatalf("controller identity was lost: %+v", owner)
	}
	encoded, err := json.Marshal(OwnerDTO{Kind: "Job", Name: "legacy"})
	if err != nil || string(encoded) != `{"kind":"Job","name":"legacy"}` {
		t.Fatalf("optional owner identity changed legacy wire shape: %s %v", encoded, err)
	}
}

func TestPodDetailRelatedEventsJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		events []ResourceRef
		want   int
	}{
		{name: "absent", want: 0},
		{name: "empty", events: []ResourceRef{}, want: 0},
		{name: "present", events: []ResourceRef{{Kind: "Event", Name: "scheduled"}}, want: 1},
		{name: "bounded", events: make([]ResourceRef, 101), want: 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(PodDetail(&corev1.Pod{}, tt.events, time.Unix(200, 0)))
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &wire); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"conditions", "containers", "initContainers", "ephemeralContainers", "relatedEvents"} {
				if len(wire[field]) == 0 || wire[field][0] != '[' {
					t.Errorf("%s must serialize as an array, got %s", field, wire[field])
				}
			}
			var events []ResourceRef
			if err := json.Unmarshal(wire["relatedEvents"], &events); err != nil {
				t.Fatal(err)
			}
			if len(events) != tt.want {
				t.Errorf("events count = %d, want %d", len(events), tt.want)
			}
			if tt.want == 1 && events[0].Name != "scheduled" {
				t.Error("event reference was lost")
			}
		})
	}
}

func TestConfigRefDetailedProjectionCarriesOptionalAndKind(t *testing.T) {
	t.Parallel()
	optional := true
	spec := corev1.PodSpec{
		Volumes: []corev1.Volume{
			{Name: "vol-cm", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}, Optional: &optional}}},
			{Name: "vol-secret", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "creds"}}},
			{Name: "vol-projected", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
				{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "projected-cm"}}},
				{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "projected-secret"}, Optional: &optional}},
			}}}},
		},
		ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry"}},
		InitContainers: []corev1.Container{{EnvFrom: []corev1.EnvFromSource{
			{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "init-cm"}}},
			{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "init-secret"}, Optional: &optional}},
		}}},
		Containers: []corev1.Container{{
			EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}}}},
			Env: []corev1.EnvVar{
				{Name: "A", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}, Key: "a", Optional: &optional}}},
				{Name: "B", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "creds"}, Key: "b"}}},
				{Name: "C", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}, Key: "a", Optional: &optional}}},
			},
		}},
	}
	configs := podConfigMapRefsDetailed(spec)
	wantConfigs := []ConfigRefDTO{
		{Name: "init-cm", Kind: "EnvFrom"},
		{Name: "projected-cm", Kind: "Projected"},
		{Name: "settings", Kind: "Env", Optional: true},
		{Name: "settings", Kind: "EnvFrom"},
		{Name: "settings", Kind: "Volume", Optional: true},
	}
	if !reflect.DeepEqual(configs, wantConfigs) {
		t.Fatalf("config refs = %#v want %#v", configs, wantConfigs)
	}
	secrets := podSecretRefsDetailed(spec)
	wantSecrets := []ConfigRefDTO{
		{Name: "creds", Kind: "Env"},
		{Name: "creds", Kind: "Volume"},
		{Name: "init-secret", Kind: "EnvFrom", Optional: true},
		{Name: "projected-secret", Kind: "Projected", Optional: true},
		{Name: "registry", Kind: "ImagePullSecret"},
	}
	if !reflect.DeepEqual(secrets, wantSecrets) {
		t.Fatalf("secret refs = %#v want %#v", secrets, wantSecrets)
	}
	// Flat lists must stay unchanged (inventory parity): same names, sorted.
	if !reflect.DeepEqual(podConfigMapRefs(spec), []string{"init-cm", "projected-cm", "settings"}) {
		t.Fatalf("flat config map names changed: %#v", podConfigMapRefs(spec))
	}
	if !reflect.DeepEqual(podSecretRefs(spec), []string{"creds", "init-secret", "projected-secret", "registry"}) {
		t.Fatalf("flat secret names changed: %#v", podSecretRefs(spec))
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "api", UID: "uid"}, Spec: spec}
	dto := ConvertPod(pod, time.Unix(1000, 0))
	if !reflect.DeepEqual(dto.ConfigMapRefs, configs) || !reflect.DeepEqual(dto.SecretRefs, secrets) {
		t.Fatalf("ConvertPod must expose detailed refs: %#v %#v", dto.ConfigMapRefs, dto.SecretRefs)
	}
	encoded, err := json.Marshal(configs)
	if err != nil || strings.Contains(string(encoded), `"key"`) || strings.Contains(string(encoded), `"value"`) || strings.Contains(string(encoded), `"data"`) {
		t.Fatalf("refs must never carry keys/values/data: %s", encoded)
	}
}

func TestConvertPodProjectsNamedContainerPortsOnly(t *testing.T) {
	t.Parallel()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "api", UID: "uid"},
		Spec: corev1.PodSpec{
			Containers:     []corev1.Container{{Name: "api", Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}, {Name: "grpc", ContainerPort: 9090}, {ContainerPort: 9999}}}},
			InitContainers: []corev1.Container{{Name: "init", Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8081}, {Name: "metrics", ContainerPort: 9100}}}},
		},
	}
	dto := ConvertPod(pod, time.Unix(1000, 0))
	want := []string{"grpc", "http", "metrics"}
	if !reflect.DeepEqual(dto.PortNames, want) {
		t.Fatalf("PortNames = %#v want %#v (sorted, deduped, names only)", dto.PortNames, want)
	}
	encoded, _ := json.Marshal(dto.PortNames)
	if strings.Contains(string(encoded), "8080") || strings.Contains(string(encoded), "9090") {
		t.Fatalf("PortNames must carry names only, never port numbers: %s", encoded)
	}
}

func TestConvertPodProjectsProbePresenceOnly(t *testing.T) {
	t.Parallel()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "api", UID: "uid"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: "api", LivenessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"secret-command"}}}}, ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/private-path"}}}},
				{Name: "sidecar", StartupProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt(9999)}}}},
				{Name: "plain"},
			},
		},
	}
	dto := ConvertPod(pod, time.Unix(1000, 0))
	if !reflect.DeepEqual(dto.ContainerProbes["api"], ContainerProbeDTO{Liveness: true, Readiness: true}) {
		t.Fatalf("api probes = %#v", dto.ContainerProbes["api"])
	}
	if !reflect.DeepEqual(dto.ContainerProbes["sidecar"], ContainerProbeDTO{Startup: true}) {
		t.Fatalf("sidecar probes = %#v", dto.ContainerProbes["sidecar"])
	}
	if _, ok := dto.ContainerProbes["plain"]; ok {
		t.Fatal("container without probes must be omitted")
	}
	encoded, _ := json.Marshal(dto.ContainerProbes)
	for _, prohibited := range []string{"secret-command", "private-path", "9999", "command", "path"} {
		if strings.Contains(string(encoded), prohibited) {
			t.Fatalf("ContainerProbes must carry presence only, leaked %q: %s", prohibited, encoded)
		}
	}
}
