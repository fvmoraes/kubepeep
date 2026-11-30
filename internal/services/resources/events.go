package resources

import (
	"time"

	corev1 "k8s.io/api/core/v1"
)

type EventDTO struct {
	// Name identifies the Event itself, not the involved object. It lets a
	// deleted watch event remove the exact item from a cached snapshot.
	Name             string  `json:"name"`
	UID              string  `json:"uid"`
	ObjectAPIVersion string  `json:"objectAPIVersion"`
	ObjectNamespace  string  `json:"objectNamespace"`
	ObjectUID        string  `json:"objectUid"`
	Timestamp        *string `json:"timestamp"`
	Namespace        string  `json:"namespace"`
	ObjectKind       string  `json:"objectKind"`
	ObjectName       string  `json:"objectName"`
	Reason           string  `json:"reason"`
	Message          string  `json:"message"`
	Count            int64   `json:"count"`
	Source           *string `json:"source"`
	Type             string  `json:"type"`
}

func (EventDTO) resourceListItem() {}

// The Event's own namespace, not ObjectNamespace: the fan-out this filter
// replaces is keyed by where the Event object lives.
func (dto EventDTO) ListNamespace() string { return dto.Namespace }

func ConvertEvent(value *corev1.Event, redactor TextRedactor) EventDTO {
	message := EventMessage(value.Message, redactor)
	reason := sanitizeText(value.Reason, maximumMessageBytes)
	count := int64(value.Count)
	if value.Series != nil && int64(value.Series.Count) > count {
		count = int64(value.Series.Count)
	}
	if count < 0 {
		count = 0
	}
	typeName := value.Type
	if typeName != corev1.EventTypeNormal && typeName != corev1.EventTypeWarning {
		typeName = "Unknown"
	}
	return EventDTO{
		Name: value.Name, UID: string(value.UID),
		ObjectAPIVersion: value.InvolvedObject.APIVersion, ObjectNamespace: value.InvolvedObject.Namespace, ObjectUID: string(value.InvolvedObject.UID),
		Timestamp: eventTimestamp(value), Namespace: value.Namespace,
		ObjectKind: value.InvolvedObject.Kind, ObjectName: value.InvolvedObject.Name,
		Reason: reason, Message: message, Count: count,
		Source: eventSource(value), Type: typeName,
	}
}

// EventMessage applies the same redaction and size limit wherever Events are shown.
func EventMessage(message string, redactor TextRedactor) string {
	if redactor != nil {
		message = redactor.Redact(message)
	}
	return sanitizeText(message, maximumMessageBytes)
}

func eventTimestamp(value *corev1.Event) *string {
	var timestamp time.Time
	switch {
	case value.Series != nil && !value.Series.LastObservedTime.IsZero():
		timestamp = value.Series.LastObservedTime.Time
	case !value.LastTimestamp.IsZero():
		timestamp = value.LastTimestamp.Time
	case !value.EventTime.IsZero():
		timestamp = value.EventTime.Time
	case !value.FirstTimestamp.IsZero():
		timestamp = value.FirstTimestamp.Time
	case !value.CreationTimestamp.IsZero():
		timestamp = value.CreationTimestamp.Time
	default:
		return nil
	}
	formatted := timestamp.UTC().Format(time.RFC3339)
	return &formatted
}

func eventSource(value *corev1.Event) *string {
	source := value.ReportingController
	if source == "" {
		source = value.Source.Component
	}
	return nullableSanitized(source, maximumMessageBytes)
}
