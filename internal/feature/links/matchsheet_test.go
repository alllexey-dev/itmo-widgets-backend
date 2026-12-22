package links

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func sheetFlow(id int64, depth, first, size int) matchFlow {
	f := matchFlow{ID: id, Depth: depth}
	for i := range size {
		f.Members = append(f.Members, ports.FlowMember{ISU: first + i})
	}
	return f
}

func sheetNames(id int64, first int, names ...string) matchFlow {
	f := sheetFlow(id, 1, first, len(names))
	for i, name := range names {
		f.Members[i].Name = name
		f.Members[i].NameKey = ports.FlowNameKey(name)
	}
	return f
}

func sheetOptions(t *testing.T, flows []matchFlow, tabs ...string) []wire.LinkMatchOption {
	t.Helper()
	return sheetSample(t, flows, nil, tabs...)
}

// sheetSample also gives the known students of the subject, the sample behind the ALL option.
func sheetSample(t *testing.T, flows []matchFlow, students []ports.FlowMember, tabs ...string) []wire.LinkMatchOption {
	t.Helper()
	r := makeSheetRosters(flows, students)
	p := sheetPeople{numbers: make(map[int]bool), names: make(map[string]bool)}
	left := sheetMaxCells
	for _, tab := range tabs {
		if reason := p.addTab(t.Context(), []byte(tab), r, &left); reason != "" {
			t.Fatalf("tab rejected: %s", reason)
		}
	}
	return r.options(p, "")
}

func assertSheetResult(t *testing.T, got wire.LinkMatchOption, level string, audience, total, matched int, suggested bool) {
	t.Helper()
	if got.Level != level || got.Reason != nil || got.Suggested != suggested ||
		got.AudienceSize == nil || *got.AudienceSize != audience || got.SheetPeople == nil || *got.SheetPeople != total ||
		got.Matched == nil || *got.Matched != matched {
		t.Fatalf("got %+v, want %s audience=%d sheet=%d matched=%d suggested=%v", got, level, audience, total, matched, suggested)
	}
}

func assertSheetUnknown(t *testing.T, got wire.LinkMatchOption, reason string) {
	t.Helper()
	if got.Level != "UNKNOWN" || got.Reason == nil || *got.Reason != reason ||
		got.Suggested || got.Tie || got.Matched != nil || got.SheetPeople != nil {
		t.Fatalf("got %+v, want UNKNOWN %s without match counts or suggestions", got, reason)
	}
}

func TestSheetMatchNumbersAcrossTabsAndIdenticalFlows(t *testing.T) {
	deeper := sheetFlow(12, 2, 310001, 10)
	shallower := sheetFlow(17, 1, 310001, 10)
	other := sheetFlow(15, 1, 320001, 5)
	got := sheetOptions(t, []matchFlow{deeper, other, shallower},
		"ФИО\nДроздов Иван\nДроздов Илья\n",
		"№,Студент,Код\n1,310001,100001\n2,310002,100002\n3,310003,100003\n4,310004,100004\n5,310005,100005\n",
		"\ufeffИСУ\r\n310005\r\n310006\r\n310007\r\n320001\r\n")
	if len(got) != 4 || got[0].FlowID != nil || *got[1].FlowID != 12 || *got[2].FlowID != 15 || *got[3].FlowID != 17 {
		t.Fatalf("order: %+v", got)
	}
	assertSheetUnknown(t, got[0], "NO_AUDIENCE")
	assertSheetResult(t, got[1], "STRONG", 10, 8, 7, false)
	assertSheetResult(t, got[2], "NONE", 5, 8, 1, false)
	assertSheetResult(t, got[3], "STRONG", 10, 8, 7, true)
	if !got[3].Tie {
		t.Fatal("identical audiences did not signal a tie")
	}
}

func TestSheetMatchQuotedCommasDoNotConsumeAnotherTabsCells(t *testing.T) {
	ctx := t.Context()
	rosters := makeSheetRosters([]matchFlow{sheetFlow(1, 1, 310001, 5)}, nil)
	for _, tabs := range [][]string{{"310001", `"a,b,c"`}, {`"a,b,c"`, "310001"}} {
		p := sheetPeople{numbers: make(map[int]bool), names: make(map[string]bool)}
		left := 2
		for _, tab := range tabs {
			if reason := p.addTab(ctx, []byte(tab), rosters, &left); reason != "" {
				t.Fatalf("two one-cell tabs, got %s", reason)
			}
		}
		if left != 0 || p.addTab(ctx, []byte("extra"), rosters, &left) != "TOO_LARGE" {
			t.Fatal("cell limit is not shared across tabs")
		}
	}
}

func TestSheetMatchCountsPersonnelNumbersOnTabsOutsideTheChosenFlow(t *testing.T) {
	// Ignoring the second tab would turn a partial match into a strong one.
	for _, header := range []string{"Таб. номер", "ТАБ\nНОМЕР", "Табельный номер", "№ таб.", "Таб. №"} {
		got := sheetOptions(t, []matchFlow{sheetFlow(1, 1, 310001, 5)},
			"ИСУ\n310001\n310002\n310003\n310004\n310005\n",
			"№,\""+header+"\",Код\n1,320001,111111\n2,320002,111112\n3,320003,111113\n4,320004,111114\n5,320005,111115\n")
		assertSheetResult(t, got[1], "PARTIAL", 5, 10, 5, true)
	}
}

func TestSheetMatchThresholds(t *testing.T) {
	for _, tc := range []struct {
		size, rows, hits int
		want             string
	}{
		{8, 5, 4, "STRONG"},  // Exactly 80% and 50%.
		{9, 5, 4, "PARTIAL"}, // 80% only.
		{8, 6, 4, "PARTIAL"}, // 50% only.
		{9, 6, 4, "NONE"},
		{9, 6, 0, "NONE"},
	} {
		var tab strings.Builder
		tab.WriteString("ISU\n")
		for i := range tc.rows {
			id := 310001 + i
			if i >= tc.hits {
				id += 10000
			}
			fmt.Fprintln(&tab, id)
		}
		got := sheetOptions(t, []matchFlow{sheetFlow(1, 1, 310001, tc.size)}, tab.String())
		assertSheetResult(t, got[1], tc.want, tc.size, tc.rows, tc.hits, tc.want != "NONE")
		if got[0].Suggested || got[1].Tie {
			t.Fatal("ALL alone is not a tie")
		}
	}
}

func isuTab(first, size int) string {
	var tab strings.Builder
	tab.WriteString("ISU\n")
	for i := range size {
		fmt.Fprintln(&tab, first+i)
	}
	return tab.String()
}

func TestSheetMatchOneGroupSheetIsNotForEveryone(t *testing.T) {
	// The author knows one group of 25. Two of its students and 38 from other groups use the app.
	group := sheetFlow(1, 1, 310001, 25)
	students := append(sheetFlow(0, 1, 310001, 2).Members, sheetFlow(0, 1, 320001, 38).Members...)
	got := sheetSample(t, []matchFlow{group}, students, isuTab(310001, 25))
	assertSheetResult(t, got[0], "NONE", 38, 25, 0, false)
	assertSheetResult(t, got[1], "STRONG", 25, 25, 25, true)
}

func TestSheetMatchTheAuthorsLectureFlowDoesNotStandForTheSubject(t *testing.T) {
	// Most users of the app are from the author's lecture flow, and the sheet also lists people nobody knows.
	lecture := sheetFlow(1, 1, 310001, 234)
	students := append(sheetFlow(0, 1, 310001, 52).Members, sheetFlow(0, 1, 320001, 20).Members...)
	got := sheetSample(t, []matchFlow{lecture}, students, isuTab(310001, 230), isuTab(330001, 72))
	assertSheetResult(t, got[0], "NONE", 20, 302, 0, false)
	assertSheetResult(t, got[1], "PARTIAL", 234, 302, 230, true)
}

func TestSheetMatchSuggestsEveryoneForASheetOfTheWholeSubject(t *testing.T) {
	group := sheetFlow(1, 1, 310001, 25)
	students := append(sheetFlow(0, 1, 310001, 5).Members, sheetFlow(0, 1, 320001, 15).Members...)
	got := sheetSample(t, []matchFlow{group}, students, isuTab(310001, 25), isuTab(320001, 100))
	assertSheetResult(t, got[0], "STRONG", 15, 125, 15, true)
	assertSheetResult(t, got[1], "PARTIAL", 25, 125, 25, false)
}

func TestSheetMatchEveryoneThresholds(t *testing.T) {
	for _, tc := range []struct {
		hits int
		want string
	}{{10, "STRONG"}, {9, "PARTIAL"}, {4, "PARTIAL"}, {3, "NONE"}} {
		// The author's group is not in the sheet, so ALL is the only positive option.
		got := sheetSample(t, []matchFlow{sheetFlow(1, 1, 310001, 5)}, sheetFlow(0, 1, 320001, 20).Members,
			isuTab(320001, tc.hits), isuTab(330001, 5))
		assertSheetResult(t, got[0], tc.want, 20, tc.hits+5, tc.hits, tc.want != "NONE")
	}
}

func TestSheetMatchGivesNoEstimateForEveryoneWithoutStudentsOfOtherFlows(t *testing.T) {
	group := sheetFlow(1, 1, 310001, 25)
	for name, students := range map[string][]ports.FlowMember{
		"only the author's flow": group.Members,
		"four others":            append(sheetFlow(0, 1, 310001, 25).Members, sheetFlow(0, 1, 320001, 4).Members...),
		"nobody":                 nil,
	} {
		got := sheetSample(t, []matchFlow{group}, students, isuTab(310001, 25))
		assertSheetUnknown(t, got[0], "NO_AUDIENCE")
		if got[0].AudienceSize != nil {
			t.Errorf("%s: the sample was given as an audience", name)
		}
		assertSheetResult(t, got[1], "STRONG", 25, 25, 25, true)
	}
	// Without a flow ISU confirmed, the sample stays closed.
	others := sheetFlow(0, 1, 320001, 20).Members
	for _, flow := range []matchFlow{{ID: 1}, sheetFlow(1, 1, 310001, 4)} {
		got := sheetSample(t, []matchFlow{flow}, others, isuTab(320001, 20))
		assertSheetUnknown(t, got[0], "NO_AUDIENCE")
	}
}

func TestSheetMatchFindsEveryoneByNameWithoutChangingTheFlows(t *testing.T) {
	group := sheetNames(1, 310001, "Сёмин Родион Андреевич", "Петрова Анна Ильинична", "Лебедева Анна Павловна",
		"Соколов Вадим Олегович", "Белов Михаил Юрьевич")
	students := sheetNames(0, 320001, "Семин Роман", "Зайцева Ева", "Кузнецова Вера", "Андреев Пётр", "Орлов Николай").Members
	// Profiles have no patronymic, and a profile without a name cannot be found by one.
	students = append(students, ports.FlowMember{ISU: 310002, Name: "Петрова Анна"}, ports.FlowMember{ISU: 320009})
	tab := "ФИО\nСёмин Р.\nПетрова Анна Ильинична\nЛебедева А.\nСоколов В.О.\nБелов Михаил\nЗайцева Ева Львовна\nОрлов Н.\n"
	got := sheetSample(t, []matchFlow{group}, students, tab)
	// "Семин Р." is the author's groupmate for the flow and may be either of two people for everyone.
	assertSheetResult(t, got[0], "PARTIAL", 5, 7, 2, false)
	assertSheetResult(t, got[1], "PARTIAL", 5, 7, 5, true)
	if alone := sheetOptions(t, []matchFlow{group}, tab); *alone[1].Matched != 5 || *alone[1].SheetPeople != 7 {
		t.Fatal("the sample changed the flow")
	}
}

func TestSheetMatchNamesResolveAcrossTheUnion(t *testing.T) {
	a := sheetNames(1, 310001, "Сёмин Родион Андреевич", "Иванов Иван Петрович", "Петров Жан-Марк",
		"Лебедева Анна", "Соколов Вадим")
	b := sheetNames(2, 320001, "Семин Роман Петрович", "Иванов Илья Павлович", "Зайцева Ева",
		"Кузнецова Вера", "Андреев Пётр")

	// A repeated initial is not a second person. An ambiguous initial matches neither flow.
	// The second column has only one known ISU: it cannot override the name evidence.
	got := sheetOptions(t, []matchFlow{a, b}, " СЕМИН   Р.А. ,310001\nИванов И.П.,771001\nПетров Ж.,771002\n"+
		"Лебедева Анна,771003\nСоколов Вадим,771004\n",
		"Фамилия,Имя,Отчество\nСёмин,Родион,Андреевич\nИванов,Илья,Павлович\nПетров,Жан-Марк\nБелов,Артём\n")
	assertSheetUnknown(t, got[0], "NO_AUDIENCE")
	assertSheetResult(t, got[1], "PARTIAL", 5, 7, 4, true)
	assertSheetResult(t, got[2], "NONE", 5, 7, 1, false)
}

func TestSheetMatchUnknownNeverSuggestsOrReportsPartialCounts(t *testing.T) {
	regular := sheetFlow(1, 1, 310001, 6)
	small := sheetFlow(2, 1, 320001, 4)
	absent := matchFlow{ID: 3}
	got := sheetOptions(t, []matchFlow{regular, small, absent}, "ИСУ\n310001\n310002\n310003\n310004\n310005\n")
	assertSheetUnknown(t, got[0], "NO_AUDIENCE")
	assertSheetResult(t, got[1], "STRONG", 6, 5, 5, true)
	assertSheetUnknown(t, got[2], "TOO_FEW_PEOPLE")
	assertSheetUnknown(t, got[3], "NO_AUDIENCE")
	if got[0].AudienceSize != nil || got[2].AudienceSize != nil || got[3].AudienceSize != nil {
		t.Fatal("the size of an unavailable or small roster was disclosed")
	}

	flows := []matchFlow{regular}
	for reason, tab := range map[string]string{
		"NO_PEOPLE":      "Работа,Баллы\nКонтрольная работа,80\nПрактическая работа,70\n",
		"TOO_FEW_PEOPLE": "ИСУ\n310001\n310002\n310003\n310004\n310004\n310004\n",
		"NO_NAMES":       "ФИО\nИванов И.\nПетров П.\nСидоров В.\nБунин И.\nТолстой Л.\n",
	} {
		got := sheetOptions(t, flows, tab)
		assertSheetUnknown(t, got[1], reason)
		if reason == "NO_NAMES" {
			reason = "NO_AUDIENCE" // the missing names are the flow's, not the sample's
		}
		assertSheetUnknown(t, got[0], reason)
	}
	unread := unknownMatch(flows, "NOT_GOOGLE")
	assertSheetUnknown(t, unread[0], "NOT_GOOGLE")
	assertSheetUnknown(t, unread[1], "NOT_GOOGLE")
	if unread[0].AudienceSize != nil || unread[1].AudienceSize == nil || *unread[1].AudienceSize != 6 {
		t.Fatal("only the flow has a known audience")
	}
}

func TestSheetMatchUnavailableBeforeRostersKeepsTheReason(t *testing.T) {
	for _, reason := range []string{"RATE_LIMITED", "UNAVAILABLE"} {
		for _, option := range unknownMatch([]matchFlow{{ID: 1}, {ID: 2}}, reason) {
			assertSheetUnknown(t, option, reason)
			if option.AudienceSize != nil {
				t.Fatal("gave an audience size before any roster read")
			}
		}
	}
}

func TestSheetMatchRecognizesAnUnrelatedNameRosterWithoutAHeader(t *testing.T) {
	f := sheetNames(1, 310001, "Петров Пётр", "Петрова Анна", "Сёмин Родион", "Ветров Илья", "Соколова Алина")
	tab := "Кузнецов Алексей Николаевич,2\nРоманов Роман,3\nСмирнова И.А.,1\nДроздова Анна,4\nСеров С.,5\n"
	got := sheetOptions(t, []matchFlow{f}, tab)
	assertSheetResult(t, got[1], "NONE", 5, 5, 0, false)
}

func TestSheetMatchPatronymicAndAbbreviation(t *testing.T) {
	f := sheetNames(1, 310001, "Жуков Иван Петрович", "Жуков Иван Сергеевич", "Орлов Николай", "Никитин Анатолий", "Белов Михаил")
	tab := "ФИО\nЖуков Иван\nЖуков И.С.\nЖуков Иван Сергеевич\nОрлов Николай Владимирович\nНикитин А.\nБелов   М.\n"
	got := sheetOptions(t, []matchFlow{f}, tab)
	// The first row is ambiguous; I.S. and Ivan Sergeevich count only once.
	assertSheetResult(t, got[1], "STRONG", 5, 5, 4, true)
}

func TestSheetMatchPrefersMoreHitsThenSmallerAudienceBeforeDepth(t *testing.T) {
	fewer := sheetFlow(30, 1, 310002, 6)
	larger := sheetFlow(40, 1, 310001, 7)
	more := sheetFlow(20, 2, 310001, 6)
	got := sheetOptions(t, []matchFlow{fewer, larger, more}, "310001\n310002\n310003\n310004\n310005\n")
	assertSheetResult(t, got[1], "STRONG", 6, 5, 4, false)
	assertSheetResult(t, got[2], "STRONG", 7, 5, 5, false)
	assertSheetResult(t, got[3], "STRONG", 6, 5, 5, true)
	if got[3].Tie {
		t.Fatal("different audiences are not a tie")
	}
}

func TestSheetMatchCourseTitlesAreNotAnUnrelatedRoster(t *testing.T) {
	f := sheetNames(1, 310001, "Петров Пётр", "Петрова Анна", "Сёмин Родион", "Ветров Илья", "Соколова Алина")
	tab := "Базы Данных,2\nЛинейная Алгебра,3\nДискретная Математика,4\nМашинное Обучение,5\nАнглийский Язык,6\n"
	got := sheetOptions(t, []matchFlow{f}, tab)
	assertSheetUnknown(t, got[1], "NO_PEOPLE")
}

func TestSheetMatchLowerCaseNamesWithoutAHeaderAndIncompleteISUCache(t *testing.T) {
	f := sheetNames(1, 310001, "Петров Пётр", "Петрова Анна", "Сёмин Родион", "Ветров Илья", "Соколова Алина")
	f.Members[0].NameKey = "" // compute the same key from the name when the cached key is missing
	incomplete := sheetFlow(2, 1, 320001, 5)
	tab := "петров   пётр,5\nпетрова анна,4\nсемин р.,3\nветров илья,2\nсоколова а.,1\n" +
		"\n-,\n,\n--- ---,\n№ группы,\nпара 2,\n"
	got := sheetOptions(t, []matchFlow{f, incomplete}, tab)
	assertSheetResult(t, got[1], "STRONG", 5, 5, 5, true)
	assertSheetUnknown(t, got[2], "NO_NAMES")
}
