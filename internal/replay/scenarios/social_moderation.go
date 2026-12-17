package scenarios

import (
	"fmt"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// The user's side of moderation: roles, restrictions and the notices of decisions on the user's teacher review,
// then the deletion of the author and of the moderator with that history. ISU numbers from the social range.
const (
	isuModAuthor    = 320151
	isuModModerator = 320152
	isuModReader    = 320153
	isuModTeacher   = 320190 // a made-up teacher: nobody signs in with it
)

func init() {
	replay.Register(replay.Scenario{Name: "social/moderation-notices", Run: socialModerationNotices})
}

const reviewText = "Объясняет понятно, на консультациях отвечает на все вопросы, задания проверяет быстро."

func socialModerationNotices(s *replay.S) {
	author, mod, reader := s.User(isuModAuthor), s.User(isuModModerator), s.User(isuModReader)
	for _, u := range []*replay.Actor{author, mod, reader} {
		u.Enroll()
	}
	mod.GrantRole("MODERATOR")
	reviews := fmt.Sprintf("/api/teachers/%d/reviews", isuModTeacher)

	s.Step("moderator's roles", replay.Req{Method: "GET", Path: "/api/users/me/roles", Auth: mod.Bearer(), Want: 200})
	s.Step("author's roles", replay.Req{Method: "GET", Path: "/api/users/me/roles", Auth: author.Bearer(), Want: 200})
	s.Step("no notices yet", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})

	s.Step("author writes a review", replay.Req{Method: "PUT", Path: reviews + "/mine", Auth: author.Bearer(), Want: 200,
		JSON: map[string]any{"subjectTitle": "Математический анализ", "text": reviewText, "anonymous": false}})
	// The queue also holds the open cases other scenarios left (they run before this one on the same database), so
	// the case is picked by the review's text, not by its place in the list.
	cases := s.Step("the open cases", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: mod.Bearer(), Want: 200})
	reviewsPick(s, cases, "data", "target.revision.text", reviewText, "id", "case1")
	s.Step("the moderator approves", replay.Req{Method: "POST", Path: "/api/moderation/cases/{{case1}}/decisions", Auth: mod.Bearer(),
		Want: 200, JSON: map[string]any{"action": "APPROVE", "note": "ok"}})
	s.Step("the notice is not due yet", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	s.Step("the reader sees the review", replay.Req{Method: "GET", Path: reviews, Auth: reader.Bearer(), Want: 200})

	s.Step("author edits the review", replay.Req{Method: "PUT", Path: reviews + "/mine", Auth: author.Bearer(), Want: 200,
		JSON: map[string]any{"subjectTitle": "Математический анализ", "text": reviewText + " Строгий на экзамене.", "anonymous": false}})
	cases = s.Step("the open cases again", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: mod.Bearer(), Want: 200})
	reviewsPick(s, cases, "data", "target.revision.text", reviewText+" \u0421\u0442\u0440\u043e\u0433\u0438\u0439 \u043d\u0430 \u044d\u043a\u0437\u0430\u043c\u0435\u043d\u0435.", "id", "case2")
	s.Step("the moderator restricts the author", replay.Req{Method: "POST", Path: "/api/moderation/cases/{{case2}}/decisions", Auth: mod.Bearer(),
		Want: 200, JSON: map[string]any{"action": "RESTRICT_USER", "note": "spam", "restriction": map[string]any{"capability": "VOTE", "days": 3}}})
	s.Step("the moderator rejects the edit", replay.Req{Method: "POST", Path: "/api/moderation/cases/{{case2}}/decisions", Auth: mod.Bearer(),
		Want: 200, JSON: map[string]any{"action": "REJECT", "note": "Уберите оценку экзамена"}})
	s.Step("the author's restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: author.Bearer(), Want: 200})
	s.Step("the author tries to decide", replay.Req{Method: "POST", Path: "/api/moderation/cases/{{case2}}/decisions", Auth: author.Bearer(),
		JSON: map[string]any{"action": "APPROVE"}})

	// Both decisions become due now instead of in 11 minutes; the notice job of each side then marks them sent.
	s.SeedSQL(`UPDATE moderation_notices SET due_at = now() - interval '1 minute'
		WHERE recipient_id = (SELECT id FROM users WHERE isu = $1)`, isuModAuthor)
	s.Step("the notices", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	s.Step("the moderator has none", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: mod.Bearer(), Want: 200})
	s.Step("notices anonymous", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: replay.Anonymous, Want: 401})

	// The author goes: the approved review stays under the placeholder, the notices go.
	s.Step("the author deletes the account", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: author.FreshBearer(), Want: 200})
	s.Step("the reader sees the review of the placeholder", replay.Req{Method: "GET", Path: reviews, Auth: reader.Bearer(), Want: 200})
	s.Step("the cases after the deletion", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: mod.Bearer(), Want: 200})
	author.Enroll()
	s.Step("the new account has no notices", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	s.Step("the new account has no restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: author.Bearer(), Want: 200})
	s.Step("the new account sees the review", replay.Req{Method: "GET", Path: reviews, Auth: author.Bearer(), Want: 200})

	// The moderator goes too: the decisions keep naming the placeholder.
	s.Step("the moderator deletes the account", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: mod.FreshBearer(), Want: 200})
	s.Step("the moderator's old token", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: mod.Bearer(), Want: 403})
}
