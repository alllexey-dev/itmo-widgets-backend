package summary

import (
	"context"
	"log/slog"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Views are what users see of the AI summaries (ports.TeacherSummaries). A summary is shown when it has content, is
// not hidden and the teacher is still eligible. Callers hold the transaction.
type Views struct {
	store *Store
	log   *slog.Logger
}

var _ ports.TeacherSummaries = (*Views)(nil)

func (v *Views) Shown(ctx context.Context, teacherISU int) (*wire.TeacherSummary, error) {
	row, err := v.store.find(ctx, teacherISU)
	if err != nil || row == nil || row.HiddenAt != nil || row.InputHash == nil {
		return nil, err
	}
	return v.content(*row), nil
}

// Levels are in the order of isus; teachers without a shown confident summary are left out.
func (v *Views) Levels(ctx context.Context, isus []int) ([]wire.TeacherSummaryLevel, error) {
	levels, err := v.store.shownLevels(ctx, isus)
	if err != nil {
		return nil, err
	}
	out := []wire.TeacherSummaryLevel{}
	for _, isu := range isus {
		if level, ok := levels[isu]; ok {
			out = append(out, wire.TeacherSummaryLevel{TeacherISU: isu, Level: level})
		}
	}
	return out, nil
}

// content is the stored content whether shown or not; nil without content or when it is unreadable.
func (v *Views) content(row summaryRow) *wire.TeacherSummary {
	if row.content == nil {
		return nil
	}
	stored := readStored(*row.content)
	if stored == nil || row.ContentCount == nil || row.Level == nil || row.Confidence == nil || row.GeneratedAt == nil {
		v.log.Warn("AI summary content unreadable", "teacher", row.TeacherISU)
		return nil
	}
	scales := make([]wire.TeacherSummaryScale, len(stored.Scales))
	for i, s := range stored.Scales {
		scales[i] = wire.TeacherSummaryScale{Kind: s.Kind, Value: s.Value, Reason: s.Reason}
	}
	return &wire.TeacherSummary{
		ReviewCount: *row.ContentCount,
		Description: stored.Description,
		Pros:        stored.Pros,
		Cons:        stored.Cons,
		Tags:        stored.Tags,
		Scales:      scales,
		Level:       *row.Level,
		Confidence:  *row.Confidence,
		GeneratedAt: jsonx.NewInstant(*row.GeneratedAt),
	}
}

// readStored is nil unless content is a complete summary of the known format.
func readStored(content string) *StoredSummary {
	var stored StoredSummary
	if err := jsonx.Unmarshal([]byte(content), &stored); err != nil {
		return nil
	}
	if stored.Format != StoredFormat || len(stored.Scales) != len(scaleKinds) {
		return nil
	}
	kinds := make([]wire.SummaryScaleKind, len(stored.Scales))
	for i, s := range stored.Scales {
		kinds[i] = s.Kind
		if (s.Reason == nil) != (s.Value == wire.SummaryScaleValueNotEnoughData) {
			return nil
		}
	}
	for i, k := range scaleKinds {
		if kinds[i] != k.kind {
			return nil
		}
	}
	return &stored
}
