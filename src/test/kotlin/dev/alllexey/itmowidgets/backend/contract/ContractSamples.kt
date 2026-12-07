package dev.alllexey.itmowidgets.backend.contract

import dev.alllexey.itmowidgets.backend.feature.app.model.AppPlatform
import dev.alllexey.itmowidgets.backend.feature.connections.model.ClientType
import dev.alllexey.itmowidgets.backend.feature.connections.model.ConnectionScope
import dev.alllexey.itmowidgets.backend.feature.connections.model.Grants
import dev.alllexey.itmowidgets.backend.feature.connections.model.ItmoStatus
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionsConfig
import dev.alllexey.itmowidgets.backend.feature.connections.service.IdentityTokens
import dev.alllexey.itmowidgets.backend.feature.connections.service.ScopeTexts
import dev.alllexey.itmowidgets.backend.feature.connections.web.ConnectionInfo
import dev.alllexey.itmowidgets.backend.feature.connections.web.InstallInfo
import dev.alllexey.itmowidgets.backend.feature.connections.web.ItmoSession
import dev.alllexey.itmowidgets.backend.feature.connections.web.ScopeGrant
import dev.alllexey.itmowidgets.backend.feature.connections.web.UserDevices
import dev.alllexey.itmowidgets.backend.feature.links.model.LinkCategory
import dev.alllexey.itmowidgets.backend.feature.links.model.LinkRevisionStatus
import dev.alllexey.itmowidgets.backend.feature.links.model.LinkVisibility
import dev.alllexey.itmowidgets.backend.feature.links.web.LinkAudience
import dev.alllexey.itmowidgets.backend.feature.links.web.PinSubjectLinkRequest
import dev.alllexey.itmowidgets.backend.feature.links.web.ResourceVoteRequest
import dev.alllexey.itmowidgets.backend.feature.links.web.SaveSubjectLinkRequest
import dev.alllexey.itmowidgets.backend.feature.links.web.SubjectLink
import dev.alllexey.itmowidgets.backend.feature.links.web.SubjectLinkRevision
import dev.alllexey.itmowidgets.backend.feature.links.web.SubjectLinkStatus
import dev.alllexey.itmowidgets.backend.feature.links.web.SubjectLinksResponse
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationAction
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationActor
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationCaseReason
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationCaseStatus
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationOutcome
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationPolicy
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationTargetType
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ReportReason
import dev.alllexey.itmowidgets.backend.feature.moderation.model.RestrictionCapability
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationCase
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationCaseTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationDecision
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationDecisionRequest
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationNotice
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationNoticeLink
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationNoticeReview
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationReport
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationReportRequest
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationSettings
import dev.alllexey.itmowidgets.backend.feature.moderation.web.RestrictionRequest
import dev.alllexey.itmowidgets.backend.feature.moderation.web.SubjectLinkTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.web.SubmitterHistory
import dev.alllexey.itmowidgets.backend.feature.moderation.web.TeacherReviewTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.web.UserRestriction
import dev.alllexey.itmowidgets.backend.feature.push.web.RegisterDeviceRequest
import dev.alllexey.itmowidgets.backend.feature.push.web.UnregisterDeviceRequest
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ReviewRevisionStatus
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ReviewVerification
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ReviewVerificationBasis
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryConfidence
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryLevel
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryScaleKind
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryScaleValue
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryTag
import dev.alllexey.itmowidgets.backend.feature.reviews.web.ModeratedTeacherReview
import dev.alllexey.itmowidgets.backend.feature.reviews.web.OwnTeacherReview
import dev.alllexey.itmowidgets.backend.feature.reviews.web.SaveTeacherReviewRequest
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherReview
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherReviewHints
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherReviewKind
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherReviewRevision
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherReviewStatus
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherReviewsResponse
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherSummary
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherSummaryLevel
import dev.alllexey.itmowidgets.backend.feature.reviews.web.TeacherSummaryScale
import dev.alllexey.itmowidgets.backend.feature.schedule.model.LessonEntity
import dev.alllexey.itmowidgets.backend.feature.schedule.web.FriendDay
import dev.alllexey.itmowidgets.backend.feature.schedule.web.LessonDto
import dev.alllexey.itmowidgets.backend.feature.schedule.web.LessonSyncRequest
import dev.alllexey.itmowidgets.backend.feature.sheets.web.SheetRuleResponse
import dev.alllexey.itmowidgets.backend.feature.sheets.web.SheetRuleState
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportSectionOccurrenceState
import dev.alllexey.itmowidgets.backend.feature.sport.web.FriendSportBooking
import dev.alllexey.itmowidgets.backend.feature.sport.web.FriendsSportBookingsResponse
import dev.alllexey.itmowidgets.backend.feature.sport.web.MySportSection
import dev.alllexey.itmowidgets.backend.feature.sport.web.QueueEntryStatus
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptOutcome
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptPriority
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptReportRequest
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAutoSignEntry
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAutoSignLimits
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAutoSignQueue
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAutoSignRequest
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportFreeSignEntry
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportFreeSignQueue
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportFreeSignRequest
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportLessonDto
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportSectionDate
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportSectionOccurrenceRequest
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportSectionRequest
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportSectionSlot
import dev.alllexey.itmowidgets.backend.feature.sport.web.UserSportBookingsResponse
import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.web.GroupData
import dev.alllexey.itmowidgets.backend.feature.users.web.IdTokenRequest
import dev.alllexey.itmowidgets.backend.feature.users.web.RelationshipState
import dev.alllexey.itmowidgets.backend.feature.users.web.UserCapabilities
import dev.alllexey.itmowidgets.backend.feature.users.web.UserData
import dev.alllexey.itmowidgets.backend.feature.users.web.UserLookupRequest
import dev.alllexey.itmowidgets.backend.feature.users.web.UserLookupResponse
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacySettings
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacyUpdate
import dev.alllexey.itmowidgets.backend.feature.users.web.UserProfile
import dev.alllexey.itmowidgets.backend.testing.TestClients
import dev.alllexey.itmowidgets.backend.testing.TestKeys
import tools.jackson.databind.JsonNode
import java.time.Clock
import java.time.Instant
import java.time.LocalDate
import java.time.LocalTime
import java.time.OffsetDateTime
import java.time.ZoneOffset
import java.util.UUID

/**
 * Synthetic, fixed values behind every fixture: no real people, tokens or links. Together the fixtures set every
 * optional field, show every nullable field as `null` at least once, carry both sport entry subtypes and every
 * value of the enums the routes return (`RelationshipState.BLOCKED` is reserved and never returned).
 */
object ContractSamples {
    val NOW: Instant = Instant.parse("2026-10-05T09:00:00Z")

    val VIEWER_ID: UUID = uuid(1)
    const val VIEWER_ISU = 100001
    const val FRIEND_ISU = 100002
    const val TEACHER_ISU = 200001
    const val SUBJECT_ID = 501L
    const val PERIOD = "2026-1"
    const val PAIR_ID = 3_000_001L
    const val FLOW_ID = 7001L
    val LESSON_DATE: LocalDate = LocalDate.parse("2026-10-06")
    val WEEK_START: LocalDate = LocalDate.parse("2026-10-05")
    val WEEK_END: LocalDate = LocalDate.parse("2026-10-11")
    val LINK_ID: UUID = uuid(101)
    val REVIEW_ID: UUID = uuid(201)
    val CASE_ID: UUID = uuid(301)

    /** The decision `reverted` undid: `decision(6)`. */
    val DECISION_ID: UUID = uuid(316)
    val RESTRICTION_ID: UUID = uuid(401)
    val AGENT_TOKEN_ID: UUID = uuid(601)
    val MCP_CONNECTION_ID: UUID = uuid(602)
    val WEB_CONNECTION_ID: UUID = uuid(603)
    val SERVICE_CONNECTION_ID: UUID = uuid(604)
    val INSTALL_ID: UUID = uuid(701)
    val OTHER_INSTALL_ID: UUID = uuid(702)
    val CHALLENGE_ID: UUID = uuid(501)
    const val PAIR_CODE = "K7Q2M9AB"
    const val FREE_ENTRY_ID = 11L
    const val AUTO_ENTRY_ID = 21L
    const val SECTION_ID = 31L
    const val SPORT_LESSON_ID = 9001L
    const val PROTOTYPE_LESSON_ID = 9101L

    fun uuid(n: Int): UUID = UUID.fromString("00000000-0000-4000-8000-%012d".format(n))

    private fun at(text: String): Instant = Instant.parse(text)
    private fun odt(text: String): OffsetDateTime = OffsetDateTime.parse(text)

    // region moderation notices

    /** Every outcome; the link carries a title and the rejection note, the review a teacher without a subject. */
    val moderationNotices: List<ModerationNotice> by lazy {
        val link = ModerationNoticeLink(
            LINK_ID,
            SUBJECT_ID,
            "Математический анализ",
            PERIOD,
            "Ведомость",
            "docs.google.com",
        )
        val untitled = link.copy(title = null, host = "example.org")
        val review = ModerationNoticeReview(
            REVIEW_ID,
            TEACHER_ISU,
            "Преподаватель Тестовый",
            null,
        )
        val named = review.copy(teacherName = null, subjectTitle = "Математический анализ")
        listOf(
            notice(901, ModerationOutcome.REJECTED, "Ссылка не про предмет", link, null),
            notice(902, ModerationOutcome.APPROVED, null, null, review),
            notice(903, ModerationOutcome.HIDDEN, null, untitled, null),
            notice(904, ModerationOutcome.RESTORED, null, null, named),
        )
    }

    private fun notice(n: Int, outcome: ModerationOutcome, note: String?, link: ModerationNoticeLink?, review: ModerationNoticeReview?) =
        ModerationNotice(
            uuid(n),
            outcome,
            note,
            NOW.minusSeconds(3600L * (n - 900)),
            link,
            review,
        )

    // endregion

    // region users

    val viewer = User(id = VIEWER_ID, isu = VIEWER_ISU, pictureUrl = null, name = "Студент Тестовый", createdAt = NOW)
    val friend = User(id = uuid(2), isu = FRIEND_ISU, pictureUrl = null, name = "Друг Первый", createdAt = NOW)

    private val groups = listOf(GroupData("К3240", 2, "ФИТИП"), GroupData("К3240c", 2, "ФИТИП"))

    fun userData(isu: Int, name: String, caps: UserCapabilities, picture: Boolean = true, birthday: String? = null) = UserData(
        isu = isu,
        name = name,
        pictureUrl = if (picture) "https://example.org/avatars/$isu.jpg" else null,
        groups = if (picture) groups else emptyList(),
        capabilities = caps,
        gender = if (picture) "female" else null,
        familyName = if (picture) name.substringBefore(' ') else null,
        givenName = if (picture) name.substringAfter(' ') else null,
        birthday = birthday,
    )

    private val all = UserCapabilities(canViewSchedule = true, canViewSport = true, canViewFriends = true)
    private val some = UserCapabilities(canViewSchedule = true, canViewSport = false, canViewFriends = true)
    private val none = UserCapabilities(canViewSchedule = false, canViewSport = false, canViewFriends = false)

    val me = userData(VIEWER_ISU, "Студент Тестовый", all, birthday = "03-12")
    val friendData = userData(FRIEND_ISU, "Друг Первый", all, birthday = "02-29")
    private val second = userData(100003, "Друг Второй", some, picture = false)
    private val third = userData(100004, "Однокурсник Третий", none)
    private val fourth = userData(100005, "Однокурсник Четвёртый", some)

    private val requestedAt = odt("2026-10-04T18:30:00Z")

    fun profile(user: UserData, state: RelationshipState) = UserProfile(
        user,
        state,
        requestedAt.takeIf { state == RelationshipState.INCOMING || state == RelationshipState.OUTGOING },
    )

    val friends = listOf(profile(friendData, RelationshipState.FRIENDS), profile(second, RelationshipState.FRIENDS))
    val incoming = listOf(profile(third, RelationshipState.INCOMING))
    val outgoing = listOf(profile(fourth, RelationshipState.OUTGOING))

    /** Another user's friends as the viewer sees them: every relationship a route returns. */
    val mixed = listOf(
        profile(friendData, RelationshipState.FRIENDS),
        profile(third, RelationshipState.INCOMING),
        profile(fourth, RelationshipState.OUTGOING),
        profile(second, RelationshipState.NONE),
    )

    val lookupRequest = UserLookupRequest(listOf(FRIEND_ISU, 100004, 999999))
    val lookup = UserLookupResponse(
        listOf(
            profile(friendData, RelationshipState.FRIENDS),
            profile(third, RelationshipState.INCOMING),
        ),
    )

    /** An owner who has not chosen the birthday audience yet. */
    val privacy = UserPrivacySettings(SharingVisibility.FRIENDS, SharingVisibility.ALL, SharingVisibility.NOBODY, null)

    /** What released apps send: three audiences, no birthday field. */
    val privacyRequest = UserPrivacyUpdate(SharingVisibility.ALL, SharingVisibility.NOBODY, SharingVisibility.FRIENDS)
    val privacyUpdated = UserPrivacySettings(SharingVisibility.ALL, SharingVisibility.NOBODY, SharingVisibility.FRIENDS, null)
    val privacyBirthdayRequest = privacyRequest.copy(birthdayVisibility = SharingVisibility.FRIENDS)
    val privacyBirthdayUpdated = privacyUpdated.copy(birthdayVisibility = SharingVisibility.FRIENDS)

    val restrictions = listOf(
        UserRestriction(
            RESTRICTION_ID,
            RestrictionCapability.SUBMIT_RESOURCES,
            "Спам в ссылках",
            at("2026-10-01T09:00:00Z"),
            at("2026-10-08T09:00:00Z"),
        ),
        UserRestriction(uuid(402), RestrictionCapability.VOTE, "Накрутка голосов", at("2026-10-02T09:00:00Z"), null),
        UserRestriction(
            uuid(403),
            RestrictionCapability.REPORT,
            "Ложные жалобы",
            at("2026-10-03T09:00:00Z"),
            at("2026-11-03T09:00:00Z"),
        ),
        UserRestriction(uuid(404), RestrictionCapability.WRITE_REVIEWS, "Оскорбления", at("2026-10-04T09:00:00Z"), null),
        UserRestriction(
            uuid(405),
            RestrictionCapability.ALL,
            "Повторные нарушения",
            at("2026-10-04T12:00:00Z"),
            at("2027-10-04T12:00:00Z"),
        ),
    )

    private val scopeTexts = ScopeTexts()

    fun scopeInfo(scope: ConnectionScope) = scopeTexts.info(scope, ScopeTexts.FALLBACK)

    private fun grants(client: ClientType, vararg granted: ConnectionScope) =
        TestClients.of(client).scopes.map { ScopeGrant(scopeInfo(it), it in granted) }

    fun appInfo(client: ClientType) = ConnectionService.appInfo(TestClients.of(client))

    val agentConnection = ConnectionInfo(
        AGENT_TOKEN_ID, ClientType.AGENT, "nas", "1.2.0", "linux",
        grants(ClientType.AGENT, ConnectionScope.SPORT, ConnectionScope.FRIENDS_READ),
        at("2026-10-01T09:00:00Z"), at("2026-10-01T09:00:00Z"), at("2026-10-05T08:59:00Z"), live = true,
        ItmoSession("8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a01", at("2026-12-30T09:00:00Z")), ItmoStatus.OK, revokedAt = null,
        TestClients.AGENT.id, appInfo(ClientType.AGENT), listOf(Grants.ITMO_REFRESH), identity = false,
    )
    val mcpConnection = ConnectionInfo(
        MCP_CONNECTION_ID, ClientType.MCP, "MacBook Air", "0.4.0", null, grants(ClientType.MCP, ConnectionScope.LINKS_READ),
        at("2026-09-20T09:00:00Z"), at("2026-09-20T09:00:00Z"), null, live = false,
        ItmoSession("8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a02", at("2026-12-19T09:00:00Z")), ItmoStatus.CLOSED,
        revokedAt = at("2026-10-04T09:00:00Z"), TestClients.MCP.id, appInfo(ClientType.MCP), listOf(Grants.ITMO_REFRESH, Grants.ITMO_SSO),
        identity = false,
    )
    val webConnection = ConnectionInfo(
        WEB_CONNECTION_ID, ClientType.WEB, "Chrome, macOS", "abc123", null, grants(ClientType.WEB, ConnectionScope.USER),
        at("2026-10-02T09:00:00Z"), at("2026-10-04T09:00:00Z"), at("2026-10-05T08:30:00Z"), live = false, null,
        ItmoStatus.NONE, revokedAt = null, TestClients.WEB.id, appInfo(ClientType.WEB), emptyList(), identity = false,
    )

    /**
     * Backend's identity key in the fixtures: [TestKeys.fixed] of 2, so `claimPairChallengeIdentity` verifies against
     * `pairJwks` and both stay the same between runs.
     */
    private val identityTokens = IdentityTokens(
        ConnectionsConfig(identity = ConnectionsConfig.Identity(TestKeys.privateKeyText(TestKeys.fixed(2).private))),
        Clock.fixed(NOW, ZoneOffset.UTC),
    )
    val jwks = identityTokens.jwks()
    val identityJwt = identityTokens.issue(TestClients.SERVICE.id, VIEWER_ISU, "Студент Тестовый", SERVICE_CONNECTION_ID, uuid(801))

    /** A confidential hosted service granted `identity` and no scope. */
    val serviceConnection = ConnectionInfo(
        SERVICE_CONNECTION_ID, ClientType.APP, "Synthetic service", null, null,
        TestClients.SERVICE.scopes.map {
            ScopeGrant(scopeInfo(it), false)
        },
        at("2026-10-05T09:00:00Z"), at("2026-10-05T09:00:00Z"), null, live = false, null, ItmoStatus.NONE, revokedAt = null,
        TestClients.SERVICE.id, ConnectionService.appInfo(TestClients.SERVICE), emptyList(), identity = true,
    )
    val userDevices = UserDevices(
        listOf(agentConnection, webConnection, mcpConnection),
        listOf(
            InstallInfo(
                INSTALL_ID, AppPlatform.ANDROID, "Google Pixel 8", "36", "2.4.0", at("2026-09-01T09:00:00Z"), NOW,
                pushEnabled = true, signedOutAt = null, sid = "8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a03", current = true,
            ),
            InstallInfo(
                OTHER_INSTALL_ID, AppPlatform.IOS, null, null, "2.4.0", at("2026-09-10T09:00:00Z"), at("2026-10-03T21:40:00Z"),
                pushEnabled = false, signedOutAt = at("2026-10-04T12:00:00Z"), sid = null, current = false,
            ),
        ),
    )

    // endregion users

    // region devices and schedule

    val registerDevice = RegisterDeviceRequest(fcmToken = "synthetic-fcm-token", deviceName = "Pixel 8 (synthetic)")

    /** Registration v2 as the iOS app sends it, with alerts turned off. */
    val registerDeviceIos = RegisterDeviceRequest(
        fcmToken = "synthetic-ios-fcm-token",
        deviceName = "iPhone 15 (synthetic)",
        platform = AppPlatform.IOS,
        alertsAllowed = false,
        appVersion = "2.3.0",
    )
    val unregisterDevice = UnregisterDeviceRequest(fcmToken = "synthetic-fcm-token")
    val idToken = IdTokenRequest(idToken = "synthetic.id.token")

    private val lecture = LessonDto(
        pairId = PAIR_ID, date = LESSON_DATE, start = LocalTime.parse("08:20"), end = LocalTime.parse("09:50"),
        type = "Лекции", typeId = 1, note = "Принести ноутбук", subjectName = "Математический анализ",
        subjectId = SUBJECT_ID, groupName = "ЛЕК МАТАН 3.1", flowId = FLOW_ID, flowTypeId = 2,
        teacherIsu = TEACHER_ISU.toLong(), teacherFio = "Преподаватель Тестовый", room = "1404", building = "Кронверкский пр., д.49",
        buildingId = 13, mainBuildingId = 13, format = "Очно", formatId = 1,
    )
    private val online = LessonDto(
        pairId = PAIR_ID + 1, date = LESSON_DATE, start = LocalTime.parse("10:00"), end = LocalTime.parse("11:30"),
        type = "Практические занятия", typeId = 3, note = null, subjectName = "Программирование", subjectId = 502,
        groupName = "ПРАК ПРОГ 3.1.2", flowId = 7002, flowTypeId = 2, teacherIsu = null, teacherFio = null, room = null,
        building = null, buildingId = null, mainBuildingId = null, format = "Дистанционно", formatId = 3,
    )

    val lessonSync = LessonSyncRequest(listOf(lecture, online), WEEK_START, WEEK_END)

    /** `GET /api/schedule/friends`: each friend with the day's lessons by start. */
    val friendDays = listOf(FriendDay(friendData, listOf(lecture, online)), FriendDay(second, listOf(online)))

    val lessons: List<LessonEntity> = lessonSync.lessons.map { lesson ->
        LessonEntity(
            userIsu = FRIEND_ISU, date = lesson.date, pairId = lesson.pairId, subjectId = lesson.subjectId,
            subjectName = lesson.subjectName, teacherIsu = lesson.teacherIsu, teacherFio = lesson.teacherFio,
            start = lesson.start, end = lesson.end, type = lesson.type, typeId = lesson.typeId, groupName = lesson.groupName,
            flowId = lesson.flowId, flowTypeId = lesson.flowTypeId, note = lesson.note, room = lesson.room,
            building = lesson.building, buildingId = lesson.buildingId, mainBuildingId = lesson.mainBuildingId,
            format = lesson.format, formatId = lesson.formatId,
        )
    }

    // endregion devices and schedule

    // region links

    private fun link(
        n: Int,
        category: LinkCategory,
        visibility: LinkVisibility,
        status: SubjectLinkStatus,
        mine: Boolean,
        period: String = PERIOD,
        title: String? = "Материалы",
        reviewNote: String? = null,
        myVote: Int = 0,
        reportedByMe: Boolean = false,
    ) = SubjectLink(
        id = uuid(100 + n), subjectId = SUBJECT_ID, subjectName = "Математический анализ", periodKey = period,
        category = category, url = "https://example.org/links/$n", title = title, visibility = visibility,
        flowId = if (visibility == LinkVisibility.FLOW) FLOW_ID else null,
        audienceLabel = if (visibility == LinkVisibility.FLOW) "ЛЕК МАТАН 3.1" else null,
        status = status, reviewNote = reviewNote, score = 3 - n, myVote = myVote, isMine = mine,
        reportedByMe = reportedByMe, author = if (mine) null else friendData,
        updatedAt = at("2026-10-0${1 + n % 4}T10:00:00Z"),
    )

    private val ownPrivate = link(1, LinkCategory.SCORES, LinkVisibility.PRIVATE, SubjectLinkStatus.PRIVATE, true, title = null)
    private val ownPending = link(2, LinkCategory.QUEUE, LinkVisibility.FLOW, SubjectLinkStatus.PENDING, true)
    private val ownRejected = link(
        3,
        LinkCategory.CHAT,
        LinkVisibility.ALL,
        SubjectLinkStatus.REJECTED,
        true,
        reviewNote = "Ссылка ведёт не на тот предмет",
    )
    private val ownHidden = link(4, LinkCategory.OTHER, LinkVisibility.ALL, SubjectLinkStatus.HIDDEN, true)
    val sharedLink = link(
        0,
        LinkCategory.MATERIALS,
        LinkVisibility.ALL,
        SubjectLinkStatus.PUBLISHED,
        false,
        myVote = 1,
        reportedByMe = true,
    )
    private val sharedFlow = link(5, LinkCategory.TASKS, LinkVisibility.FLOW, SubjectLinkStatus.PUBLISHED, false, myVote = -1)
    private val sharedNotes = link(6, LinkCategory.NOTES, LinkVisibility.ALL, SubjectLinkStatus.PUBLISHED, false, title = null)
    private val previousRecordings = link(
        7,
        LinkCategory.RECORDINGS,
        LinkVisibility.ALL,
        SubjectLinkStatus.PUBLISHED,
        false,
        period = "2025-1",
    )
    private val previousExam = link(
        8,
        LinkCategory.EXAM,
        LinkVisibility.ALL,
        SubjectLinkStatus.PUBLISHED,
        false,
        period = "2025-1",
        myVote = 1,
    )

    val subjectLinks = SubjectLinksResponse(
        mine = listOf(ownPrivate, ownPending, ownRejected, ownHidden),
        shared = listOf(sharedLink, sharedFlow, sharedNotes),
        previous = listOf(previousRecordings, previousExam),
        pinnedId = sharedLink.id,
        audiences = listOf(LinkAudience(FLOW_ID, "ЛЕК МАТАН 3.1", 1, 1), LinkAudience(7003, "ПРАК МАТАН 3.1.2", 3, 2)),
        premoderation = true,
    )

    val pinnedLinks = SubjectLinksResponse(
        mine = listOf(ownPending),
        shared = emptyList(),
        previous = emptyList(),
        pinnedId = null,
        audiences = emptyList(),
        premoderation = false,
    )

    val savedLink = ownPending.copy(id = LINK_ID)

    val saveLink = SaveSubjectLinkRequest(
        subjectId = SUBJECT_ID,
        subjectName = "Математический анализ",
        periodKey = PERIOD,
        category = LinkCategory.MATERIALS,
        url = "https://example.org/links/new",
        title = "Конспекты лекций",
        visibility = LinkVisibility.FLOW,
        flowId = FLOW_ID,
    )
    val pinLink = PinSubjectLinkRequest(periodKey = PERIOD, linkId = LINK_ID)
    val vote = ResourceVoteRequest(1)
    val report = ModerationReportRequest(ReportReason.OTHER, "Синтетическая жалоба")

    // endregion links

    // region reviews

    private fun scales(vararg values: SummaryScaleValue) = SummaryScaleKind.entries.zip(values.toList()) { kind, value ->
        TeacherSummaryScale(kind, value, if (value == SummaryScaleValue.NOT_ENOUGH_DATA) null else "Синтетическое пояснение")
    }

    private fun summary(confidence: SummaryConfidence, level: SummaryLevel, tags: List<SummaryTag>, vararg values: SummaryScaleValue) =
        TeacherSummary(
            reviewCount = 7, description = "Синтетическое описание отзывов.", pros = listOf("Понятно объясняет"),
            cons = listOf("Строгие сроки"), tags = tags, scales = scales(*values), level = level, confidence = confidence,
            generatedAt = at("2026-10-04T03:00:00Z"),
        )

    private val namedReview = TeacherReview(
        id = REVIEW_ID, kind = TeacherReviewKind.COMMUNITY, subjectTitle = "Математический анализ", writtenOn = LESSON_DATE,
        writtenBeforeYear = null, text = "Синтетический отзыв под именем.", score = 4, myVote = 1, verified = true,
        reportedByMe = false, author = friendData, sourceTitle = null, sourceLink = null,
    )
    private val anonymousReview = TeacherReview(
        id = uuid(202), kind = TeacherReviewKind.COMMUNITY, subjectTitle = null, writtenOn = LESSON_DATE.minusDays(30),
        writtenBeforeYear = null, text = "Синтетический анонимный отзыв.", score = -1, myVote = -1, verified = false,
        reportedByMe = true, author = null, sourceTitle = null, sourceLink = null,
    )
    private val copiedReview = TeacherReview(
        id = uuid(203), kind = TeacherReviewKind.REVIEWS, subjectTitle = "Программирование", writtenOn = null,
        writtenBeforeYear = 2024, text = "Синтетическая копия отзыва.", score = 0, myVote = 0, verified = false,
        reportedByMe = false, author = null, sourceTitle = "Reviews", sourceLink = "https://example.org/reviews/1",
    )

    private fun own(status: TeacherReviewStatus, note: String? = null) = OwnTeacherReview(
        id = uuid(210), subjectTitle = "Математический анализ", text = "Мой синтетический отзыв.", anonymous = true,
        status = status, reviewNote = note, score = 2, verified = status == TeacherReviewStatus.PUBLISHED,
        writtenOn = LESSON_DATE,
    )

    private fun reviews(reviews: List<TeacherReview>, mine: OwnTeacherReview?, summary: TeacherSummary?, canWrite: Boolean = true) =
        TeacherReviewsResponse(
            teacherIsu = TEACHER_ISU, providerUrl = "https://example.org/reviews", reviews = reviews, mine = mine,
            canWrite = canWrite, canVote = true, canReport = true, knownTeacher = true, summary = summary,
        )

    private val tagsA = listOf(
        SummaryTag.STRICT_DEFENSE, SummaryTag.HARD_EXAM, SummaryTag.STRICT_DEADLINES,
        SummaryTag.ATTENDANCE_REQUIRED, SummaryTag.CLEAR_REQUIREMENTS, SummaryTag.QUICK_REPLIES, SummaryTag.MANY_LABS,
        SummaryTag.HEAVY_HOMEWORK, SummaryTag.FREQUENT_TESTS, SummaryTag.ASKS_THEORY,
    )
    private val tagsB = listOf(
        SummaryTag.SOFT_DEFENSE, SummaryTag.EASY_EXAM, SummaryTag.FLEXIBLE_DEADLINES,
        SummaryTag.ATTENDANCE_OPTIONAL, SummaryTag.UNCLEAR_REQUIREMENTS, SummaryTag.HARD_TO_REACH, SummaryTag.AUTOMAT,
        SummaryTag.BONUS_POINTS, SummaryTag.INTERESTING_CLASSES, SummaryTag.READS_SLIDES,
    )

    val teacherReviews = reviews(
        listOf(namedReview, anonymousReview, copiedReview),
        own(TeacherReviewStatus.PUBLISHED),
        summary(
            SummaryConfidence.HIGH,
            SummaryLevel.POSITIVE,
            tagsA,
            SummaryScaleValue.HIGH,
            SummaryScaleValue.MEDIUM,
            SummaryScaleValue.LOW,
            SummaryScaleValue.NOT_ENOUGH_DATA,
            SummaryScaleValue.HIGH,
        ),
    )
    val savedReview = reviews(
        emptyList(),
        own(TeacherReviewStatus.PENDING),
        summary(
            SummaryConfidence.MEDIUM,
            SummaryLevel.MIXED,
            tagsB,
            SummaryScaleValue.LOW,
            SummaryScaleValue.LOW,
            SummaryScaleValue.MEDIUM,
            SummaryScaleValue.MEDIUM,
            SummaryScaleValue.NOT_ENOUGH_DATA,
        ),
    )
    val deletedReview = reviews(listOf(copiedReview), null, null, canWrite = false)
    val votedReview = reviews(
        listOf(namedReview),
        own(TeacherReviewStatus.REJECTED, "Отзыв не о преподавателе"),
        summary(
            SummaryConfidence.LOW,
            SummaryLevel.NEGATIVE,
            emptyList(),
            SummaryScaleValue.NOT_ENOUGH_DATA,
            SummaryScaleValue.NOT_ENOUGH_DATA,
            SummaryScaleValue.NOT_ENOUGH_DATA,
            SummaryScaleValue.NOT_ENOUGH_DATA,
            SummaryScaleValue.NOT_ENOUGH_DATA,
        ),
    )
    val reportedReview = reviews(listOf(anonymousReview), own(TeacherReviewStatus.HIDDEN), null)

    val summaryLevels = SummaryLevel.entries.mapIndexed { index, level -> TeacherSummaryLevel(TEACHER_ISU + index, level) }

    val reviewHints = TeacherReviewHints(TEACHER_ISU, coach = true, subjects = listOf("Физическая культура", "Математический анализ"))

    val saveReview = SaveTeacherReviewRequest(
        subjectTitle = "Математический анализ",
        text = "Синтетический текст отзыва.",
        anonymous = false,
        flowIds = listOf(FLOW_ID, 7002),
    )

    // endregion reviews

    // region moderation

    private val history = SubmitterHistory(
        approved = 5,
        rejected = 1,
        dismissedReports = 2,
        activeRestrictions = restrictions.take(1),
    )

    private fun linkRevision(number: Int, status: LinkRevisionStatus, note: String? = null) = SubjectLinkRevision(
        id = uuid(110 + number), linkId = LINK_ID, number = number, category = LinkCategory.MATERIALS,
        url = "https://example.org/links/new", title = if (number == 1) null else "Конспекты лекций",
        visibility = LinkVisibility.ALL, flowId = null, status = status, submittedAt = at("2026-10-0${number}T07:00:00Z"),
        decidedAt = if (status == LinkRevisionStatus.PENDING) null else at("2026-10-0${number}T08:00:00Z"), note = note,
        flowOptions = null,
    )

    private fun reviewRevision(number: Int, status: ReviewRevisionStatus, note: String? = null) = TeacherReviewRevision(
        id = uuid(220 + number), reviewId = REVIEW_ID, number = number,
        subjectTitle = if (number == 1) null else "Математический анализ", text = "Синтетическая редакция $number.",
        status = status, submittedAt = at("2026-09-2${number}T07:00:00Z"),
        decidedAt = if (status == ReviewRevisionStatus.PENDING) null else at("2026-09-2${number}T08:00:00Z"), note = note,
    )

    private val moderatedReview = ModeratedTeacherReview(
        id = REVIEW_ID, teacherIsu = TEACHER_ISU, teacherName = "Преподаватель Тестовый", anonymous = true,
        status = TeacherReviewStatus.PUBLISHED, reviewNote = null, shown = reviewRevision(1, ReviewRevisionStatus.APPROVED),
        score = -4, hidden = false, verification = ReviewVerification.VERIFIED,
        verifiedBasis = ReviewVerificationBasis.ISU_FLOW, verifiedFlowId = FLOW_ID,
    )

    private fun decision(
        n: Int,
        action: ModerationAction,
        actor: ModerationActor = ModerationActor.MODERATOR,
        days: Int? = 30,
        revertedAt: Instant? = null,
        revertibleUntil: Instant? = null,
    ) = ModerationDecision(
        id = uuid(310 + n),
        moderatorId = if (actor == ModerationActor.POLICY) null else uuid(3),
        action = action,
        note = if (n % 2 == 0) null else "Синтетическое решение $n",
        restriction = if (action == ModerationAction.RESTRICT_USER) RestrictionRequest(RestrictionCapability.REPORT, days) else null,
        createdAt = at("2026-10-0${1 + n % 4}T1$n:00:00Z"),
        actor = actor,
        revertedAt = revertedAt,
        revertibleUntil = revertibleUntil,
    )

    private fun case(
        n: Int,
        type: ModerationTargetType,
        status: ModerationCaseStatus,
        reason: ModerationCaseReason,
        target: ModerationCaseTarget?,
        vararg decisions: ModerationDecision,
    ) = ModerationCase(uuid(300 + n), type, status, reason, at("2026-10-0${n}T06:00:00Z"), target, decisions.toList())

    private fun linkTarget(revision: SubjectLinkRevision, reports: List<ModerationReport> = emptyList()) =
        SubjectLinkTarget(revision, savedLink, friendData, reports, history)

    private fun reviewTarget(
        revision: TeacherReviewRevision,
        review: ModeratedTeacherReview = moderatedReview,
        reports: List<ModerationReport> = emptyList(),
    ) = TeacherReviewTarget(revision, review, friendData, reports, history)

    private val linkReports = listOf(
        ModerationReport(ReportReason.BROKEN, "Не открывается", at("2026-10-05T07:10:00Z")),
        ModerationReport(ReportReason.WRONG_SUBJECT, null, at("2026-10-05T07:20:00Z")),
        ModerationReport(ReportReason.SPAM, null, at("2026-10-05T07:30:00Z")),
        ModerationReport(ReportReason.OTHER, "Другое", at("2026-10-05T07:40:00Z")),
    )
    private val reviewReports = listOf(
        ModerationReport(ReportReason.OFFENSIVE, null, at("2026-09-28T07:10:00Z")),
        ModerationReport(ReportReason.WRONG_TEACHER, "Другой преподаватель", at("2026-09-28T07:20:00Z")),
    )

    /** Fixture data, not the route's filtering: the list shows every case status and target side by side. */
    val cases = listOf(
        case(
            1,
            ModerationTargetType.SUBJECT_RESOURCE,
            ModerationCaseStatus.OPEN,
            ModerationCaseReason.SUBMISSION,
            linkTarget(linkRevision(2, LinkRevisionStatus.PENDING), linkReports),
        ),
        case(
            2,
            ModerationTargetType.TEACHER_REVIEW,
            ModerationCaseStatus.RESOLVED,
            ModerationCaseReason.REPORTS,
            reviewTarget(
                reviewRevision(2, ReviewRevisionStatus.REJECTED, "Оскорбления"),
                moderatedReview.copy(
                    status = TeacherReviewStatus.HIDDEN,
                    reviewNote = "Скрыт по жалобам",
                    hidden = true,
                    verification = ReviewVerification.PENDING,
                    verifiedBasis = null,
                    verifiedFlowId = null,
                    teacherName = null,
                ),
                reviewReports,
            ),
            decision(1, ModerationAction.HIDE, revertedAt = at("2026-10-02T11:05:00Z")),
            decision(2, ModerationAction.RESTRICT_USER),
            decision(3, ModerationAction.HIDE_ALL_BY_USER),
        ),
        case(
            3,
            ModerationTargetType.SUBJECT_RESOURCE,
            ModerationCaseStatus.WITHDRAWN,
            ModerationCaseReason.VOTES,
            null,
            decision(4, ModerationAction.APPROVE, ModerationActor.POLICY),
        ),
        case(
            4,
            ModerationTargetType.TEACHER_REVIEW,
            ModerationCaseStatus.OPEN,
            ModerationCaseReason.SUBMISSION,
            reviewTarget(
                reviewRevision(3, ReviewRevisionStatus.PENDING),
                moderatedReview.copy(
                    status = TeacherReviewStatus.PENDING,
                    shown = null,
                    score = 0,
                    verification = ReviewVerification.UNVERIFIED,
                    verifiedBasis = null,
                    verifiedFlowId = null,
                ),
            ),
        ),
        case(
            5,
            ModerationTargetType.SUBJECT_RESOURCE,
            ModerationCaseStatus.RESOLVED,
            ModerationCaseReason.SUBMISSION,
            linkTarget(linkRevision(3, LinkRevisionStatus.REJECTED, "Ссылка ведёт не на тот предмет")),
            decision(5, ModerationAction.REJECT, revertibleUntil = at("2026-10-02T15:10:00Z")),
        ),
        case(
            6,
            ModerationTargetType.SUBJECT_RESOURCE,
            ModerationCaseStatus.WITHDRAWN,
            ModerationCaseReason.SUBMISSION,
            linkTarget(linkRevision(1, LinkRevisionStatus.WITHDRAWN)),
        ),
        case(
            7,
            ModerationTargetType.TEACHER_REVIEW,
            ModerationCaseStatus.WITHDRAWN,
            ModerationCaseReason.SUBMISSION,
            reviewTarget(reviewRevision(4, ReviewRevisionStatus.WITHDRAWN)),
        ),
    )

    val decided = case(
        1, ModerationTargetType.SUBJECT_RESOURCE, ModerationCaseStatus.RESOLVED, ModerationCaseReason.SUBMISSION,
        linkTarget(linkRevision(2, LinkRevisionStatus.APPROVED, "Одобрено"), linkReports),
        decision(6, ModerationAction.APPROVE), decision(7, ModerationAction.RESTORE), decision(8, ModerationAction.DISMISS),
        decision(9, ModerationAction.RESTRICT_USER, days = null),
    )

    /** A submission whose approval was reverted: the case is open again and keeps both steps. */
    val reverted = case(
        1,
        ModerationTargetType.SUBJECT_RESOURCE,
        ModerationCaseStatus.OPEN,
        ModerationCaseReason.SUBMISSION,
        linkTarget(linkRevision(2, LinkRevisionStatus.PENDING), linkReports),
        decision(6, ModerationAction.APPROVE, revertedAt = at("2026-10-03T16:04:00Z")),
    )

    val decision = ModerationDecisionRequest(
        ModerationAction.RESTRICT_USER,
        "Синтетическое ограничение",
        RestrictionRequest(RestrictionCapability.SUBMIT_RESOURCES, 7),
    )

    val moderationSettings = ModerationSettings(
        mapOf(
            ModerationTargetType.SUBJECT_RESOURCE to ModerationPolicy(),
            ModerationTargetType.TEACHER_REVIEW to ModerationPolicy(
                premoderation = false,
                reportThreshold = 2,
                voteThreshold = -5,
                dailySubmissionLimit = 3,
                dailyReportLimit = 5,
            ),
        ),
    )

    // endregion moderation

    // region sport

    private fun sportLesson(id: Long, start: String, buildingId: Long? = 13) = SportLessonDto(
        id = id, sectionId = 41, sectionName = "Плавание", sectionLevel = 1, level = 1, typeId = 2,
        buildingId = buildingId, roomName = if (buildingId == null) "Онлайн" else "Бассейн",
        start = odt("$start+03:00"), end = odt("$start+03:00").plusMinutes(90), timeSlotId = 3,
        teacherIsu = TEACHER_ISU.toLong(), teacherFio = "Тренер Тестовый",
    )

    private val lesson = sportLesson(SPORT_LESSON_ID, "2026-10-07T10:00:00")
    private val onlineLesson = sportLesson(SPORT_LESSON_ID + 1, "2026-10-08T12:00:00", buildingId = null)
    private val prototype = sportLesson(PROTOTYPE_LESSON_ID, "2026-09-30T10:00:00")

    val fcmLessons = listOf(lesson, onlineLesson)

    private fun free(id: Long, status: QueueEntryStatus, lesson: SportLessonDto = this.lesson) = SportFreeSignEntry(
        id = id, lessonId = lesson.id, position = id.toInt() % 5 + 1, total = 6, isCancelled = false, status = status,
        createdAt = odt("2026-10-0${id % 4 + 1}T08:00:00Z"),
        firstNotifiedAt = if (status == QueueEntryStatus.WAITING) null else odt("2026-10-05T08:10:00Z"),
        lastNotifiedAt = if (status == QueueEntryStatus.WAITING) null else odt("2026-10-05T08:40:00Z"),
        cancelledAt = null,
        satisfiedAt = if (status == QueueEntryStatus.SATISFIED) odt("2026-10-05T08:45:00Z") else null,
        expiredAt = if (status == QueueEntryStatus.EXPIRED) odt("2026-10-05T08:50:00Z") else null,
        notificationAttempts = if (status == QueueEntryStatus.WAITING) 0 else 3, maxNotificationAttempts = 3,
        targetLesson = lesson, forceSign = id % 2 == 0L,
    )

    private fun auto(id: Long, status: QueueEntryStatus, real: SportLessonDto? = null) = SportAutoSignEntry(
        id = id, prototypeLessonId = PROTOTYPE_LESSON_ID, realLessonId = real?.id, position = 1, total = 2,
        isCancelled = status == QueueEntryStatus.EXPIRED, status = status, createdAt = odt("2026-09-25T08:00:00Z"),
        firstNotifiedAt = real?.let { odt("2026-10-05T08:10:00Z") }, lastNotifiedAt = real?.let { odt("2026-10-05T08:40:00Z") },
        cancelledAt = if (status == QueueEntryStatus.EXPIRED) odt("2026-10-05T08:55:00Z") else null,
        satisfiedAt = if (status == QueueEntryStatus.SATISFIED) odt("2026-10-05T08:45:00Z") else null,
        expiredAt = if (status == QueueEntryStatus.EXPIRED) odt("2026-10-05T08:50:00Z") else null,
        notificationAttempts = if (real == null) 0 else 2, maxNotificationAttempts = 3, targetLesson = prototype, realLesson = real,
    )

    val freeEntries = listOf(
        free(FREE_ENTRY_ID, QueueEntryStatus.WAITING),
        free(12, QueueEntryStatus.NOTIFIED, onlineLesson),
        free(13, QueueEntryStatus.GAVE_UP_NOTIFYING),
        free(14, QueueEntryStatus.SATISFIED),
        free(15, QueueEntryStatus.EXPIRED).copy(isCancelled = true, cancelledAt = odt("2026-10-05T08:55:00Z")),
    )
    val createdFree = free(16, QueueEntryStatus.WAITING)

    val autoEntries = listOf(
        auto(AUTO_ENTRY_ID, QueueEntryStatus.WAITING),
        auto(22, QueueEntryStatus.NOTIFIED, lesson),
        auto(23, QueueEntryStatus.GAVE_UP_NOTIFYING, lesson),
        auto(24, QueueEntryStatus.SATISFIED, onlineLesson),
        auto(25, QueueEntryStatus.EXPIRED, lesson),
    )
    val createdAuto = auto(26, QueueEntryStatus.WAITING)

    val freeQueues = listOf(SportFreeSignQueue(SPORT_LESSON_ID, 6), SportFreeSignQueue(SPORT_LESSON_ID + 1, 1))
    val autoQueues = listOf(SportAutoSignQueue(PROTOTYPE_LESSON_ID, 2, null), SportAutoSignQueue(9102, 1, SPORT_LESSON_ID))
    val autoLimits = SportAutoSignLimits(limit = 3, available = 0, nextAvailableAt = odt("2026-10-25T08:10:00Z"))

    val friendBookings = FriendsSportBookingsResponse(
        listOf(
            FriendSportBooking(FRIEND_ISU, SPORT_LESSON_ID, null),
            FriendSportBooking(FRIEND_ISU, SPORT_LESSON_ID + 1, freeEntries[1]),
            FriendSportBooking(100003, 9102, autoEntries[1]),
        ),
    )

    val userBookings = UserSportBookingsResponse(listOf(SPORT_LESSON_ID, 9103), listOf(freeEntries[0], autoEntries[1]))

    val sportLessonIds = listOf(SPORT_LESSON_ID, SPORT_LESSON_ID + 1)
    val freeSign = SportFreeSignRequest(lessonId = SPORT_LESSON_ID, forceSign = true)
    val autoSign = SportAutoSignRequest(prototypeLessonId = PROTOTYPE_LESSON_ID)

    val sectionRequest = SportSectionRequest(lessonId = SPORT_LESSON_ID)
    private fun occurrences(of: SportLessonDto, first: SportSectionOccurrenceState?, entryId: Long?) = listOf(
        SportSectionDate(of.start.plusWeeks(2), of.end.plusWeeks(2), first, entryId, entryId?.let { 2 }, entryId?.let { 5 }),
        SportSectionDate(of.start.plusWeeks(4), of.end.plusWeeks(4), SportSectionOccurrenceState.SKIPPED, null),
        SportSectionDate(of.start.plusWeeks(6), of.end.plusWeeks(6), null, null),
    )
    val mySection = MySportSection(
        id = SECTION_ID,
        lesson = lesson,
        occurrences = occurrences(lesson, SportSectionOccurrenceState.QUEUED, AUTO_ENTRY_ID),
        place = 3,
        subscribers = 7,
        createdAt = odt("2026-10-01T08:00:00Z"),
    )
    val mySections = listOf(
        mySection,
        mySection.copy(
            id = SECTION_ID + 1,
            lesson = onlineLesson,
            occurrences = occurrences(onlineLesson, SportSectionOccurrenceState.LIMIT, null),
            place = 1,
            subscribers = 1,
        ),
    )
    val sectionOccurrence = SportSectionOccurrenceRequest(start = odt("2026-11-04T07:00:00Z"), skipped = true)
    val attemptReport = SportAttemptReportRequest(
        attempt = "sport-free:$FREE_ENTRY_ID:3",
        lessonId = SPORT_LESSON_ID,
        outcome = SportAttemptOutcome.FAILED,
        reason = "timeout",
        receivedAt = odt("2026-10-07T06:00:01Z"),
        startedAt = odt("2026-10-07T06:04:30Z"),
        finishedAt = odt("2026-10-07T06:04:45Z"),
    )

    /** Android names the FCM priorities; here a high-priority message FCM delivered as normal. */
    val attemptReportAndroid = SportAttemptReportRequest(
        attempt = "sport-auto:$AUTO_ENTRY_ID:1",
        lessonId = SPORT_LESSON_ID,
        outcome = SportAttemptOutcome.SKIPPED,
        reason = "lesson_ended",
        receivedAt = odt("2026-10-07T07:31:00Z"),
        startedAt = null,
        finishedAt = odt("2026-10-07T07:31:02Z"),
        priority = SportAttemptPriority.NORMAL,
        originalPriority = SportAttemptPriority.HIGH,
    )
    val sectionSlots = listOf(
        SportSectionSlot(SPORT_LESSON_ID, subscribers = 7, cap = 12, full = false, subscriptionId = SECTION_ID, place = 3),
        SportSectionSlot(SPORT_LESSON_ID + 1, subscribers = 12, cap = 12, full = true, subscriptionId = null, place = null),
    )

    // endregion sport

    // region sheets

    /** A sanitised analyzer rule of schema version 1: one direct and one computed route of a synthetic sheet. */
    val sheetRule: JsonNode = tools.jackson.databind.json.JsonMapper.builder().build().readTree(
        """
        {"schema_version":1,"decision":"mixed","summary":"Сумма баллов за работы и экзамен",
         "tabs":[{"sheet":"Группа 1","gid":"0","role":"active_roster"},{"sheet":"Шаблон","gid":null,"role":"template"}],
         "routes":[
          {"id":"r1","purpose":"current_accumulated","kind":"compute","sheet":"Группа 1","gid":"0",
           "identity":[{"sheet":"Группа 1","gid":"0","isu_column":"B","name_column":"C","first_student_row":4}],
           "source":null,
           "calculation":{"op":"sum","args":[{"op":"cell","sheet":"Группа 1","gid":"0","column":"D"},
             {"op":"round","arg":{"op":"cell","sheet":"Группа 1","gid":"0","column":"E"},"digits":1},
             {"op":"number","value":0.5}]},
           "blank_policy":"ignore_blank_inputs","explanation":"Сумма работ и бонуса","review_required":true,"warnings":[]},
          {"id":"r2","purpose":"official_total","kind":"direct","sheet":"Группа 1","gid":"0",
           "identity":[{"sheet":"Группа 1","gid":"0","isu_column":null,"name_column":"C","first_student_row":4}],
           "source":{"sheet":"Группа 1","gid":"0","column":"R"},"calculation":null,
           "blank_policy":"preserve","explanation":"Итог преподавателя","review_required":true,
           "warnings":["Итог может быть 0 при недопуске"]}
         ]}
        """,
    )
    val readySheetRule = SheetRuleResponse(SheetRuleState.READY, sheetRule, odt("2026-10-04T12:00:00Z").toInstant(), null)
    val failedSheetRule = SheetRuleResponse(SheetRuleState.FAILED, null, null, "closed")

    // endregion sheets
}
