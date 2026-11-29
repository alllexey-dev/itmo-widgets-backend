package dev.alllexey.itmowidgets.backend.feature.admin.web

import dev.alllexey.itmowidgets.backend.feature.activity.persistence.ActiveWeekRepository
import dev.alllexey.itmowidgets.backend.feature.activity.persistence.PeopleDailyRepository
import dev.alllexey.itmowidgets.backend.feature.activity.service.PeopleStatistics
import dev.alllexey.itmowidgets.backend.feature.activity.service.UserLastSeen
import dev.alllexey.itmowidgets.backend.feature.admin.model.AdminAuditEntity
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.AdminAuditRepository
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.AdminRestrictionRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.AdminUserSearchRepository
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.GraphLinkRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.GraphUserRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.LabelCount
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.SportOutcomeRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.TargetCountRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserCountRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserGroupRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserSummaryRow
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAccess
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAiSummariesService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAudienceStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAuditPageService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAuditService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminConnectionClientsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminDashboardService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminFeatureStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminFriendsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminModerationService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminModerationStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminRestrictionViews
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminReviewsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminServerStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminSheetRulesService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminSportStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminSystemService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminUserSummaries
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminUsersService
import dev.alllexey.itmowidgets.backend.feature.app.model.AppSettingEntity
import dev.alllexey.itmowidgets.backend.feature.app.persistence.AppSettingRepository
import dev.alllexey.itmowidgets.backend.feature.app.service.AppSettingStore
import dev.alllexey.itmowidgets.backend.feature.app.service.AppVersionSettings
import dev.alllexey.itmowidgets.backend.feature.clients.persistence.ClientInstanceRepository
import dev.alllexey.itmowidgets.backend.feature.connections.model.ConnectionClient
import dev.alllexey.itmowidgets.backend.feature.connections.persistence.ConnectionStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.connections.service.ClientAccessService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionClientRegistry
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionStatistics
import dev.alllexey.itmowidgets.backend.feature.connections.service.SavedClient
import dev.alllexey.itmowidgets.backend.feature.credentials.model.CredentialSource
import dev.alllexey.itmowidgets.backend.feature.credentials.model.ServiceCredential
import dev.alllexey.itmowidgets.backend.feature.credentials.model.ServiceCredentialEntity
import dev.alllexey.itmowidgets.backend.feature.credentials.model.ServiceCredentialStatus
import dev.alllexey.itmowidgets.backend.feature.credentials.persistence.ServiceCredentialRepository
import dev.alllexey.itmowidgets.backend.feature.credentials.service.MyItmoStatistics
import dev.alllexey.itmowidgets.backend.feature.credentials.service.ServiceCredentialStore
import dev.alllexey.itmowidgets.backend.feature.links.persistence.LinkStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.links.persistence.SubjectLinkRepository
import dev.alllexey.itmowidgets.backend.feature.links.service.LinkStatistics
import dev.alllexey.itmowidgets.backend.feature.moderation.model.DecisionPrior
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationAction
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationCaseDay
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationCaseReason
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationCaseStatus
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationDecisionEntity
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationTargetType
import dev.alllexey.itmowidgets.backend.feature.moderation.model.RestrictionCapability
import dev.alllexey.itmowidgets.backend.feature.moderation.model.TargetRevisionStatus
import dev.alllexey.itmowidgets.backend.feature.moderation.model.TargetState
import dev.alllexey.itmowidgets.backend.feature.moderation.model.UserRestrictionEntity
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationCaseRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationDecisionRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationDecisionRevertRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationNoticeRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationReportRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationSettingRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.UserRestrictionRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.service.CaseTargetSummary
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationConfig
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationFixture
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationSettingsService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationStatistics
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationTargets
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModeratorAccess
import dev.alllexey.itmowidgets.backend.feature.moderation.service.RestrictionService
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationCaseTarget
import dev.alllexey.itmowidgets.backend.feature.push.persistence.ClientBuildCount
import dev.alllexey.itmowidgets.backend.feature.push.persistence.DeviceRepository
import dev.alllexey.itmowidgets.backend.feature.push.service.PushStatistics
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ExternalReviewSyncStateEntity
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ReviewProvider
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ReviewSyncOutcome
import dev.alllexey.itmowidgets.backend.feature.reviews.model.ReviewVerification
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryRunOutcome
import dev.alllexey.itmowidgets.backend.feature.reviews.model.SummaryRunTrigger
import dev.alllexey.itmowidgets.backend.feature.reviews.model.TeacherSummaryEntity
import dev.alllexey.itmowidgets.backend.feature.reviews.model.TeacherSummaryStateEntity
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.ExternalReviewSyncStateRepository
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.ExternalTeacherReviewRepository
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.ReviewStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.TeacherNameRow
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.TeacherReviewRepository
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.TeacherSummaryRepository
import dev.alllexey.itmowidgets.backend.feature.reviews.persistence.TeacherSummaryStateRepository
import dev.alllexey.itmowidgets.backend.feature.reviews.service.AiSummaryConfig
import dev.alllexey.itmowidgets.backend.feature.reviews.service.ReviewStatistics
import dev.alllexey.itmowidgets.backend.feature.reviews.service.ReviewsSyncConfig
import dev.alllexey.itmowidgets.backend.feature.reviews.service.ReviewsSyncService
import dev.alllexey.itmowidgets.backend.feature.reviews.service.TeacherDisplayNames
import dev.alllexey.itmowidgets.backend.feature.reviews.service.TeacherNamesService
import dev.alllexey.itmowidgets.backend.feature.reviews.service.TeacherSummaryService
import dev.alllexey.itmowidgets.backend.feature.reviews.service.TeacherSummaryViews
import dev.alllexey.itmowidgets.backend.feature.sheets.model.SheetRuleStateEntity
import dev.alllexey.itmowidgets.backend.feature.sheets.persistence.SheetRuleStateRepository
import dev.alllexey.itmowidgets.backend.feature.sheets.persistence.SheetRuleStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.sheets.service.SheetRuleStatistics
import dev.alllexey.itmowidgets.backend.feature.sheets.service.SheetRulesConfig
import dev.alllexey.itmowidgets.backend.feature.social.model.FriendshipEntity
import dev.alllexey.itmowidgets.backend.feature.social.persistence.FriendshipRepository
import dev.alllexey.itmowidgets.backend.feature.social.persistence.SocialStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.social.service.SocialStatistics
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportUpdateErrorCategory
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportUpdateLog
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportUpdateOutcome
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportAutoSignEntryRepository
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportFreeSignEntryRepository
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportUpdateLogRepository
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAutoSignSettings
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportStatistics
import dev.alllexey.itmowidgets.backend.feature.users.model.AccountGroups
import dev.alllexey.itmowidgets.backend.feature.users.model.PrivacyCounts
import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRole
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRoleId
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRoleRepository
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.users.service.UserStatistics
import dev.alllexey.itmowidgets.backend.platform.error.BusinessRuleException
import dev.alllexey.itmowidgets.backend.platform.error.GlobalExceptionHandler
import dev.alllexey.itmowidgets.backend.platform.metrics.DailyCounterReader
import dev.alllexey.itmowidgets.backend.platform.metrics.HttpStatistics
import dev.alllexey.itmowidgets.backend.platform.security.ConnectionAuthentication
import dev.alllexey.itmowidgets.backend.platform.security.JwtAuthFilter
import dev.alllexey.itmowidgets.backend.platform.security.SecurityConfig
import dev.alllexey.itmowidgets.backend.platform.stats.FeatureUsage
import dev.alllexey.itmowidgets.backend.platform.stats.StatsPeriod
import dev.alllexey.itmowidgets.backend.platform.stats.UsageSource
import dev.alllexey.itmowidgets.backend.testing.TestClients
import dev.alllexey.itmowidgets.backend.testing.TestConnections
import dev.alllexey.itmowidgets.backend.testing.TestUsers
import jakarta.servlet.FilterChain
import jakarta.servlet.http.Cookie
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.ArgumentCaptor
import org.mockito.ArgumentMatchers.any
import org.mockito.ArgumentMatchers.anyBoolean
import org.mockito.ArgumentMatchers.anyCollection
import org.mockito.ArgumentMatchers.anyInt
import org.mockito.ArgumentMatchers.anySet
import org.mockito.ArgumentMatchers.anyString
import org.mockito.ArgumentMatchers.nullable
import org.mockito.Mockito.*
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.context.properties.EnableConfigurationProperties
import org.springframework.boot.test.context.TestConfiguration
import org.springframework.boot.webmvc.test.autoconfigure.WebMvcTest
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Import
import org.springframework.data.domain.PageImpl
import org.springframework.data.domain.PageRequest
import org.springframework.data.domain.Pageable
import org.springframework.http.MediaType
import org.springframework.security.test.web.servlet.request.SecurityMockMvcRequestPostProcessors.user
import org.springframework.test.context.TestPropertySource
import org.springframework.test.context.bean.override.mockito.MockitoBean
import org.springframework.test.web.servlet.MockMvc
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.*
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.status
import org.springframework.transaction.PlatformTransactionManager
import org.springframework.transaction.TransactionDefinition
import org.springframework.transaction.support.SimpleTransactionStatus
import tools.jackson.databind.JsonNode
import tools.jackson.databind.ObjectMapper
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneOffset
import java.util.Optional
import java.util.UUID
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** The role matrix of every admin route with the real services and access rules; only persistence is mocked. */
@WebMvcTest(
    AdminConnectionClientsController::class,
    AdminModerationController::class,
    AdminUsersController::class,
    AdminFriendsController::class,
    AdminDashboardController::class,
    AdminSystemController::class,
    AdminAuditController::class,
    AdminReviewsController::class,
    AdminStatsController::class,
)
@Import(
    SecurityConfig::class, GlobalExceptionHandler::class, AdminAccess::class, ModeratorAccess::class, ModerationService::class,
    RestrictionService::class, ModerationSettingsService::class, AdminModerationService::class, AdminUsersService::class,
    AdminFriendsService::class,
    AdminDashboardService::class, AdminSystemService::class, AdminAuditService::class, AdminAuditPageService::class,
    AdminUserSummaries::class, AdminRestrictionViews::class, AppVersionSettings::class, AppSettingStore::class,
    SportAutoSignSettings::class, AdminReviewsService::class, ServiceCredentialStore::class,
    AdminAiSummariesService::class, TeacherSummaryViews::class, TeacherDisplayNames::class, AdminSportStatsService::class,
    SportStatistics::class, AdminModerationStatsService::class, ReviewStatistics::class, LinkStatistics::class,
    ModerationStatistics::class, AdminFeatureStatsService::class, SocialStatistics::class, ConnectionStatistics::class,
    UserStatistics::class, AdminSheetRulesService::class, SheetRuleStatistics::class, AdminAudienceStatsService::class,
    PeopleStatistics::class, AdminServerStatsService::class, HttpStatistics::class, PushStatistics::class,
    MyItmoStatistics::class, AdminConnectionClientsService::class, AdminApiSecurityTest.TimeConfig::class,
)
// A @Bean of a @ConfigurationProperties class would be rebound, so the test binds its values instead.
@TestPropertySource(
    properties = [
        "itmowidgets.ai-summary.enabled=true", "itmowidgets.ai-summary.model=gemini-test-model",
        "itmowidgets.ai-summary.proxy-host=gemini-proxy", "itmowidgets.ai-summary.daily-request-budget=400",
    ],
)
class AdminApiSecurityTest @Autowired constructor(
    private val mvc: MockMvc,
    private val json: ObjectMapper,
    private val usage: RecordingUsage,
) {
    @MockitoBean private lateinit var jwt: JwtAuthFilter

    @MockitoBean private lateinit var clientAccess: ClientAccessService

    @MockitoBean private lateinit var roles: UserRoleRepository

    @MockitoBean private lateinit var users: UserRepository

    @MockitoBean private lateinit var userSearch: AdminUserSearchRepository

    @MockitoBean private lateinit var cases: ModerationCaseRepository

    @MockitoBean private lateinit var decisions: ModerationDecisionRepository

    @MockitoBean private lateinit var reverts: ModerationDecisionRevertRepository

    @MockitoBean private lateinit var notices: ModerationNoticeRepository

    @MockitoBean private lateinit var reports: ModerationReportRepository

    @MockitoBean private lateinit var restrictions: UserRestrictionRepository

    @MockitoBean private lateinit var moderationSettings: ModerationSettingRepository

    @MockitoBean private lateinit var targets: ModerationTargets

    @MockitoBean private lateinit var devices: DeviceRepository

    @MockitoBean private lateinit var clientInstances: ClientInstanceRepository

    @MockitoBean private lateinit var friendships: FriendshipRepository

    @MockitoBean private lateinit var links: SubjectLinkRepository

    @MockitoBean private lateinit var sessions: ConnectionService

    @MockitoBean private lateinit var lastSeen: UserLastSeen

    @MockitoBean private lateinit var peopleDays: PeopleDailyRepository

    @MockitoBean private lateinit var activeWeeks: ActiveWeekRepository

    @MockitoBean private lateinit var counters: DailyCounterReader

    @MockitoBean private lateinit var autoSign: SportAutoSignEntryRepository

    @MockitoBean private lateinit var freeSign: SportFreeSignEntryRepository

    @MockitoBean private lateinit var sportLogs: SportUpdateLogRepository

    @MockitoBean private lateinit var sportStatistics: SportStatisticsRepository

    @MockitoBean private lateinit var reviewStatistics: ReviewStatisticsRepository

    @MockitoBean private lateinit var linkStatistics: LinkStatisticsRepository

    @MockitoBean private lateinit var moderationStatistics: ModerationStatisticsRepository

    @MockitoBean private lateinit var socialStatistics: SocialStatisticsRepository

    @MockitoBean private lateinit var connectionStatistics: ConnectionStatisticsRepository

    @MockitoBean private lateinit var userStatistics: UserStatisticsRepository

    @MockitoBean private lateinit var sheetRuleStatistics: SheetRuleStatisticsRepository

    @MockitoBean private lateinit var sheetRuleStates: SheetRuleStateRepository

    @MockitoBean private lateinit var appSettings: AppSettingRepository

    @MockitoBean private lateinit var audit: AdminAuditRepository

    @MockitoBean private lateinit var reviewsSync: ReviewsSyncService

    @MockitoBean private lateinit var reviews: ExternalTeacherReviewRepository

    @MockitoBean private lateinit var reviewStates: ExternalReviewSyncStateRepository

    @MockitoBean private lateinit var credentialRows: ServiceCredentialRepository

    @MockitoBean private lateinit var ownReviews: TeacherReviewRepository

    @MockitoBean private lateinit var teacherNames: TeacherNamesService

    @MockitoBean private lateinit var summaryRows: TeacherSummaryRepository

    @MockitoBean private lateinit var summaryStates: TeacherSummaryStateRepository

    @MockitoBean private lateinit var summaryService: TeacherSummaryService

    @MockitoBean private lateinit var clientRegistry: ConnectionClientRegistry

    // The web slice has no transaction manager; the service's template only needs one to exist.
    @MockitoBean private lateinit var transactions: PlatformTransactionManager

    @TestConfiguration(proxyBeanMethods = false)
    @EnableConfigurationProperties(ReviewsSyncConfig::class, AiSummaryConfig::class, SheetRulesConfig::class, ModerationConfig::class)
    class TimeConfig {
        @Bean fun clock(): Clock = Clock.fixed(NOW, ZoneOffset.UTC)

        @Bean fun usageSource() = RecordingUsage()

        @Bean fun connectionResolver() = TestConnections.resolver(CONNECTIONS)
    }

    /** The one row of the feature use here; it records the periods it is asked for. */
    class RecordingUsage : UsageSource {
        val periods = mutableListOf<StatsPeriod>()

        override val feature = "SYNTHETIC"

        override fun usage(period: StatsPeriod): FeatureUsage {
            periods += period
            return FeatureUsage(2, setOf(UUID(0, 1), UUID(0, 2)))
        }
    }

    private val admin = TestUsers.user(970100, createdAt = ModerationFixture.now)
    private val moderator = TestUsers.user(970200, createdAt = ModerationFixture.now)
    private val student = TestUsers.user(970300, createdAt = ModerationFixture.now)
    private val author = TestUsers.user(AUTHOR_ISU, createdAt = ModerationFixture.now)
    private val case = ModerationFixture.case()
    private val decision = ModerationDecisionEntity(
        case = case,
        moderator = moderator,
        action = ModerationAction.RESTRICT_USER,
        restrictionCapability = RestrictionCapability.VOTE,
        restrictionDays = 7,
        createdAt = NOW,
    )
    private val resolved = ModerationFixture.case().apply {
        status = ModerationCaseStatus.RESOLVED
        resolvedAt = NOW
    }

    /** The moderator's approval of [resolved], still within the revert window. */
    private val approval = ModerationDecisionEntity(
        case = resolved,
        moderator = moderator,
        action = ModerationAction.APPROVE,
        createdAt = NOW,
        prior = DecisionPrior(TargetState(TargetRevisionStatus.PENDING, null, null, null, NOW), caseResolvedAt = null),
    )
    private val restriction = UserRestrictionEntity(
        user = author,
        capability = RestrictionCapability.VOTE,
        decision = decision,
        reason = "Спам",
        startsAt = NOW,
        expiresAt = NOW.plusSeconds(86_400),
    )
    private val target = object : ModerationTarget {
        override fun targetType() = ModerationTargetType.SUBJECT_RESOURCE
        override fun ownerId(targetId: UUID) = author.id
        override fun isReportable(targetId: UUID, reporterId: UUID) = true
        override fun state(targetId: UUID) = TargetState(TargetRevisionStatus.APPROVED, NOW, null, null, NOW)
        override fun apply(action: ModerationAction, targetId: UUID, decision: ModerationDecisionEntity) = Unit
        override fun revert(targetId: UUID, decision: ModerationDecisionEntity) = Unit
        override fun describe(targetId: UUID, viewerId: UUID): ModerationCaseTarget = ModerationFixture.linkTarget(targetId, author)
        override fun summaries(targetIds: Collection<UUID>) = targetIds.associateWith { id ->
            CaseTargetSummary(
                ModerationFixture.linkTarget(id, author).revision,
                AdminLinkSummary(UUID.randomUUID(), 42, "Предмет", "2026-1", 3, hidden = false),
                author.id,
            )
        }
    }

    @BeforeEach
    fun fixture() {
        usage.periods.clear()
        // Spring 7 declares the status non-null, so TransactionTemplate's callback needs a real one from the mock.
        `when`(transactions.getTransaction(nullable(TransactionDefinition::class.java))).thenReturn(SimpleTransactionStatus())
        doAnswer {
            it.getArgument<FilterChain>(2).doFilter(it.getArgument(0), it.getArgument(1))
            null
        }.`when`(jwt).doFilter(any(), any(), any())
        `when`(roles.existsByUserIdAndRole(admin.id, UserRole.ADMIN)).thenReturn(true)
        `when`(roles.existsByUserIdAndRole(moderator.id, UserRole.MODERATOR)).thenReturn(true)
        CONNECTIONS[SESSION] = TestConnections.web(admin.id, Instant.EPOCH)
        `when`(clientRegistry.all()).thenReturn(TestClients.SEEDED)
        `when`(clientRegistry.find(TestClients.MCP.id)).thenReturn(TestClients.MCP)
        `when`(clientRegistry.save(any(ConnectionClient::class.java) ?: TestClients.MCP)).thenAnswer {
            SavedClient(it.getArgument(0), created = false, revokedConnections = 0)
        }
        for (actor in listOf(admin, moderator)) `when`(users.findById(actor.id)).thenReturn(Optional.of(actor))
        `when`(users.findSummaryRows(anyCollection())).thenAnswer { invocation ->
            val ids = invocation.getArgument<Collection<UUID>>(0)
            listOf(admin, moderator, author).filter {
                it.id in ids
            }.map { UserSummaryRow(it.id, it.isu, it.name, it.pictureUrl, it.createdAt) }
        }
        `when`(users.findGroupRows(anyCollection())).thenReturn(listOf(UserGroupRow(author.id, "P3219", 2, "ФПИиКТ")))
        `when`(users.findIdByIsu(AUTHOR_ISU)).thenReturn(author.id)
        `when`(users.findGraphRows()).thenReturn(listOf(author, student).map { GraphUserRow(it.id, it.isu, it.name, it.pictureUrl) })
        `when`(users.findAllGroupRows()).thenReturn(listOf(UserGroupRow(author.id, "P3219", 2, "ФПИиКТ")))
        `when`(friendships.findGraphRows()).thenReturn(
            listOf(
                GraphLinkRow(AUTHOR_ISU, admin.isu, FriendshipEntity.Status.ACCEPTED),
                GraphLinkRow(student.isu, AUTHOR_ISU, FriendshipEntity.Status.PENDING),
            ),
        )
        `when`(
            userSearch.search(
                nullable(String::class.java),
                anyString(),
                nullable(UserRole::class.java),
                nullable(Boolean::class.javaObjectType),
                any(Instant::class.java) ?: NOW,
                any(Pageable::class.java) ?: PAGE,
            ),
        ).thenAnswer {
            PageImpl(listOf(UserSummaryRow(author.id, author.isu, author.name, null, NOW)), it.getArgument(5), 1)
        }
        `when`(restrictions.countActiveByUsers(listOf(author.id), NOW)).thenReturn(listOf(UserCountRow(author.id, 2)))
        `when`(
            users.findSummaryRowsByIsu(setOf(AUTHOR_ISU)),
        ).thenReturn(listOf(UserSummaryRow(author.id, author.isu, author.name, null, NOW)))
        `when`(roles.findRoleIdsOf(anyCollection())).thenReturn(listOf(UserRoleId(author.id, UserRole.MODERATOR)))
        `when`(roles.grant(author.id, "MODERATOR", NOW)).thenReturn(1)
        `when`(roles.revoke(author.id, UserRole.MODERATOR)).thenReturn(1)
        `when`(devices.findAdminDevices(author.id)).thenReturn(listOf(AdminDevice("Pixel", NOW)))
        `when`(devices.countActiveByClientBuild(any(Instant::class.java) ?: NOW)).thenReturn(
            listOf(clientBuild("ANDROID", "github", "2.3.0-beta.1", 20291, 4), clientBuild(null, null, null, null, 7)),
        )
        `when`(lastSeen.of(author.id)).thenReturn(NOW)

        `when`(
            cases.findPage(
                any(ModerationCaseStatus::class.java) ?: ModerationCaseStatus.OPEN,
                nullable(ModerationCaseReason::class.java),
                any(Pageable::class.java) ?: PAGE,
            ),
        ).thenAnswer {
            PageImpl(listOf(case), it.getArgument(2), 1)
        }
        `when`(cases.findById(case.id)).thenReturn(Optional.of(case))
        `when`(cases.lockById(case.id)).thenReturn(case.id)
        `when`(cases.findById(resolved.id)).thenReturn(Optional.of(resolved))
        `when`(cases.lockById(resolved.id)).thenReturn(resolved.id)
        `when`(decisions.findAllByCaseIdOrderByCreatedAtAscIdAsc(resolved.id)).thenReturn(listOf(approval))
        `when`(roles.findRolesOf(admin.id)).thenReturn(listOf(UserRole.ADMIN))
        `when`(targets.forType(ModerationTargetType.SUBJECT_RESOURCE)).thenReturn(target)
        `when`(reports.countActiveByTargets(ModerationTargetType.SUBJECT_RESOURCE, listOf(case.targetId)))
            .thenReturn(listOf(TargetCountRow(case.targetId, 2)))
        doAnswer { it.getArgument<ModerationDecisionEntity>(0) }.`when`(decisions).save(any())
        `when`(
            restrictions.findAdminPage(
                nullable(Int::class.javaObjectType),
                anyBoolean(),
                any(Instant::class.java) ?: NOW,
                any(Pageable::class.java) ?: PAGE,
                nullable(String::class.java),
                anyString(),
            ),
        ).thenAnswer {
            PageImpl(
                listOf(
                    AdminRestrictionRow(
                        restriction.id, author.id, restriction.capability, restriction.reason, NOW,
                        restriction.expiresAt, null, null, null, case.id,
                    ),
                ),
                it.getArgument(3),
                1,
            )
        }
        `when`(restrictions.findById(restriction.id)).thenReturn(Optional.of(restriction))
        `when`(moderationStatistics.casesPerDay(any(StatsPeriod::class.java) ?: WEEK)).thenAnswer { invocation ->
            invocation.getArgument<StatsPeriod>(0).days.map { ModerationCaseDay(it, 0, 0, 0, backlog = 2) }
        }
        `when`(userStatistics.privacy()).thenReturn(
            SharingVisibility.entries.associateWith { 1L }.let { PrivacyCounts(it, it, it) },
        )
        `when`(userStatistics.groups(anySet())).thenReturn(AccountGroups(emptyList(), emptyList()))
        `when`(userStatistics.accountsAmong(anySet())).thenAnswer { it.getArgument<Set<UUID>>(0) }
        `when`(sheetRuleStates.findById(SheetRuleStateEntity.ID)).thenReturn(
            Optional.of(SheetRuleStateEntity(runningSince = NOW, budgetDay = LocalDate.of(2026, 9, 24), budgetUsed = 2)),
        )

        `when`(sportLogs.findTop50ByOrderByUpdateTimestampDescIdDesc()).thenReturn(
            listOf(
                SportUpdateLog(
                    id = 7, updateTimestamp = NOW,
                    outcome = SportUpdateOutcome.FAILED, durationMillis = 1200,
                    receivedLessons = 0, newLessonsAdded = 0, updatedLessons = 0,
                    skippedLessons = 0, errorCategory = SportUpdateErrorCategory.NETWORK,
                ),
            ),
        )
        `when`(
            sportLogs.countOutcomesSince(any(Instant::class.java) ?: NOW),
        ).thenReturn(listOf(SportOutcomeRow(SportUpdateOutcome.FAILED, 1, 1200)))
        `when`(
            audit.findPage(
                any(Pageable::class.java) ?: PAGE,
                nullable(Int::class.javaObjectType),
                nullable(String::class.java),
                nullable(String::class.java),
                nullable(String::class.java),
                nullable(Instant::class.java),
                nullable(Instant::class.java),
            ),
        ).thenAnswer {
            PageImpl(
                listOf(
                    AdminAuditEntity(
                        actorId = admin.id,
                        action = "ROLE_GRANTED",
                        target = "user:$AUTHOR_ISU",
                        details = "role MODERATOR",
                        createdAt = NOW,
                    ),
                ),
                it.getArgument(0),
                1,
            )
        }
        val storedCredentials = ServiceCredential.entries.map { credential ->
            ServiceCredentialEntity(
                credential.name,
                value = "$STORED_VALUE-${credential.name}",
                status = ServiceCredentialStatus.OK,
                updatedAt = NOW,
                updatedSource = CredentialSource.SEED,
            )
        }
        `when`(credentialRows.findAll()).thenReturn(storedCredentials)
        `when`(credentialRows.lockAll(anyCollection())).thenAnswer { invocation ->
            val keys = invocation.getArgument<Collection<String>>(0)
            storedCredentials.filter { it.key in keys }
        }
        `when`(ownReviews.countByVerification(ReviewVerification.PENDING)).thenReturn(3)
        `when`(ownReviews.countByVerification(ReviewVerification.VERIFIED)).thenReturn(5)
        `when`(ownReviews.countByVerification(ReviewVerification.UNVERIFIED)).thenReturn(1)
        `when`(credentialRows.findById(ServiceCredential.GEMINI_API_KEY.name))
            .thenReturn(Optional.of(storedCredentials.single { it.key == ServiceCredential.GEMINI_API_KEY.name }))
        `when`(summaryStates.findById(TeacherSummaryStateEntity.ID)).thenReturn(
            Optional.of(
                TeacherSummaryStateEntity(
                    lastStartedAt = NOW,
                    lastFinishedAt = NOW,
                    lastTrigger = SummaryRunTrigger.ADMIN,
                    lastOutcome = SummaryRunOutcome.COMPLETED,
                    lastGenerated = 3,
                    lastRequests = 3,
                    budgetDay = java.time.LocalDate.of(2026, 9, 24),
                    budgetUsed = 3,
                ),
            ),
        )
        `when`(summaryRows.countByStatus()).thenReturn(listOf(labelCount("READY", 3), labelCount("FAILED", 1)))
        val summaryRow = TeacherSummaryEntity(
            teacherIsu = TEACHER_ISU,
            inputHash = "b".repeat(64),
            inputCount = 4,
            updatedAt = NOW,
            attempts = 1,
            lastError = "SCHEMA scales",
        )
        `when`(summaryRows.findAdminPage(nullable(String::class.java), any(Pageable::class.java) ?: PAGE)).thenAnswer {
            PageImpl(listOf(summaryRow), it.getArgument(1), 1)
        }
        `when`(summaryRows.findById(TEACHER_ISU)).thenReturn(Optional.of(summaryRow))
        `when`(reviews.findActiveTeacherNames(anyString(), anyCollection())).thenReturn(
            listOf(object : TeacherNameRow {
                override val teacherIsu = TEACHER_ISU
                override val teacherName = "Синтетический преподаватель"
            }),
        )
        `when`(reviewStates.findById(ReviewProvider.REVIEWS_WORK_GD)).thenReturn(
            Optional.of(
                ExternalReviewSyncStateEntity(
                    provider = ReviewProvider.REVIEWS_WORK_GD,
                    lastCheckedAt = NOW,
                    lastOutcome = ReviewSyncOutcome.FAILED,
                    lastError = "HTTP 503 /teacher/100123",
                ),
            ),
        )
    }

    private fun moderationRoutes(): List<MockHttpServletRequestBuilder> = listOf(
        get("/api/admin/moderation/cases"),
        get("/api/admin/moderation/cases?status=RESOLVED&reason=REPORTS&page=0&size=5"),
        get("/api/admin/moderation/cases/${case.id}"),
        get("/api/admin/moderation/restrictions?isu=$AUTHOR_ISU&active=false"),
        get("/api/admin/moderation/restrictions"),
        get("/api/admin/moderation/restrictions?q=%D0%B0%D0%B2%D1%82&active=false"),
        post("/api/admin/moderation/restrictions/${restriction.id}/revoke"),
        post("/api/admin/moderation/cases/${case.id}/decisions").content("""{"action":"APPROVE"}"""),
        post("/api/admin/moderation/cases/${resolved.id}/decisions/${approval.id}/revert"),
    )

    private fun adminRoutes(): List<MockHttpServletRequestBuilder> = listOf(
        get("/api/admin/moderation/settings"),
        put("/api/admin/moderation/settings").content(POLICY),
        get("/api/admin/users?query=P32&page=0&size=10"),
        get("/api/admin/users?role=MODERATOR&restricted=true"),
        get("/api/admin/users/$AUTHOR_ISU"),
        put("/api/admin/users/$AUTHOR_ISU/roles/MODERATOR"),
        delete("/api/admin/users/$AUTHOR_ISU/roles/MODERATOR"),
        get("/api/admin/friends/graph"),
        get("/api/admin/dashboard"),
        get("/api/admin/system/sport"),
        get("/api/admin/system/sport/settings"),
        put("/api/admin/system/sport/settings").content("""{"autoSignLimit":12}"""),
        get("/api/admin/system/app-version"),
        put("/api/admin/system/app-version").content("""{"latest":"2.3","minimum":"2.1","note":"Новое"}"""),
        get("/api/admin/system/app-version?platform=IOS"),
        put("/api/admin/system/app-version?platform=IOS").content("""{"latest":"2.4","minimum":"2.3"}"""),
        get("/api/admin/system/client-versions"),
        get("/api/admin/system/clients"),
        get("/api/admin/audit?page=0&size=10"),
        get("/api/admin/audit?actorIsu=970100&action=ROLE_GRANTED&targetType=user&target=user:$AUTHOR_ISU&from=2026-09-01&to=2026-09-24"),
        get("/api/admin/reviews/sync"),
        post("/api/admin/reviews/sync"),
        get("/api/admin/reviews/verification"),
        get("/api/admin/system/credentials"),
        put("/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY").content(CREDENTIAL_REQUEST),
        get("/api/admin/reviews/summaries"),
        post("/api/admin/reviews/summaries/run"),
        get("/api/admin/reviews/summaries/teachers?status=FAILED&page=0&size=10"),
        put("/api/admin/reviews/summaries/$TEACHER_ISU/hidden").content("""{"hidden":true}"""),
        post("/api/admin/reviews/summaries/$TEACHER_ISU/regenerate"),
        get("/api/admin/stats/sport"),
        get("/api/admin/stats/sport?from=2026-09-01&to=2026-09-24"),
        get("/api/admin/stats/moderation"),
        get("/api/admin/stats/moderation?from=2026-09-18&to=2026-09-24"),
        get("/api/admin/stats/features"),
        get("/api/admin/stats/features?from=2026-09-18&to=2026-09-24"),
        get("/api/admin/stats/audience"),
        get("/api/admin/stats/audience?from=2026-09-18&to=2026-09-24"),
        get("/api/admin/stats/server"),
        get("/api/admin/stats/server?from=2026-09-18&to=2026-09-24"),
        get("/api/admin/system/sheet-rules"),
        get("/api/admin/connection-clients"),
        put("/api/admin/connection-clients/${TestClients.MCP.id}").content(MCP_CLIENT),
    )

    @Test
    fun `anonymous callers are denied every admin route before services`() {
        (moderationRoutes() + adminRoutes()).forEach {
            mvc.perform(it.contentType(MediaType.APPLICATION_JSON))
                .andExpect(status().isUnauthorized).andExpect(jsonPath("$.error.code").value("unauthorized"))
        }
        verifyNoInteractions(
            roles, users, userSearch, cases, decisions, reverts, reports, restrictions, moderationSettings, devices, friendships,
            links, sessions, autoSign, freeSign, sportLogs, sportStatistics, reviewStatistics, linkStatistics,
            moderationStatistics, socialStatistics, connectionStatistics, userStatistics, sheetRuleStatistics,
            sheetRuleStates, appSettings, audit, reviews, reviewStates, credentialRows, ownReviews, summaryRows,
            summaryStates, lastSeen, peopleDays, activeWeeks, counters, clientRegistry,
        )
        assertEquals(emptyList(), usage.periods)
    }

    @Test
    fun `a regular user is denied every admin route without data access`() {
        (moderationRoutes() + adminRoutes()).forEach {
            mvc.perform(it.contentType(MediaType.APPLICATION_JSON).with(user(student.id.toString())))
                .andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("permission_denied"))
        }
        verifyNoInteractions(
            users, userSearch, cases, decisions, reverts, reports, restrictions, moderationSettings, devices, friendships, links,
            sessions, autoSign, freeSign, sportLogs, sportStatistics, reviewStatistics, linkStatistics, moderationStatistics,
            socialStatistics, connectionStatistics, userStatistics, sheetRuleStatistics, sheetRuleStates, appSettings,
            audit, reviews, reviewStates, credentialRows, ownReviews, summaryRows, summaryStates, lastSeen, peopleDays,
            activeWeeks, counters, clientRegistry,
        )
        assertEquals(emptyList(), usage.periods)
    }

    @Test
    fun `a moderator works the moderation queue but no admin route`() {
        moderationRoutes().forEach {
            mvc.perform(it.contentType(MediaType.APPLICATION_JSON).with(user(moderator.id.toString())))
                .andExpect(status().isOk).andExpect(jsonPath("$.success").value(true))
        }
        adminRoutes().forEach {
            mvc.perform(it.contentType(MediaType.APPLICATION_JSON).with(user(moderator.id.toString())))
                .andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("permission_denied"))
        }
        verify(roles, never()).grant(any(UUID::class.java) ?: admin.id, anyString(), any(Instant::class.java) ?: NOW)
        verify(moderationSettings, never()).upsert(
            anyString(),
            anyString(),
            any(Instant::class.java) ?: NOW,
            any(UUID::class.java) ?: admin.id,
        )
        verifyNoInteractions(
            userSearch, devices, friendships, links, sessions, sportLogs, sportStatistics, reviewStatistics, linkStatistics,
            moderationStatistics, socialStatistics, connectionStatistics, userStatistics, sheetRuleStatistics,
            sheetRuleStates, appSettings, audit, reviews, reviewStates, credentialRows, ownReviews, summaryRows,
            summaryStates, lastSeen, peopleDays, activeWeeks, counters, clientRegistry,
        )
        assertEquals(emptyList(), usage.periods)
    }

    @Test
    fun `an admin reaches every route and the responses have exact camelCase keys`() {
        val queue = data(get("/api/admin/moderation/cases"))
        assertEquals(PAGE_KEYS, queue.keys())
        assertEquals(
            setOf(
                "id", "targetType", "status", "reason", "openedAt", "resolvedAt", "revision", "link", "review", "author", "reportCount",
                "outcome", "withdrawnByCaseId",
            ),
            queue["items"][0].keys(),
        )
        assertEquals(2, queue["items"][0]["reportCount"].asInt())
        assertEquals(setOf("id", "subjectId", "subjectName", "periodKey", "score", "hidden"), queue["items"][0]["link"].keys())
        assertEquals(REVISION_KEYS, queue["items"][0]["revision"].keys())
        assertEquals(USER_KEYS, queue["items"][0]["author"].keys())
        assertEquals(setOf("name", "course", "facultyShortName"), queue["items"][0]["author"]["groups"][0].keys())
        assertEquals(listOf(0, 20, 1), listOf(queue["page"].asInt(), queue["size"].asInt(), queue["total"].asInt()))

        val detail = data(get("/api/admin/moderation/cases/${case.id}"))
        assertEquals(setOf("id", "targetType", "status", "reason", "openedAt", "target", "decisions"), detail.keys())
        assertEquals(setOf("targetType", "revision", "link", "author", "reports", "submitterHistory"), detail["target"].keys())

        val restrictionPage = data(get("/api/admin/moderation/restrictions?isu=$AUTHOR_ISU&active=false"))
        assertEquals(
            setOf(
                "id", "user", "capability", "reason", "startsAt", "expiresAt", "revokedAt", "revokedByIsu", "revokedByName", "active",
                "caseId",
            ),
            restrictionPage["items"][0].keys(),
        )
        assertTrue(restrictionPage["items"][0]["active"].asBoolean())

        assertEquals(setOf("policies"), data(get("/api/admin/moderation/settings")).keys())
        assertEquals(setOf("policies"), data(put("/api/admin/moderation/settings").content(POLICY)).keys())

        val usersPage = data(get("/api/admin/users?query=P32"))
        assertEquals(PAGE_KEYS, usersPage.keys())
        assertEquals(
            setOf("isu", "name", "pictureUrl", "groups", "roles", "createdAt", "activeRestrictions"),
            usersPage["items"][0].keys(),
        )
        assertEquals("MODERATOR", usersPage["items"][0]["roles"][0].stringValue())
        assertEquals(2, usersPage["items"][0]["activeRestrictions"].asInt())

        val user = data(get("/api/admin/users/$AUTHOR_ISU"))
        assertEquals(
            setOf(
                "user", "roles", "groups", "createdAt", "devices", "friendsCount", "linksCount", "restrictions", "lastSeen",
                "agentAccess", "clients",
            ),
            user.keys(),
        )
        assertEquals(USER_KEYS, user["user"].keys())
        assertEquals(
            setOf("name", "lastLogin", "appVersion", "appBuild", "appPlatform", "appDistribution", "appVersionSeenAt", "platform"),
            user["devices"][0].keys(),
        )
        assertEquals("2026-09-24T09:00:00Z", user["lastSeen"].stringValue())

        assertEquals("MODERATOR", data(put("/api/admin/users/$AUTHOR_ISU/roles/MODERATOR"))[0].stringValue())
        assertTrue(data(delete("/api/admin/users/$AUTHOR_ISU/roles/MODERATOR")).isArray)

        val graph = data(get("/api/admin/friends/graph"))
        assertEquals(setOf("users", "friendships", "requests"), graph.keys())
        assertEquals(setOf("isu", "name", "pictureUrl", "group"), graph["users"][0].keys())
        assertEquals(setOf("name", "course", "facultyShortName"), graph["users"][0]["group"].keys())
        assertTrue(graph["users"][1]["group"].isNull)
        assertEquals(setOf("from", "to"), graph["friendships"][0].keys())
        assertEquals(listOf(student.isu, AUTHOR_ISU), graph["requests"].single().let { listOf(it["from"].asInt(), it["to"].asInt()) })

        val dashboard = data(get("/api/admin/dashboard"))
        assertEquals(setOf("totals", "days"), dashboard.keys())
        assertEquals(
            setOf(
                "users", "newUsers7d", "activeDevices7d", "activeDevices30d", "devicesByPlatform", "webSessions7d",
                "friendships", "links", "openCases", "activeAutoSignEntries", "activeFreeSignEntries",
            ),
            dashboard["totals"].keys(),
        )
        assertEquals(setOf("ANDROID", "IOS"), dashboard["totals"]["devicesByPlatform"].keys())
        assertEquals(setOf("PRIVATE", "PENDING", "PUBLISHED", "REJECTED", "HIDDEN"), dashboard["totals"]["links"].keys())
        assertEquals(30, dashboard["days"].size())
        assertEquals(setOf("date", "newUsers", "activeDevices", "createdLinks"), dashboard["days"][0].keys())
        assertEquals("2026-09-24", dashboard["days"][29]["date"].stringValue())

        val sport = data(get("/api/admin/system/sport"))
        assertEquals(
            setOf(
                "runs",
                "outcomes7d",
                "errors7d",
                "averageDurationMillis7d",
                "lastSuccessAt",
                "activeAutoSignEntries",
                "activeFreeSignEntries",
            ),
            sport.keys(),
        )
        assertEquals(
            setOf(
                "id", "timestamp", "outcome", "durationMillis", "receivedLessons", "newLessonsAdded", "updatedLessons",
                "skippedLessons", "errorCategory",
            ),
            sport["runs"][0].keys(),
        )
        assertEquals(setOf("SUCCESS", "PARTIAL", "FAILED"), sport["outcomes7d"].keys())
        assertEquals(SportUpdateErrorCategory.entries.map { it.name }.toSet(), sport["errors7d"].keys())
        assertEquals(1200, sport["averageDurationMillis7d"].asInt())

        val sportSettings = data(get("/api/admin/system/sport/settings"))
        assertEquals(setOf("autoSignLimit", "overridden", "updatedAt"), sportSettings.keys())
        assertEquals(10, sportSettings["autoSignLimit"].asInt())
        assertEquals(sportSettings.keys(), data(put("/api/admin/system/sport/settings").content("""{"autoSignLimit":12}""")).keys())
        val savedLimits = mockingDetails(appSettings).invocations.filter { it.method.name == "save" }
            .map { (it.arguments[0] as AppSettingEntity).let { row -> row.key to row.value } }
        assertEquals(listOf(SportAutoSignSettings.LIMIT_KEY to "12"), savedLimits)
        for ((body, code) in listOf(
            """{"autoSignLimit":101}""" to "invalid_request_data",
            """{"autoSignLimit":-1}""" to "invalid_request_data",
            "{}" to "invalid_request",
            """{"autoSignLimit":"many"}""" to "invalid_request",
        )) {
            val call = put("/api/admin/system/sport/settings").content(body).contentType(MediaType.APPLICATION_JSON)
            mvc.perform(call.with(user(admin.id.toString())))
                .andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value(code))
        }

        val version = data(get("/api/admin/system/app-version"))
        assertEquals(setOf("latest", "minimum", "note", "overridden", "updatedAt"), version.keys())
        assertTrue(data(put("/api/admin/system/app-version").content("""{"latest":"9.3","minimum":"2.1","note":"Новое"}""")).has("latest"))
        assertEquals(version.keys(), data(get("/api/admin/system/app-version?platform=IOS")).keys())
        val iosVersion = data(put("/api/admin/system/app-version?platform=IOS").content("""{"latest":"9.4","minimum":"2.3"}"""))
        assertEquals(version.keys(), iosVersion.keys())
        val savedKeys = mockingDetails(appSettings).invocations.filter { it.method.name == "saveAll" }
            .map { call -> (call.arguments[0] as Iterable<*>).map { (it as AppSettingEntity).key } }
        assertEquals(listOf(AppVersionSettings.ANDROID_KEYS.all, AppVersionSettings.IOS_KEYS.all), savedKeys)
        for (request in listOf(get("/api/admin/system/app-version?platform=WINDOWS"), put("/api/admin/system/app-version?platform=ios"))) {
            val call = request.contentType(MediaType.APPLICATION_JSON).content("""{"latest":"9.5","minimum":"2.3"}""")
            mvc.perform(call.with(user(admin.id.toString())))
                .andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value("invalid_request"))
        }

        val clientVersions = data(get("/api/admin/system/client-versions"))
        assertEquals(setOf("last7d", "last30d"), clientVersions.keys())
        assertEquals(setOf("activeDevices", "unknownDevices", "builds"), clientVersions["last7d"].keys())
        val month = clientVersions["last30d"]
        assertEquals(listOf(11L, 7L), listOf(month["activeDevices"].asLong(), month["unknownDevices"].asLong()))
        assertEquals(setOf("platform", "distribution", "version", "build", "devices"), clientVersions["last7d"]["builds"][0].keys())
        assertEquals("ANDROID", clientVersions["last7d"]["builds"][0]["platform"].stringValue())
        verify(devices).countActiveByClientBuild(NOW.minus(Duration.ofDays(7)))
        verify(devices).countActiveByClientBuild(NOW.minus(Duration.ofDays(30)))

        assertEquals(setOf("kinds", "history"), data(get("/api/admin/system/clients")).keys())

        val auditPage = data(get("/api/admin/audit"))
        assertEquals(PAGE_KEYS, auditPage.keys())
        assertEquals(
            setOf("id", "action", "target", "details", "createdAt", "actorIsu", "actorName", "targetName"),
            auditPage["items"][0].keys(),
        )
        assertEquals(admin.isu, auditPage["items"][0]["actorIsu"].asInt())
        assertEquals(author.name, auditPage["items"][0]["targetName"].stringValue())

        val reviewsSyncView = data(get("/api/admin/reviews/sync"))
        assertEquals(REVIEWS_SYNC_KEYS, reviewsSyncView.keys())
        assertEquals("FAILED", reviewsSyncView["lastOutcome"].stringValue())
        assertEquals("HTTP 503 /teacher/100123", reviewsSyncView["lastError"].stringValue())
        assertEquals(REVIEWS_SYNC_KEYS, data(post("/api/admin/reviews/sync")).keys())
        verify(reviewsSync).startManual(admin.id)

        val verification = data(get("/api/admin/reviews/verification"))
        assertEquals(setOf("pending", "verified", "unverified"), verification.keys())
        assertEquals(listOf(3L, 5L, 1L), listOf("pending", "verified", "unverified").map { verification[it].asLong() })

        val credentials = data(get("/api/admin/system/credentials"))
        assertEquals(ServiceCredential.entries.map { it.name }, credentials.values().map { it["key"].stringValue() })
        assertEquals(CREDENTIAL_KEYS, credentials[0].keys())
        val replaced = data(put("/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY").content(CREDENTIAL_REQUEST))
        assertEquals(CREDENTIAL_KEYS, replaced[0].keys())
        assertEquals("ADMIN", replaced[3]["updatedSource"].stringValue())
        assertEquals(admin.isu, replaced[3]["updatedByIsu"].asInt())

        val aiSummaries = data(get("/api/admin/reviews/summaries"))
        assertEquals(AI_SUMMARIES_KEYS, aiSummaries.keys())
        assertEquals("gemini-test-model", aiSummaries["model"].stringValue())
        assertEquals("OK", aiSummaries["keyStatus"].stringValue())
        assertEquals(listOf(3L, 0L, 1L, 0L), listOf("ready", "pending", "failed", "hidden").map { aiSummaries[it].asLong() })
        assertEquals("2026-09-24", aiSummaries["budgetDay"].stringValue())
        assertEquals(listOf(3, 400), listOf(aiSummaries["budgetUsed"].asInt(), aiSummaries["dailyBudget"].asInt()))
        assertEquals(AI_SUMMARIES_KEYS, data(post("/api/admin/reviews/summaries/run")).keys())
        verify(summaryService).startManual(admin.id)
        val summaryPage = data(get("/api/admin/reviews/summaries/teachers?status=FAILED"))
        assertEquals(PAGE_KEYS, summaryPage.keys())
        assertEquals(TEACHER_SUMMARY_KEYS, summaryPage["items"][0].keys())
        assertEquals("FAILED", summaryPage["items"][0]["status"].stringValue())
        assertEquals("Синтетический преподаватель", summaryPage["items"][0]["teacherName"].stringValue())
        verify(summaryRows).findAdminPage("FAILED", PageRequest.of(0, 20))
        assertEquals(
            TEACHER_SUMMARY_KEYS,
            data(put("/api/admin/reviews/summaries/$TEACHER_ISU/hidden").content("""{"hidden":true}""")).keys(),
        )
        verify(summaryRows).setHidden(TEACHER_ISU, NOW, admin.id, NOW)
        assertEquals(TEACHER_SUMMARY_KEYS, data(post("/api/admin/reviews/summaries/$TEACHER_ISU/regenerate")).keys())
        verify(summaryRows).request(TEACHER_ISU, NOW)
        verify(summaryService).requestTeacher(TEACHER_ISU)

        val sportStats = data(get("/api/admin/stats/sport"))
        assertEquals(
            setOf("from", "to", "days", "autoSign", "freeSign", "subscriptions", "sections", "slots"),
            sportStats.keys(),
        )
        assertEquals(listOf("2026-08-26", "2026-09-24"), listOf(sportStats["from"].stringValue(), sportStats["to"].stringValue()))
        assertEquals(30, sportStats["days"].size())
        assertEquals(setOf("date", "autoSign", "freeSign", "signUps"), sportStats["days"][0].keys())
        assertEquals(setOf("created", "satisfied"), sportStats["days"][0]["autoSign"].keys())
        assertEquals(setOf("created", "outcomes", "timed", "medianSeconds", "p90Seconds"), sportStats["autoSign"].keys())
        assertEquals(
            setOf("WAITING", "NOTIFIED", "SATISFIED", "EXPIRED", "GAVE_UP_NOTIFYING", "CANCELLED"),
            sportStats["freeSign"]["outcomes"].keys(),
        )
        assertEquals(setOf("active", "stopped", "created", "occurrences"), sportStats["subscriptions"].keys())
        assertEquals(setOf("USER", "EXPIRED"), sportStats["subscriptions"]["stopped"].keys())
        assertEquals(setOf("QUEUED", "LIMIT", "SKIPPED"), sportStats["subscriptions"]["occurrences"].keys())
        val week = data(get("/api/admin/stats/sport?from=2026-09-18&to=2026-09-24"))
        assertEquals(listOf("2026-09-18", "2026-09-24"), listOf(week["from"].stringValue(), week["to"].stringValue()))
        assertEquals(7, week["days"].size())

        val moderationStats = data(get("/api/admin/stats/moderation?from=2026-09-18&to=2026-09-24"))
        assertEquals(setOf("from", "to", "days", "ownReviews", "cases", "decisions", "reports"), moderationStats.keys())
        assertEquals(7, moderationStats["days"].size())
        assertEquals(
            setOf(
                "date", "newReviews", "reviewVotes", "externalReviewVotes", "linkVotes", "casesOpened", "casesResolved",
                "casesWithdrawn", "backlog", "reports",
            ),
            moderationStats["days"][0].keys(),
        )
        assertEquals(
            "2026-09-18" to 2L,
            moderationStats["days"][0]["date"].stringValue() to moderationStats["days"][0]["backlog"].longValue(),
        )

        usage.periods.clear()
        val featureStats = data(get("/api/admin/stats/features"))
        assertEquals(
            setOf("from", "to", "users", "usersWithFriends", "socialUsers", "features", "days", "privacy", "pairing"),
            featureStats.keys(),
        )
        assertEquals(listOf(StatsPeriod(LocalDate.parse("2026-08-26"), LocalDate.parse("2026-09-24"))), usage.periods)
        assertEquals(30, featureStats["days"].size())
        assertEquals(
            setOf("date", "friendRequests", "friendAccepts", "connectionsCreated", "connectionsRevoked"),
            featureStats["days"][0].keys(),
        )
        assertEquals(setOf("feature", "events", "users"), featureStats["features"][0].keys())
        assertEquals("SYNTHETIC" to 2L, featureStats["features"][0]["feature"].stringValue() to featureStats["socialUsers"].longValue())
        assertEquals(setOf("schedule", "sport", "friends"), featureStats["privacy"].keys())
        assertEquals(setOf("ALL", "FRIENDS", "NOBODY"), featureStats["privacy"]["friends"].keys())
        val pairing = featureStats["pairing"]
        assertEquals(listOf("agent", "mcp", "web", "app"), (0 until pairing.size()).map { pairing[it]["client"].stringValue() })
        assertEquals(setOf("client", "created", "opened", "approved", "claimed", "expired"), pairing[0].keys())

        val audience = data(get("/api/admin/stats/audience?from=2026-09-18&to=2026-09-24"))
        assertEquals(
            setOf(
                "from", "to", "usersBefore", "days", "activePeople", "peopleHistory", "retention", "retentionClassic",
                "faculties", "courses",
            ),
            audience.keys(),
        )
        assertEquals(7, audience["days"].size())
        assertEquals(setOf("date", "newUsers"), audience["days"][0].keys())
        assertEquals(setOf("active1d", "active7d", "active30d"), audience["activePeople"].keys())
        // The one Monday of the period, 2026-09-21: a cohort too young for any week.
        assertEquals(setOf("weekStart", "size", "retained"), audience["retention"][0].keys())
        assertEquals(setOf("weekStart", "size", "active"), audience["retentionClassic"][0].keys())
        assertEquals("2026-09-21" to 0, audience["retention"][0]["weekStart"].stringValue() to audience["retention"][0]["retained"].size())

        val server = data(get("/api/admin/stats/server?from=2026-09-18&to=2026-09-24"))
        assertEquals(setOf("from", "to", "collectedSince", "days", "routes", "myItmo", "push"), server.keys())
        assertTrue(server["collectedSince"].isNull)
        assertEquals(7, server["days"].size())
        assertEquals(
            setOf(
                "date", "requests", "errors5xx", "p50Millis", "p95Millis", "myItmoCalls", "myItmoFailures", "pushSent",
                "pushFailed", "pushTokenGone",
            ),
            server["days"][0].keys(),
        )
        assertTrue(server["days"][0]["p50Millis"].isNull)

        val sheetRules = data(get("/api/admin/system/sheet-rules"))
        assertEquals(
            setOf(
                "enabled", "running", "runningSince", "statuses", "attempts", "lastAnalyzedAt", "errors", "budgetDay",
                "budgetUsed", "dailyBudget",
            ),
            sheetRules.keys(),
        )
        assertEquals(setOf("PENDING", "RUNNING", "READY", "INSUFFICIENT", "FAILED"), sheetRules["statuses"].keys())
        assertEquals(listOf("true", "2026-09-24", "2"), listOf("running", "budgetDay", "budgetUsed").map { sheetRules[it].asString() })

        val clientKeys =
            setOf("id", "kind", "name", "homepage", "iconUrl", "deployment", "auth", "status", "maxPerUser", "grants", "returnUrl", "keys")
        val registryClients = data(get("/api/admin/connection-clients"))
        assertEquals(
            listOf("itmo-widgets-agent", "itmo-mcp", "web"),
            (0 until registryClients.size()).map {
                registryClients[it]["id"].stringValue()
            },
        )
        assertEquals(clientKeys, registryClients[1].keys())
        assertEquals(setOf("id", "required", "requestedByDefault", "purpose"), registryClients[1]["grants"][0].keys())
        assertEquals("self_hosted", registryClients[1]["deployment"].stringValue())
        val savedClient = data(put("/api/admin/connection-clients/itmo-mcp").content(MCP_CLIENT))
        assertEquals(clientKeys, savedClient.keys())
        assertEquals("ITMO MCP 2", savedClient["name"].stringValue())
        // PUT replaces the keys as a whole, so a body without them is refused rather than read as "no keys".
        mvc.perform(
            put("/api/admin/connection-clients/itmo-mcp").content(MCP_CLIENT.replace(""","keys":[]""", ""))
                .contentType(MediaType.APPLICATION_JSON).with(user(admin.id.toString())),
        ).andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value("invalid_request"))
        val audited = ArgumentCaptor.forClass(AdminAuditEntity::class.java)
        verify(audit, atLeastOnce()).save(audited.capture())
        assertTrue(audited.allValues.any { it.action == "CONNECTION_CLIENT_CHANGED" && it.target == "connection-client:itmo-mcp" })

        // Mutations run last: the approval resolves the shared case fixture.
        mvc.perform(post("/api/admin/moderation/restrictions/${restriction.id}/revoke").with(user(admin.id.toString())))
            .andExpect(status().isOk)
        assertEquals(
            "RESOLVED",
            data(post("/api/admin/moderation/cases/${case.id}/decisions").content("""{"action":"APPROVE"}"""))["status"].stringValue(),
        )
        val reverted = data(post("/api/admin/moderation/cases/${resolved.id}/decisions/${approval.id}/revert"))
        assertEquals("OPEN", reverted["status"].stringValue())
        assertEquals(
            setOf("id", "moderatorId", "action", "note", "restriction", "createdAt", "actor", "revertedAt", "revertibleUntil", "flowId"),
            reverted["decisions"][0].keys(),
        )
    }

    @Test
    fun `only the deciding moderator or an admin reverts a decision and sees it as revertible`() {
        val other = TestUsers.user(970400, createdAt = ModerationFixture.now)
        `when`(roles.existsByUserIdAndRole(other.id, UserRole.MODERATOR)).thenReturn(true)
        fun until(caller: User) = mvc.perform(get("/api/admin/moderation/cases/${resolved.id}").with(user(caller.id.toString())))
            .andExpect(status().isOk).andReturn().response.contentAsString
            .let { json.readTree(it)["data"]["decisions"][0]["revertibleUntil"] }

        assertEquals(NOW.plusSeconds(600).toString(), until(moderator).stringValue())
        assertEquals(NOW.plusSeconds(600).toString(), until(admin).stringValue())
        assertTrue(until(other).isNull)

        mvc.perform(post("/api/admin/moderation/cases/${resolved.id}/decisions/${approval.id}/revert").with(user(other.id.toString())))
            .andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("permission_denied"))
        verify(reverts, never()).save(any())
        assertEquals("RESOLVED", resolved.status.name)
    }

    @Test
    fun `the web connection cookie authenticates admin reads and mutations need the web header`() {
        mvc.perform(get("/api/admin/dashboard").cookie(COOKIE)).andExpect(status().isOk)
        val update = put("/api/admin/system/app-version").contentType(MediaType.APPLICATION_JSON)
            .content("""{"latest":"2.3","minimum":"2.1"}""").cookie(COOKIE)
        mvc.perform(update).andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("csrf"))
        verifyNoInteractions(appSettings)
        mvc.perform(update.header("X-Web-Request", "1")).andExpect(status().isOk).andExpect(jsonPath("$.data.latest").exists())

        val start = post("/api/admin/reviews/sync").cookie(COOKIE)
        mvc.perform(start).andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("csrf"))
        // The mocked service is an application listener, so only the start itself is checked.
        verify(reviewsSync, never()).startManual(any(UUID::class.java) ?: admin.id)
        mvc.perform(start.header("X-Web-Request", "1")).andExpect(status().isOk).andExpect(jsonPath("$.data.running").exists())
    }

    @Test
    fun `a web connection approved before the admin max age must be approved again on every admin route before services`() {
        CONNECTIONS[STALE_SESSION] = TestConnections.web(admin.id, Instant.EPOCH, freshForAdmin = false)
        clearInvocations(roles)
        (moderationRoutes() + adminRoutes()).forEach {
            mvc.perform(it.contentType(MediaType.APPLICATION_JSON).cookie(Cookie("iw_client", STALE_SESSION)).header("X-Web-Request", "1"))
                .andExpect(status().isUnauthorized).andExpect(jsonPath("$.error.code").value("reauth_required"))
        }
        verifyNoInteractions(
            roles, users, userSearch, cases, decisions, reverts, reports, restrictions, moderationSettings, devices, friendships,
            links, sessions, autoSign, freeSign, sportLogs, sportStatistics, reviewStatistics, linkStatistics,
            moderationStatistics, socialStatistics, connectionStatistics, userStatistics, sheetRuleStatistics,
            sheetRuleStates, appSettings, audit, reviews, reviewStates, credentialRows, ownReviews, summaryRows,
            summaryStates, lastSeen, peopleDays, activeWeeks, counters, clientRegistry,
        )
        assertEquals(emptyList(), usage.periods)
        // The same admin with a fresh approval reaches every route.
        (moderationRoutes() + adminRoutes()).forEach {
            mvc.perform(it.contentType(MediaType.APPLICATION_JSON).cookie(COOKIE).header("X-Web-Request", "1"))
                .andExpect(status().isOk).andExpect(jsonPath("$.success").value(true))
        }
    }

    @Test
    fun `credential responses never carry a value and a cookie replacement needs the web header`() {
        for (request in listOf(
            get("/api/admin/system/credentials"),
            put("/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY").content(CREDENTIAL_REQUEST),
        )) {
            val body = mvc.perform(request.contentType(MediaType.APPLICATION_JSON).with(user(admin.id.toString())))
                .andExpect(status().isOk).andReturn().response.contentAsString
            assertFalse(json.readTree(body)["data"].any { it.has("value") }, body)
            assertFalse(body.contains(STORED_VALUE), body)
            assertFalse(body.contains(REQUEST_VALUE), body)
        }

        val replace = put("/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY").contentType(MediaType.APPLICATION_JSON)
            .content(CREDENTIAL_REQUEST).cookie(COOKIE)
        clearInvocations(credentialRows, audit)
        mvc.perform(replace).andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("csrf"))
        verifyNoInteractions(credentialRows, audit)
        mvc.perform(replace.header("X-Web-Request", "1")).andExpect(status().isOk)
    }

    @Test
    fun `unknown and refresh-issued credential keys and unreadable bodies are rejected without echoing values`() {
        for ((request, code) in listOf(
            put("/api/admin/system/credentials/UNKNOWN_KEY").content(CREDENTIAL_REQUEST) to "invalid_request",
            put("/api/admin/system/credentials/MY_ITMO_ACCESS_TOKEN").content(CREDENTIAL_REQUEST) to "invalid_request_data",
            put("/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY").content("{\"value\":\"$REQUEST_VALUE") to "invalid_request",
        )) {
            val body = mvc.perform(request.contentType(MediaType.APPLICATION_JSON).with(user(admin.id.toString())))
                .andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value(code))
                .andReturn().response.contentAsString
            assertFalse(body.contains(REQUEST_VALUE), body)
        }
        verify(credentialRows, never()).lockAll(anyCollection())
        verifyNoInteractions(audit)
    }

    @Test
    fun `summary mutations of a web connection need the web header and a non boolean hidden is unreadable`() {
        for (request in listOf(
            post("/api/admin/reviews/summaries/run"),
            put("/api/admin/reviews/summaries/$TEACHER_ISU/hidden").content("""{"hidden":true}"""),
            post("/api/admin/reviews/summaries/$TEACHER_ISU/regenerate"),
        )) {
            mvc.perform(request.contentType(MediaType.APPLICATION_JSON).cookie(COOKIE))
                .andExpect(status().isForbidden).andExpect(jsonPath("$.error.code").value("csrf"))
        }
        verify(summaryService, never()).startManual(any(UUID::class.java) ?: admin.id)
        verify(summaryService, never()).requestTeacher(anyInt())
        verifyNoInteractions(summaryRows, audit)

        for (body in listOf("""{"hidden":"true"}""", """{"hidden":1}""", """{}""")) {
            mvc.perform(
                put("/api/admin/reviews/summaries/$TEACHER_ISU/hidden").with(user(admin.id.toString()))
                    .contentType(MediaType.APPLICATION_JSON).content(body),
            )
                .andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value("invalid_request"))
        }
        mvc.perform(get("/api/admin/reviews/summaries/teachers?status=UNKNOWN").with(user(admin.id.toString())))
            .andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value("invalid_request"))
        verifyNoInteractions(summaryRows, audit)

        mvc.perform(post("/api/admin/reviews/summaries/run").cookie(COOKIE).header("X-Web-Request", "1"))
            .andExpect(status().isOk).andExpect(jsonPath("$.data.running").exists())
    }

    @Test
    fun `a disabled or running reviews sync answers conflict`() {
        doThrow(BusinessRuleException("Reviews sync is already running")).`when`(reviewsSync).startManual(admin.id)
        mvc.perform(post("/api/admin/reviews/sync").with(user(admin.id.toString())))
            .andExpect(status().isConflict).andExpect(jsonPath("$.error.code").value("business_rule_violation"))
    }

    @Test
    fun `the admin role is not managed by the API and page bounds are validated`() {
        for (request in listOf(
            put("/api/admin/users/$AUTHOR_ISU/roles/ADMIN"),
            delete("/api/admin/users/$AUTHOR_ISU/roles/ADMIN"),
            get("/api/admin/users?size=101"),
            get("/api/admin/audit?page=-1"),
            get("/api/admin/audit?from=2026-09-24&to=2026-09-23"),
            get("/api/admin/moderation/cases?size=0"),
            get("/api/admin/moderation/restrictions?q=${"1".repeat(101)}"),
        )) {
            mvc.perform(request.with(user(admin.id.toString()))).andExpect(status().isBadRequest)
                .andExpect(jsonPath("$.error.code").value("invalid_request_data"))
        }
        for (request in listOf(
            get("/api/admin/moderation/cases?reason=0"),
            get("/api/admin/users?role=ADMINISTRATOR"),
            get("/api/admin/users?restricted=maybe"),
            get("/api/admin/audit?action=ROLE_DELETED"),
            get("/api/admin/audit?from=24.09.2026"),
            get("/api/admin/audit?actorIsu=abc"),
        )) {
            mvc.perform(request.with(user(admin.id.toString()))).andExpect(status().isBadRequest)
                .andExpect(jsonPath("$.error.code").value("invalid_request"))
        }
        verify(roles, never()).grant(any(UUID::class.java) ?: admin.id, anyString(), any(Instant::class.java) ?: NOW)
        verify(roles, never()).revoke(any(UUID::class.java) ?: admin.id, any(UserRole::class.java) ?: UserRole.ADMIN)
        verifyNoInteractions(audit)
    }

    @Test
    fun `a statistics period in the future, reversed, over 1100 days or unreadable is rejected before any query`() {
        val rejected = listOf(
            "to=2026-09-25" to "invalid_request_data",
            "from=2026-09-25" to "invalid_request_data",
            "from=2026-09-24&to=2026-09-23" to "invalid_request_data",
            "from=2023-09-20&to=2026-09-24" to "invalid_request_data",
            "from=2026-13-01" to "invalid_request",
            "to=yesterday" to "invalid_request",
        )
        for (route in listOf("sport", "moderation", "features", "audience", "server")) {
            for ((query, code) in rejected) {
                mvc.perform(get("/api/admin/stats/$route?$query").with(user(admin.id.toString())))
                    .andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value(code))
            }
        }
        verifyNoInteractions(
            sportStatistics,
            reviewStatistics,
            linkStatistics,
            moderationStatistics,
            socialStatistics,
            connectionStatistics,
            userStatistics,
            lastSeen,
            peopleDays,
            activeWeeks,
            counters,
        )
        assertEquals(emptyList(), usage.periods)
        mvc.perform(get("/api/admin/stats/sport?from=2023-09-21&to=2026-09-24").with(user(admin.id.toString())))
            .andExpect(status().isOk).andExpect(jsonPath("$.data.days.length()").value(1100))
    }

    private fun data(request: MockHttpServletRequestBuilder): JsonNode {
        val body = mvc.perform(request.contentType(MediaType.APPLICATION_JSON).with(user(admin.id.toString())))
            .andExpect(status().isOk).andReturn().response.contentAsString
        return json.readTree(body)["data"]
    }

    private fun JsonNode.keys(): Set<String> = propertyNames().toSet()

    private fun clientBuild(platform: String?, distribution: String?, version: String?, build: Int?, devices: Long) =
        object : ClientBuildCount {
            override val platform = platform
            override val distribution = distribution
            override val version = version
            override val build = build
            override val devices = devices
        }

    private fun labelCount(label: String, total: Long) = object : LabelCount {
        override val label = label
        override val total = total
    }

    private companion object {
        const val AUTHOR_ISU = 970001
        const val TEACHER_ISU = 970500
        val AI_SUMMARIES_KEYS = setOf(
            "enabled", "running", "runningSince", "model", "keyStatus", "lastStartedAt", "lastFinishedAt",
            "lastTrigger", "lastOutcome", "lastError", "lastGenerated", "lastFailed", "lastRequests", "ready", "pending", "failed",
            "hidden", "budgetDay", "budgetUsed", "dailyBudget",
        )
        val TEACHER_SUMMARY_KEYS = setOf(
            "teacherIsu", "teacherName", "status", "inputCount", "reviewCount", "summary", "hidden",
            "hiddenAt", "hiddenByName", "attempts", "lastAttemptAt", "lastError",
        )
        const val SESSION = TestConnections.WEB_TOKEN
        const val STALE_SESSION = "iwc_sssssssssssssssssssssssssssssssssssssssssss"
        val COOKIE = Cookie("iw_client", SESSION)
        val CONNECTIONS = mutableMapOf<String, ConnectionAuthentication>()
        val NOW: Instant = Instant.parse("2026-09-24T09:00:00Z")
        val PAGE: Pageable = PageRequest.of(0, 20)
        val WEEK = StatsPeriod(LocalDate.parse("2026-09-18"), LocalDate.parse("2026-09-24"))
        val PAGE_KEYS = setOf("items", "page", "size", "total")
        val USER_KEYS = setOf("isu", "name", "pictureUrl", "groups")
        val REVIEWS_SYNC_KEYS = setOf(
            "enabled", "running", "runningSince", "lastCheckedAt", "lastChangedAt", "lastSuccessAt",
            "lastOutcome", "lastError", "lastAdded", "lastUpdated", "lastRemoved", "upstreamTeachers", "upstreamReviews",
            "reviewsTotal", "reviewsActive", "reviewsRemoved", "teachersActive",
        )
        val REVISION_KEYS = setOf(
            "id", "linkId", "number", "category", "url", "title", "visibility", "flowId", "status",
            "submittedAt", "decidedAt", "note", "flowOptions",
        )
        const val STORED_VALUE = "synthetic-stored-credential"
        const val REQUEST_VALUE = "synthetic-request-cookie-value"
        const val CREDENTIAL_REQUEST = """{"value":"$REQUEST_VALUE"}"""
        val CREDENTIAL_KEYS = setOf(
            "key", "kind", "replaceable", "present", "status", "expiresAt", "expiresSoon", "lastUsedAt",
            "lastRenewedAt", "lastErrorAt", "lastError", "updatedAt", "updatedSource", "updatedByIsu", "updatedByName",
        )

        const val MCP_CLIENT = """{"id":"itmo-mcp","kind":"mcp","name":"ITMO MCP 2","homepage":null,"iconUrl":null,""" +
            """"deployment":"self_hosted","auth":"public","status":"active","maxPerUser":null,"grants":[""" +
            """{"id":"widgets:reviews:read","required":false,"requestedByDefault":true,"purpose":null},""" +
            """{"id":"itmo:sso","required":false,"requestedByDefault":false,"purpose":"Баллы БАРС"}],"returnUrl":null,"keys":[]}"""

        @Suppress("ktlint:standard:max-line-length")
        const val POLICY = """{"policies":{"SUBJECT_RESOURCE":{"premoderation":true,"reportThreshold":3,"voteThreshold":-3,"dailySubmissionLimit":5,"dailyReportLimit":10},"TEACHER_REVIEW":{"premoderation":true,"reportThreshold":3,"voteThreshold":-3,"dailySubmissionLimit":20,"dailyReportLimit":10}}}"""
    }
}
