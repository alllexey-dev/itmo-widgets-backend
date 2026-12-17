package links

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The flows of a subject a link's author could pick from, stored with a revision (`flow_options`) so that a moderator
// can move a FLOW link to another of them. The client sends the list; Backend keeps only flows of the author with its
// own label, type and depth of each.

const (
	maxFlowOptions = 32
	maxOptionLabel = 200
	maxOptionDepth = 10
)

// requireWellFormed rejects a malformed list before anything is written; with FLOW the list must contain flowID.
func requireWellFormed(options *[]*wire.LinkAudience, flowID *int64) error {
	if options == nil {
		return nil
	}
	list := *options
	seen := map[int64]bool{}
	malformed := len(list) > maxFlowOptions
	for _, o := range list {
		if o == nil {
			malformed = true
			continue
		}
		seen[o.FlowID] = true
		label := utf16Length(trimJava(o.Label))
		if o.FlowID <= 0 || label < 1 || label > maxOptionLabel || o.TypeID < 0 || o.Depth < 1 || o.Depth > maxOptionDepth {
			malformed = true
		}
	}
	if malformed || len(seen) != len(list) {
		return apierr.InvalidRequestDataf("Invalid flow options")
	}
	if flowID != nil {
		for _, o := range list {
			if o != nil && o.FlowID == *flowID {
				return nil
			}
		}
		return apierr.InvalidRequestDataf("The flow must be one of the flow options")
	}
	return nil
}

// encodeOptions is the stored form of options for a revision of userID's link: every option must be one of the user's
// flows of the subject and period (otherwise `audience_unavailable`, as for the chosen flow), in the client's order.
func (s *service) encodeOptions(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string,
	options *[]*wire.LinkAudience) ([]byte, error) {
	if options == nil {
		return nil, nil
	}
	flows, err := s.flows.FlowsOf(ctx, userID, subjectID, periodKey)
	if err != nil {
		return nil, err
	}
	stored := make([]wire.LinkAudience, 0, len(*options))
	for _, option := range *options {
		found := false
		for _, f := range flows {
			if f.FlowID == option.FlowID {
				stored = append(stored, wire.LinkAudience{FlowID: f.FlowID, Label: f.GroupName, TypeID: f.TypeID, Depth: f.Depth})
				found = true
				break
			}
		}
		if !found {
			return nil, apierr.InvalidRequestDataf("audience_unavailable")
		}
	}
	return jsonx.Marshal(stored)
}

// trimJava is Kotlin's String.trim(): it drops Char.isWhitespace at both ends.
func trimJava(s string) string { return strings.TrimFunc(s, isWhitespace) }
