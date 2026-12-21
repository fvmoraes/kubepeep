package aiexport

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Transport is the consumer-defined egress interface. Only the Gateway provides a
// real implementation; the export leaf never opens a connection itself. Preview
// and validation use a disconnected fake so no bytes leave the process.
type Transport interface {
	Send(ctx context.Context, payload []byte) error
}

// ValidatePreview checks the export payload schema before any send: every finding
// must carry a known rule/code and an ephemeral subject alias. A finding without
// an alias would leak a real identity, so it is rejected. This is pure: it performs
// no I/O and never networks.
func ValidatePreview(preview Preview) error {
	for _, finding := range preview.Findings {
		if finding.Rule == "" || finding.Code == "" {
			return fmt.Errorf("aiexport: finding without a known rule/code")
		}
		if !strings.HasPrefix(finding.SubjectAlias, "subj_") {
			return fmt.Errorf("aiexport: finding without an ephemeral subject alias")
		}
		if finding.Certainty == "" || finding.Impact == "" {
			return fmt.Errorf("aiexport: finding without certainty/impact")
		}
	}
	return nil
}

// SendPreview validates and marshals the preview, then hands it to the transport.
// With a disconnected transport this proves the send path is exercised without
// real egress; the leaf itself never opens a connection.
func SendPreview(ctx context.Context, transport Transport, preview Preview) error {
	if err := ValidatePreview(preview); err != nil {
		return err
	}
	payload, err := json.Marshal(preview)
	if err != nil {
		return fmt.Errorf("aiexport: marshal preview: %w", err)
	}
	return transport.Send(ctx, payload)
}
