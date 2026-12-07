package services

import (
	"context"
	"fmt"

	"event_hub/src/models"
	"event_hub/src/utils"
)

// LabelResolver answers which labels an event must carry.
//
// It is the single seam both intake paths depend on. A direct submission and a
// signal-derived event reach labelling through this one interface, so the two
// paths cannot drift into different classification rules.
type LabelResolver interface {
	Resolve(ctx context.Context, event *models.Event) (map[string]string, error)
}

// attachLabels resolves the labels of an event and stores them on the record.
//
// The labels are attached before the event is written, so the repository can
// commit the event row and its label rows in one transaction. Attaching after the
// write would leave a window where a stored event has no labels.
//
// A resolver failure is handled by the same policy that governs a failed write:
// fail-closed refuses the submission, because an unlabelled audit record silently
// defeats every label query. The permissive mode stores the event without labels
// and logs the degradation, so the loss is never silent.
//
// A nil resolver means no label rules are configured; the event is stored
// unlabelled. Production always supplies one.
func attachLabels(ctx context.Context, resolver LabelResolver, event *models.Event, failClosed bool) error {
	if resolver == nil {
		return nil
	}

	resolved, err := resolver.Resolve(ctx, event)
	if err != nil {
		if failClosed {
			utils.Error("label resolution failed, refusing submission", map[string]any{
				"event_id":    event.ID,
				"source":      event.Source,
				"intake_path": event.IntakePath,
				"error":       err.Error(),
			})
			return fmt.Errorf("resolve event labels: %w", err)
		}

		utils.Warn("label resolution failed, storing event without labels", map[string]any{
			"event_id":    event.ID,
			"source":      event.Source,
			"intake_path": event.IntakePath,
			"error":       err.Error(),
		})
		return nil
	}

	// SortedLabels gives the record a stable order, so two responses for the same
	// event are comparable.
	event.Labels = models.SortedLabels(resolved)
	return nil
}
