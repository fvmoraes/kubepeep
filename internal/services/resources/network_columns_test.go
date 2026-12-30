package resources

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

var created = metav1.NewTime(time.Date(2026, time.March, 1, 10, 30, 0, 0, time.UTC))

func TestIngressColumnsClassHostsAddressesAndAge(t *testing.T) {
	t.Parallel()
	className := "nginx"
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop", CreationTimestamp: created},
		Spec: networkingv1.IngressSpec{IngressClassName: &className, Rules: []networkingv1.IngressRule{
			{Host: "a.example.test"}, {Host: "b.example.test"}, {Host: "a.example.test"}, {},
		}},
		Status: networkingv1.IngressStatus{LoadBalancer: networkingv1.IngressLoadBalancerStatus{Ingress: []networkingv1.IngressLoadBalancerIngress{
			{IP: "203.0.113.10"}, {Hostname: "lb.example.test"}, {IP: "2001:db8::1"}, {IP: "203.0.113.10"},
		}}},
	}
	dto, err := ConvertIngress(ingress)
	if err != nil {
		t.Fatal(err)
	}
	if dto.ClassName == nil || *dto.ClassName != "nginx" || dto.ClassLegacy {
		t.Fatalf("class = %v legacy=%v", dto.ClassName, dto.ClassLegacy)
	}
	if strings.Join(dto.Hosts, ",") != "a.example.test,b.example.test" {
		t.Fatalf("hosts must be unique and keep rule order: %v", dto.Hosts)
	}
	if strings.Join(dto.Addresses, ",") != "2001:db8::1,203.0.113.10,lb.example.test" {
		t.Fatalf("addresses must cover IPs, hostnames and IPv6 once each, sorted: %v", dto.Addresses)
	}
	if dto.CreatedAt != "2026-03-01T10:30:00Z" {
		t.Fatalf("createdAt = %q", dto.CreatedAt)
	}
}

func TestIngressClassFallsBackToTheLegacyAnnotationAndPrefersTheSpec(t *testing.T) {
	t.Parallel()
	legacy := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "shop", Annotations: map[string]string{"kubernetes.io/ingress.class": " traefik "}}}
	dto, err := ConvertIngress(legacy)
	if err != nil || dto.ClassName == nil || *dto.ClassName != "traefik" || !dto.ClassLegacy {
		t.Fatalf("legacy annotation: %#v / %v", dto, err)
	}
	spec := "nginx"
	both := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "both", Namespace: "shop", Annotations: map[string]string{"kubernetes.io/ingress.class": "traefik"}}, Spec: networkingv1.IngressSpec{IngressClassName: &spec}}
	dto, _ = ConvertIngress(both)
	if *dto.ClassName != "nginx" || dto.ClassLegacy {
		t.Fatalf("spec.ingressClassName must win over the annotation: %v legacy=%v", *dto.ClassName, dto.ClassLegacy)
	}
	none, _ := ConvertIngress(&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "none", Namespace: "shop", Annotations: map[string]string{"kubernetes.io/ingress.class": "  "}}})
	if none.ClassName != nil {
		t.Fatalf("a blank annotation is not a class: %v", *none.ClassName)
	}
	if none.Hosts == nil || none.Addresses == nil {
		t.Fatal("empty lists must serialize as [] not null")
	}
}

func TestServiceColumnsCoverEveryServiceType(t *testing.T) {
	t.Parallel()
	port := func(number int32, nodePort int32) corev1.ServicePort {
		return corev1.ServicePort{Port: number, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt32(number), NodePort: nodePort}
	}
	cases := []struct {
		name  string
		spec  corev1.ServiceSpec
		state corev1.ServiceStatus
		check func(t *testing.T, dto ServiceDTO)
	}{
		{name: "clusterip", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1", ClusterIPs: []string{"10.0.0.1"}, Ports: []corev1.ServicePort{port(80, 0)}}, check: func(t *testing.T, dto ServiceDTO) {
			if dto.Type != "ClusterIP" || dto.Headless || strings.Join(dto.ClusterIPs, ",") != "10.0.0.1" {
				t.Fatalf("%#v", dto)
			}
		}},
		{name: "dual stack", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1", ClusterIPs: []string{"10.0.0.1", "fd00::1"}, Ports: []corev1.ServicePort{port(80, 0)}}, check: func(t *testing.T, dto ServiceDTO) {
			if strings.Join(dto.ClusterIPs, ",") != "10.0.0.1,fd00::1" {
				t.Fatalf("dual stack must keep both families: %v", dto.ClusterIPs)
			}
		}},
		{name: "single clusterIP only", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.7"}, check: func(t *testing.T, dto ServiceDTO) {
			if strings.Join(dto.ClusterIPs, ",") != "10.0.0.7" {
				t.Fatalf("spec.clusterIP must be used when clusterIPs is empty: %v", dto.ClusterIPs)
			}
		}},
		{name: "headless", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: corev1.ClusterIPNone, ClusterIPs: []string{corev1.ClusterIPNone}}, check: func(t *testing.T, dto ServiceDTO) {
			if !dto.Headless {
				t.Fatal("clusterIP None must be reported as headless")
			}
			// "None" is the value the API reports. It is kept for compatibility
			// with the workspace detail; Headless is the typed signal the list uses.
			if len(dto.ClusterIPs) != 1 || dto.ClusterIPs[0] != "None" {
				t.Fatalf("clusterIPs = %v", dto.ClusterIPs)
			}
		}},
		{name: "nodeport", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, ClusterIP: "10.0.0.2", Ports: []corev1.ServicePort{port(80, 30080), port(443, 30443)}}, check: func(t *testing.T, dto ServiceDTO) {
			if len(dto.Ports) != 2 || dto.Ports[0].NodePort == nil || *dto.Ports[0].NodePort != 30080 {
				t.Fatalf("%#v", dto.Ports)
			}
		}},
		{name: "loadbalancer with ip and hostname", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, ClusterIP: "10.0.0.3", ExternalIPs: []string{"198.51.100.4"}, Ports: []corev1.ServicePort{port(80, 31000)}},
			state: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{{IP: "203.0.113.9"}, {Hostname: "elb.example.test"}}}},
			check: func(t *testing.T, dto ServiceDTO) {
				if strings.Join(dto.LoadBalancerAddresses, ",") != "203.0.113.9,elb.example.test" || strings.Join(dto.ExternalIPs, ",") != "198.51.100.4" {
					t.Fatalf("%#v", dto)
				}
			}},
		{name: "externalname", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "db.example.test"}, check: func(t *testing.T, dto ServiceDTO) {
			if dto.Type != "ExternalName" || dto.ExternalName != "db.example.test" || len(dto.ClusterIPs) != 0 {
				t.Fatalf("%#v", dto)
			}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc", Namespace: "shop", CreationTimestamp: created}, Spec: test.spec, Status: test.state}
			dto := ConvertService(service)
			if dto.CreatedAt != "2026-03-01T10:30:00Z" {
				t.Fatalf("createdAt = %q", dto.CreatedAt)
			}
			encoded, _ := json.Marshal(dto)
			if strings.Contains(string(encoded), `"externalIPs":null`) || strings.Contains(string(encoded), `"loadBalancerAddresses":null`) || strings.Contains(string(encoded), `"clusterIPs":null`) {
				t.Fatalf("lists must serialize as [] not null: %s", encoded)
			}
			test.check(t, dto)
		})
	}
}

func TestEndpointsListAddressesPortsAndAvailability(t *testing.T) {
	t.Parallel()
	endpoints := &corev1.Endpoints{ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "shop", CreationTimestamp: created}, Subsets: []corev1.EndpointSubset{
		{
			Addresses:         []corev1.EndpointAddress{{IP: "10.0.0.1"}, {IP: "10.0.0.2"}},
			NotReadyAddresses: []corev1.EndpointAddress{{IP: "10.0.0.3"}},
			Ports:             []corev1.EndpointPort{{Port: 8080, Protocol: corev1.ProtocolTCP}, {Port: 9090, Protocol: corev1.ProtocolTCP}},
		},
		{Addresses: []corev1.EndpointAddress{{IP: "10.0.1.1"}}},
	}}
	dto := ConvertEndpoints(endpoints, created.Add(48*time.Hour))
	if dto.ReadyCount != 3 || dto.NotReadyCount != 1 {
		t.Fatalf("counts = %d/%d", dto.ReadyCount, dto.NotReadyCount)
	}
	if len(dto.Endpoints) != 7 {
		t.Fatalf("entries = %d, want 3 addresses x 2 ports + 1 address without ports", len(dto.Endpoints))
	}
	notReady := 0
	for _, entry := range dto.Endpoints {
		if !entry.Ready {
			notReady++
			if entry.Address != "10.0.0.3" {
				t.Fatalf("wrong not-ready address %s", entry.Address)
			}
		}
	}
	if notReady != 2 {
		t.Fatalf("the not-ready address must keep its availability for each port: %d", notReady)
	}
	if dto.CreatedAt != "2026-03-01T10:30:00Z" || dto.AgeSeconds != 48*3600 {
		t.Fatalf("age is counted from creation: createdAt=%q age=%d", dto.CreatedAt, dto.AgeSeconds)
	}
	if dto.Truncated {
		t.Fatal("a small object is not truncated")
	}
}

func TestEndpointsEntriesAreBoundedButCountsStayExact(t *testing.T) {
	t.Parallel()
	addresses := make([]corev1.EndpointAddress, 200)
	for index := range addresses {
		addresses[index] = corev1.EndpointAddress{IP: "10.1.0." + string(rune('0'+index%10))}
	}
	dto := ConvertEndpoints(&corev1.Endpoints{ObjectMeta: metav1.ObjectMeta{Name: "big", Namespace: "shop"}, Subsets: []corev1.EndpointSubset{{Addresses: addresses, Ports: []corev1.EndpointPort{{Port: 80, Protocol: corev1.ProtocolTCP}}}}}, time.Now())
	if len(dto.Endpoints) != maximumEndpointListEntries || !dto.Truncated || dto.ReadyCount != 200 {
		t.Fatalf("entries=%d truncated=%v ready=%d", len(dto.Endpoints), dto.Truncated, dto.ReadyCount)
	}
}

func TestEndpointsWithoutSubsetsSerializeAsEmptyLists(t *testing.T) {
	t.Parallel()
	dto := ConvertEndpoints(&corev1.Endpoints{ObjectMeta: metav1.ObjectMeta{Name: "none", Namespace: "shop"}}, time.Now())
	encoded, _ := json.Marshal(dto)
	if strings.Contains(string(encoded), "null") {
		t.Fatalf("no null lists: %s", encoded)
	}
}
