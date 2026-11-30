package kubernetes

import (
	"slices"
	"strconv"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDeploymentRollbackUsesOwnedRevisionAndPatchesOnlyImages(t *testing.T) {
	t.Parallel()
	controller := true
	labels := map[string]string{"app": "api"}
	template := func(image, config string) corev1.PodTemplateSpec {
		return corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "api", Image: image, EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: config}}}},
		}}}}
	}
	replicaSet := func(name string, owner types.UID, revision int, image, config string) *appsv1.ReplicaSet {
		return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "payments", Labels: labels, Annotations: map[string]string{deploymentRevisionAnnotation: strconv.Itoa(revision)},
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", UID: owner, Controller: &controller}},
		}, Spec: appsv1.ReplicaSetSpec{Template: template(image, config)}}
	}
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: "api", Namespace: "payments", UID: "deployment-uid", ResourceVersion: "17", Annotations: map[string]string{deploymentRevisionAnnotation: "5"},
	}, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: template("api:5", "current-config")}}
	clientset := fake.NewSimpleClientset(deployment,
		replicaSet("matching-images", deployment.UID, 4, "api:5", "current-config"),
		replicaSet("other-owner", "foreign-uid", 4, "foreign:4", "foreign-config"),
		replicaSet("previous", deployment.UID, 3, "api:3", "previous-config"),
		replicaSet("oldest", deployment.UID, 1, "api:1", "old-config"),
	)
	client := &ActionClient{unary: clientset}
	target := actions.MutationTarget{Namespace: "payments", Name: "api"}
	plan, err := client.PreviewDeploymentRollback(t.Context(), target)
	if err != nil || plan.PreviousRevision != 3 || len(plan.Images) != 1 || plan.Images[0].Previous != "api:3" || len(plan.PreviousConfigMaps) != 1 || plan.PreviousConfigMaps[0] != "previous-config" {
		t.Fatalf("unexpected plan: %+v, %v", plan, err)
	}
	if !slices.Contains(plan.Settings, actions.DeploymentSettingChange{
		Field: "containers.api.envFrom[0].configMap", Current: "current-config", Previous: "previous-config",
	}) {
		t.Fatalf("missing exact comparison of ConfigMap references: %+v", plan.Settings)
	}
	if _, err := client.ApplyDeploymentRollback(t.Context(), target, plan); err != nil {
		t.Fatal(err)
	}
	updated, err := clientset.AppsV1().Deployments("payments").Get(t.Context(), "api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	container := updated.Spec.Template.Spec.Containers[0]
	if container.Image != "api:3" || container.EnvFrom[0].ConfigMapRef.Name != "current-config" {
		t.Fatalf("wrong final container: %+v", container)
	}
}

func TestDeploymentRollbackDoesNotOfferAnUnrecordedRevision(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name     string
		paused   bool
		observed int64
		blocked  string
	}{
		{name: "paused", paused: true, observed: 4, blocked: "paused"},
		{name: "current generation pending", observed: 3, blocked: "pendingRevision"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				Name: "api", Namespace: "payments", Generation: 4, Annotations: map[string]string{deploymentRevisionAnnotation: "3"},
			}, Spec: appsv1.DeploymentSpec{Paused: scenario.paused}, Status: appsv1.DeploymentStatus{ObservedGeneration: scenario.observed}}
			clientset := fake.NewSimpleClientset(deployment)
			client := &ActionClient{unary: clientset}
			plan, err := client.PreviewDeploymentRollback(t.Context(), actions.MutationTarget{Namespace: "payments", Name: "api"})
			if err != nil || plan.Blocked != scenario.blocked || len(plan.Images) != 0 || len(clientset.Actions()) != 1 {
				t.Fatalf("unexpected result for %s: %+v, %v", scenario.name, plan, err)
			}
		})
	}
}
