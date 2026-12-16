package queue

import (
	"context"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Queue order between section and manual entries of one lesson's auto queue (docs/contracts/sport-automation.md,
// Sections; Kotlin SportAutoQueueOrder). It receives the queue in FIFO order (created_at, then id) and returns the
// order attempts, transfers and the positions users see follow; every element stays exactly once. Chosen by
// SPORT_SECTION_QUEUE_ORDER: ALTERNATING (the default) or FIFO.

// QueueOrder names an order strategy as config.SportSections.QueueOrder holds it.
type QueueOrder string

const (
	QueueOrderAlternating QueueOrder = "ALTERNATING"
	QueueOrderFIFO        QueueOrder = "FIFO"
)

// orderQueue orders queue, whose entry ids idOf gives. FIFO keeps it as it is; ALTERNATING lets section and manual
// entries take turns, a section entry first, each side in its FIFO order, the longer side's rest after the shorter
// runs out: manual users get every other attempt however many subscribers queued weeks earlier.
func orderQueue[T any](ctx context.Context, s *service, queue []T, idOf func(T) int64) ([]T, error) {
	if s.order != QueueOrderAlternating || len(queue) < 2 {
		return queue, nil
	}
	ids := make([]int64, len(queue))
	for i, e := range queue {
		ids[i] = idOf(e)
	}
	sectionIDs, err := s.st.queuedEntryIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(sectionIDs) == 0 {
		return queue, nil
	}
	var sections, manual []T
	for _, e := range queue {
		if _, ok := sectionIDs[idOf(e)]; ok {
			sections = append(sections, e)
		} else {
			manual = append(manual, e)
		}
	}
	return alternate(sections, manual), nil
}

// alternate interleaves first and second, first leading; the longer one's rest follows.
func alternate[T any](first, second []T) []T {
	out := make([]T, 0, len(first)+len(second))
	for i := 0; i < max(len(first), len(second)); i++ {
		if i < len(first) {
			out = append(out, first[i])
		}
		if i < len(second) {
			out = append(out, second[i])
		}
	}
	return out
}

func utc(t time.Time) time.Time { return t.UTC() }

// instantODT is an instant on the wire as Kotlin Instant.atOffset(UTC) writes it: with Z.
func instantODT(t time.Time) jsonx.OffsetDateTime { return jsonx.NewOffsetDateTime(t.UTC()) }

func instantODTPtr(t *time.Time) *jsonx.OffsetDateTime {
	if t == nil {
		return nil
	}
	v := instantODT(*t)
	return &v
}

// offsetTime keeps the value's own offset (lesson dates).
func offsetTime(t time.Time) jsonx.OffsetDateTime { return jsonx.NewOffsetDateTime(t) }
