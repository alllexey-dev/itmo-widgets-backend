package wire_test

import (
	"fmt"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestLinksFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.SubjectLinksResponse](t, "http/links/subjectLinks.json")
	contract.RoundTripHTTP[wire.SubjectLink](t, "http/links/saveSubjectLink.json")
	contract.RoundTripHTTP[struct{}](t, "http/links/deleteSubjectLink.json")
	contract.RoundTripHTTP[wire.SubjectLinksResponse](t, "http/links/pinSubjectLink.json")
	contract.RoundTripHTTP[wire.SubjectLink](t, "http/links/voteSubjectLink.json")
	contract.RoundTripHTTP[wire.SubjectLink](t, "http/links/reportSubjectLink.json")
}

func TestLinksRequests(t *testing.T) {
	save := contract.Request[wire.SaveSubjectLinkRequest](t, "requests/SaveSubjectLinkRequest.json")
	if save.FlowID == nil || *save.FlowID != 7001 || save.FlowOptions != nil {
		t.Errorf("SaveSubjectLinkRequest: flowId %v, flowOptions %v", save.FlowID, save.FlowOptions)
	}
	pin := contract.Request[wire.PinSubjectLinkRequest](t, "requests/PinSubjectLinkRequest.json")
	if pin.LinkID == nil {
		t.Error("PinSubjectLinkRequest: linkId was not read")
	}
	if vote := contract.Request[wire.ResourceVoteRequest](t, "requests/ResourceVoteRequest.json"); vote.Value != 1 {
		t.Errorf("ResourceVoteRequest: value %d", vote.Value)
	}
}

func TestLinkEnumsAcceptOnlyNames(t *testing.T) {
	const body = `{"subjectId":1,"subjectName":"s","periodKey":"p","category":%s,"url":"u","visibility":%s}`
	for _, c := range []struct{ category, visibility string }{
		{`0`, `"ALL"`},
		{`"SCORES"`, `2`},
		{`"SCORES"`, `"all"`},
		{`null`, `"ALL"`},
	} {
		var request wire.SaveSubjectLinkRequest
		raw := []byte(fmt.Sprintf(body, c.category, c.visibility))
		if err := jsonx.Unmarshal(raw, &request); err == nil {
			t.Errorf("%s was read", raw)
		}
	}
	var request wire.SaveSubjectLinkRequest
	if err := jsonx.Unmarshal([]byte(fmt.Sprintf(body, `"SCORES"`, `"ALL"`)), &request); err != nil {
		t.Errorf("a valid body was refused: %v", err)
	}
	if err := jsonx.Unmarshal([]byte(`{"linkId":null}`), &wire.PinSubjectLinkRequest{}); err == nil {
		t.Error("PinSubjectLinkRequest without periodKey was read")
	}
}
