package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestUsersFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.UserData](t, "http/users/myUserData.json")
	contract.RoundTripHTTP[wire.UserProfile](t, "http/users/userProfile.json")
	contract.RoundTripHTTP[wire.UserLookupResponse](t, "http/users/lookupUsers.json")
	contract.RoundTripHTTP[string](t, "http/users/deleteMyAccount.json")
}
