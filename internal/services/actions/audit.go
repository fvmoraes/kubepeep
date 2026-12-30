package actions

import (
	"context"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resourcecatalog"
)

// AuditEvent is deliberately incapable of carrying request bodies, commands,
// tickets, stream data, ports, upstream error text, or Kubernetes object
// identities. Resource contains only a canonical kind from a closed set.
type AuditEvent struct {
	Timestamp time.Time
	Level     string
	Component string
	Operation string
	Resource  string
	Duration  time.Duration
	ErrorCode ErrorCode
}

type AuditSink interface {
	Record(context.Context, AuditEvent)
}

type NoopAuditSink struct{}

func (NoopAuditSink) Record(context.Context, AuditEvent) {}

func recordAudit(ctx context.Context, sink AuditSink, clock Clock, started time.Time, operation string, target MutationTarget, err error) {
	if sink == nil {
		return
	}
	level := "info"
	code := ErrorCodeOf(err)
	if err != nil {
		level = "error"
		if code == "" {
			code = CodeInternal
		}
	}
	now := clock.Now().UTC()
	sink.Record(ctx, AuditEvent{
		Timestamp: now,
		Level:     level,
		Component: "actions",
		Operation: safeMetadata(operation),
		Resource:  auditResourceKind(target.Kind),
		Duration:  nonNegativeDuration(now.Sub(started)),
		ErrorCode: code,
	})
}

// auditKinds is the closed set of kinds an audit event may name: the registered
// Kubernetes kinds. A custom resource kind is user data from the cluster, so it
// is reported as "Custom" and never copied into the log.
var auditKinds = func() map[string]bool {
	kinds := map[string]bool{"Bulk": true}
	for _, resource := range resourcecatalog.All() {
		kinds[resource.Kind] = true
	}
	return kinds
}()

func auditResourceKind(kind string) string {
	switch {
	case kind == "":
		return "Unknown"
	case auditKinds[kind]:
		return kind
	default:
		return "Custom"
	}
}

func nonNegativeDuration(value time.Duration) time.Duration {
	if value < 0 {
		return 0
	}
	return value
}
