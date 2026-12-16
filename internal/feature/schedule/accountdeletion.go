package schedule

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is schedule's part of deleting an account (ports.ScheduleAccountDeletion): the statements of
// docs/ops/account-deletion.sql on the schedule tables, in its order.
func (m *Module) AccountDeletion() ports.ScheduleAccountDeletion { return accountDeletion{m.svc.db} }

type accountDeletion struct{ db *db.DB }

func (a accountDeletion) DeleteAccount(ctx context.Context, userID uuid.UUID, isu int, placeholderID uuid.UUID,
	kept []ports.ScheduleFlowKey) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	q := a.db.Q(ctx)
	subjects := make([]int64, len(kept))
	periods := make([]string, len(kept))
	flows := make([]int64, len(kept))
	for i, k := range kept {
		subjects[i], periods[i], flows[i] = k.SubjectID, k.PeriodKey, k.FlowID
	}
	// A FLOW link is labelled with its flow name from the owner's schedule: the placeholder keeps only those flows.
	if _, err := q.Exec(ctx, `INSERT INTO schedule_flows
		    (user_id, subject_id, period_key, flow_id, group_name, type_id, last_seen)
		SELECT $1, f.subject_id, f.period_key, f.flow_id, f.group_name, f.type_id, f.last_seen
		FROM schedule_flows f
		JOIN unnest($3::bigint[], $4::text[], $5::bigint[]) AS k (subject_id, period_key, flow_id)
		  ON k.subject_id = f.subject_id AND k.period_key = f.period_key AND k.flow_id = f.flow_id
		WHERE f.user_id = $2
		ON CONFLICT DO NOTHING`, placeholderID, userID, subjects, periods, flows); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM schedule_flows WHERE user_id = $1`, userID); err != nil {
		return err
	}
	// Lessons are keyed by ISU without a foreign key.
	_, err := q.Exec(ctx, `DELETE FROM schedule_lessons WHERE user_isu = $1`, isu)
	return err
}
