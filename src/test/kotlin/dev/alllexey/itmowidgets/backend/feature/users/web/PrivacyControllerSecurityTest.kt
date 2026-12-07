package dev.alllexey.itmowidgets.backend.feature.users.web

import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAccess
import dev.alllexey.itmowidgets.backend.feature.clients.service.ClientActivityService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.RestrictionService
import dev.alllexey.itmowidgets.backend.feature.schedule.persistence.LessonRepository
import dev.alllexey.itmowidgets.backend.feature.schedule.service.LessonContextService
import dev.alllexey.itmowidgets.backend.feature.schedule.service.LessonService
import dev.alllexey.itmowidgets.backend.feature.schedule.web.ScheduleController
import dev.alllexey.itmowidgets.backend.feature.social.service.FriendService
import dev.alllexey.itmowidgets.backend.feature.social.service.FriendshipNotificationService
import dev.alllexey.itmowidgets.backend.feature.social.web.FriendController
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.UserSportLessonRepository
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAutoSignService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportFreeSignService
import dev.alllexey.itmowidgets.backend.feature.sport.service.UserSportLessonService
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportController
import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserSettingsEntity
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import dev.alllexey.itmowidgets.backend.feature.users.service.AccountDeletionService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserPrivacyService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserProfileService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserService
import dev.alllexey.itmowidgets.backend.platform.error.GlobalExceptionHandler
import dev.alllexey.itmowidgets.backend.platform.security.JwtAuthFilter
import dev.alllexey.itmowidgets.backend.platform.security.SecurityConfig
import jakarta.servlet.FilterChain
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.params.ParameterizedTest
import org.junit.jupiter.params.provider.Arguments
import org.junit.jupiter.params.provider.EnumSource
import org.junit.jupiter.params.provider.MethodSource
import org.junit.jupiter.params.provider.ValueSource
import org.mockito.ArgumentMatchers.any
import org.mockito.Mockito.doAnswer
import org.mockito.Mockito.never
import org.mockito.Mockito.verify
import org.mockito.Mockito.verifyNoInteractions
import org.mockito.Mockito.`when`
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.test.context.TestConfiguration
import org.springframework.boot.webmvc.test.autoconfigure.WebMvcTest
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Import
import org.springframework.http.MediaType
import org.springframework.security.test.web.servlet.request.SecurityMockMvcRequestPostProcessors.user
import org.springframework.test.context.bean.override.mockito.MockitoBean
import org.springframework.test.web.servlet.MockMvc
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.status
import java.time.Clock
import java.time.Instant
import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneOffset
import java.util.stream.Stream

@WebMvcTest(UserController::class, ScheduleController::class, SportController::class, FriendController::class)
@Import(
    SecurityConfig::class,
    GlobalExceptionHandler::class,
    UserPrivacyService::class,
    UserSportLessonService::class,
    UserProfileService::class,
    PrivacyControllerSecurityTest.TimeConfig::class,
)
class PrivacyControllerSecurityTest @Autowired constructor(private val mvc: MockMvc) {
    @MockitoBean private lateinit var restrictions: RestrictionService

    @MockitoBean private lateinit var notifications: FriendshipNotificationService

    @MockitoBean(name = "friendshipNotificationExecutor")
    private lateinit var notificationExecutor:
        org.springframework.core.task.TaskExecutor

    @MockitoBean private lateinit var jwtAuthFilter: JwtAuthFilter

    @MockitoBean private lateinit var adminAccess: AdminAccess

    @MockitoBean private lateinit var accountDeletion: AccountDeletionService

    @MockitoBean private lateinit var clients: ClientActivityService

    @MockitoBean private lateinit var users: UserService

    @MockitoBean private lateinit var friends: FriendService

    @MockitoBean private lateinit var userRepo: UserRepository

    @MockitoBean private lateinit var lessons: LessonRepository

    @MockitoBean private lateinit var lessonService: LessonService

    @MockitoBean private lateinit var lessonContextService: LessonContextService

    @MockitoBean private lateinit var sportLessons: UserSportLessonRepository

    @MockitoBean private lateinit var freeSign: SportFreeSignService

    @MockitoBean private lateinit var autoSign: SportAutoSignService

    private val viewer = person(100001, SharingVisibility.NOBODY)

    @TestConfiguration(proxyBeanMethods = false)
    class TimeConfig {
        @Bean fun clock(): Clock = Clock.fixed(Instant.parse("2026-09-08T09:00:00Z"), ZoneOffset.UTC)
    }

    @BeforeEach
    fun authenticationFixture() {
        doAnswer { invocation ->
            invocation.getArgument<FilterChain>(2).doFilter(invocation.getArgument(0), invocation.getArgument(1))
            null
        }.`when`(jwtAuthFilter).doFilter(any(), any(), any())
        `when`(users.findUserById(viewer.id)).thenReturn(viewer)
    }

    @ParameterizedTest
    @MethodSource("accessCases")
    fun `schedule and confirmed sport enforce owner audience without reciprocity`(visibility: SharingVisibility, relation: Relation) {
        val owner = if (relation == Relation.SELF) {
            viewer.apply {
                settings.scheduleVisibility = visibility
                settings.sportVisibility = visibility
            }
        } else {
            person(200002, visibility)
        }
        `when`(users.findUserByIsu(owner.isu)).thenReturn(owner)
        `when`(friends.areFriends(viewer.isu, owner.isu)).thenReturn(relation == Relation.FRIEND)
        `when`(lessons.findAllByIsuAndDates(owner.isu, FROM, TO)).thenReturn(emptyList())
        `when`(sportLessons.findByUserIsuIn(listOf(owner.isu), NOW)).thenReturn(emptyList())
        val allowed = relation == Relation.SELF || visibility == SharingVisibility.ALL ||
            (visibility == SharingVisibility.FRIENDS && relation == Relation.FRIEND)
        val expected = if (allowed) 200 else 403
        mvc.perform(
            get("/api/schedule/lessons/user/${owner.isu}").param("from", FROM.toString())
                .param("to", TO.toString()).with(user(viewer.id.toString())),
        )
            .andExpect(status().`is`(expected))
        mvc.perform(get("/api/sport/users/${owner.isu}/bookings").with(user(viewer.id.toString())))
            .andExpect(status().`is`(expected))
        if (!allowed) {
            verify(lessons, never()).findAllByIsuAndDates(owner.isu, FROM, TO)
            verify(sportLessons, never()).findByUserIsuIn(listOf(owner.isu), NOW)
        }
        if (allowed) {
            verify(freeSign).getUserEntries(owner.id)
            verify(autoSign).getUserEntries(owner.id)
        } else {
            verifyNoInteractions(freeSign, autoSign)
        }
    }

    @Test
    fun `friends on a lesson are served by the context service with viewer scoped capabilities`() {
        val friend = person(300003, SharingVisibility.FRIENDS).apply { settings.sportVisibility = SharingVisibility.NOBODY }
        `when`(friends.areFriends(viewer.isu, friend.isu)).thenReturn(true)
        // Built before stubbing: userDataFor consults the friends mock itself.
        val profile = UserProfile(
            UserPrivacyService(friends).userDataFor(viewer, friend),
            RelationshipState.FRIENDS,
        )
        `when`(lessonContextService.friendsOnLesson(viewer, 50, FROM)).thenReturn(listOf(profile))
        mvc.perform(get("/api/schedule/lessons/50/friends").param("date", FROM.toString()).with(user(viewer.id.toString())))
            .andExpect(status().isOk)
            .andExpect(jsonPath("$.data.length()").value(1))
            .andExpect(jsonPath("$.data[0].user.isu").value(friend.isu))
            .andExpect(jsonPath("$.data[0].user.capabilities.canViewSchedule").value(true))
            .andExpect(jsonPath("$.data[0].user.capabilities.canViewSport").value(false))
            .andExpect(jsonPath("$.data[0].user.settings").doesNotExist())
            .andExpect(jsonPath("$.data[0].user.scheduleVisibility").doesNotExist())
            .andExpect(jsonPath("$.data[0].relationship").value("FRIENDS"))
    }

    @Test
    fun `friend request cards cannot expose target raw friends visibility`() {
        val stranger = person(200002, SharingVisibility.FRIENDS)
        `when`(friends.getIncomingRequests(viewer.isu)).thenReturn(listOf(stranger.isu))
        `when`(userRepo.findAllByIsuIn(listOf(stranger.isu))).thenReturn(listOf(stranger))
        `when`(friends.relation(viewer.isu, stranger.isu))
            .thenReturn(FriendService.Relation(RelationshipState.INCOMING, NOW.toInstant()))
        mvc.perform(get("/api/friends/requests/incoming").with(user(viewer.id.toString())))
            .andExpect(status().isOk)
            .andExpect(jsonPath("$.data[0].user.capabilities.canViewSchedule").value(false))
            .andExpect(jsonPath("$.data[0].user.capabilities.canViewSport").value(false))
            .andExpect(jsonPath("$.data[0].user.settings").doesNotExist())
            .andExpect(jsonPath("$.data[0].user.scheduleVisibility").doesNotExist())
            .andExpect(jsonPath("$.data[0].user.sportVisibility").doesNotExist())
            .andExpect(jsonPath("$.data[0].requestedAt").value("2026-09-08T09:00:00Z"))
            .andExpect(jsonPath("$.data[0].user.capabilities.sportVisibility").doesNotExist())
    }

    @ParameterizedTest
    @ValueSource(
        strings = [
            "/api/users/me/privacy", "/api/sport/users/200002/bookings",
            "/api/schedule/lessons/user/200002?from=2026-09-08&to=2026-09-09", "/api/schedule/lessons/50/friends?date=2026-09-08",
        ],
    )
    fun `all privacy protected reads require authentication`(path: String) {
        mvc.perform(get(path)).andExpect(status().isUnauthorized)
        verifyNoInteractions(users, userRepo, lessons, sportLessons)
    }

    @Test
    fun `privacy writes require authentication`() {
        mvc.perform(
            put("/api/users/me/privacy").contentType(MediaType.APPLICATION_JSON)
                .content("""{"scheduleVisibility":"ALL","sportVisibility":"ALL"}"""),
        )
            .andExpect(status().isUnauthorized)
        verifyNoInteractions(users)
    }

    @ParameterizedTest
    @ValueSource(
        strings = [
            "", "{}", "null", "{\"scheduleVisibility\":\"ALL\"}",
            "{\"sportVisibility\":\"ALL\",\"friendsVisibility\":\"ALL\"}",
            "{\"scheduleVisibility\":null,\"sportVisibility\":\"ALL\",\"friendsVisibility\":\"ALL\"}",
            "{\"scheduleVisibility\":\"UNKNOWN\",\"sportVisibility\":\"ALL\",\"friendsVisibility\":\"ALL\"}",
            "{\"scheduleVisibility\":\"all\",\"sportVisibility\":\"ALL\",\"friendsVisibility\":\"ALL\"}",
            "{\"scheduleVisibility\":0,\"sportVisibility\":\"NOBODY\"}",
            "{\"scheduleVisibility\":1,\"sportVisibility\":\"NOBODY\"}",
            "{\"scheduleVisibility\":0.0,\"sportVisibility\":\"NOBODY\"}",
            "{\"scheduleVisibility\":true,\"sportVisibility\":\"NOBODY\"}",
            "{\"scheduleVisibility\":[],\"sportVisibility\":\"NOBODY\"}",
            "{\"scheduleVisibility\":{},\"sportVisibility\":\"NOBODY\"}",
            "{\"scheduleVisibility\":\"NOBODY\",\"sportVisibility\":0}",
        ],
    )
    fun `missing null and unknown values fail closed without changing settings`(body: String) {
        mvc.perform(
            put("/api/users/me/privacy").with(user(viewer.id.toString()))
                .contentType(MediaType.APPLICATION_JSON).content(body),
        )
            .andExpect(status().isBadRequest)
        verifyNoInteractions(users)
    }

    @ParameterizedTest
    @MethodSource("privacyPairs")
    fun `own privacy round trip has two independent enums`(schedule: SharingVisibility, sport: SharingVisibility) {
        val privacy = UserPrivacySettings(schedule, sport, SharingVisibility.ALL, null)
        val update = UserPrivacyUpdate(schedule, sport, SharingVisibility.ALL)
        `when`(users.updatePrivacySettings(viewer, update)).thenReturn(privacy)
        `when`(users.privacySettings(viewer)).thenReturn(privacy)
        mvc.perform(
            put("/api/users/me/privacy").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON)
                .content("""{"scheduleVisibility":"$schedule","sportVisibility":"$sport","friendsVisibility":"ALL"}"""),
        )
            .andExpect(status().isOk)
            .andExpect(jsonPath("$.data.scheduleVisibility").value(schedule.name))
            .andExpect(jsonPath("$.data.sportVisibility").value(sport.name))
        mvc.perform(get("/api/users/me/privacy").with(user(viewer.id.toString())))
            .andExpect(status().isOk)
            .andExpect(jsonPath("$.data.scheduleVisibility").value(schedule.name))
            .andExpect(jsonPath("$.data.sportVisibility").value(sport.name))
        verify(users).updatePrivacySettings(viewer, update)
    }

    @Test
    fun `own user data reports self capabilities not nobody privacy preferences`() {
        mvc.perform(get("/api/users/me/data").with(user(viewer.id.toString())))
            .andExpect(status().isOk)
            .andExpect(jsonPath("$.data.capabilities.canViewSchedule").value(true))
            .andExpect(jsonPath("$.data.capabilities.canViewSport").value(true))
            .andExpect(jsonPath("$.data.settings").doesNotExist())
            .andExpect(jsonPath("$.data.scheduleVisibility").doesNotExist())
            .andExpect(jsonPath("$.data.sportVisibility").doesNotExist())
            .andExpect(jsonPath("$.data.capabilities.scheduleVisibility").doesNotExist())
    }

    @Test
    fun `removed legacy settings endpoint is not available`() {
        mvc.perform(get("/api/users/me/settings").with(user(viewer.id.toString())))
            .andExpect(status().isNotFound)
        mvc.perform(
            put("/api/users/me/settings").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON)
                .content("""{"scheduleSharing":true,"sportSharing":false}"""),
        )
            .andExpect(status().isNotFound)
        verifyNoInteractions(users)
    }

    @Test
    fun `boolean legacy payload is not accepted by the audience endpoint`() {
        mvc.perform(
            put("/api/users/me/privacy").with(user(viewer.id.toString()))
                .contentType(MediaType.APPLICATION_JSON)
                .content("""{"scheduleSharing":true,"sportSharing":true}"""),
        )
            .andExpect(status().isBadRequest)
        verifyNoInteractions(users)
    }

    @ParameterizedTest
    @EnumSource(SharingVisibility::class)
    fun `friends privacy round trips independently`(audience: SharingVisibility) {
        val privacy = UserPrivacySettings(SharingVisibility.NOBODY, SharingVisibility.FRIENDS, audience, null)
        `when`(users.updatePrivacySettings(viewer, UserPrivacyUpdate(SharingVisibility.NOBODY, SharingVisibility.FRIENDS, audience)))
            .thenReturn(privacy)
        `when`(users.privacySettings(viewer)).thenReturn(privacy)
        mvc.perform(
            put("/api/users/me/privacy").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON)
                .content("""{"scheduleVisibility":"NOBODY","sportVisibility":"FRIENDS","friendsVisibility":"$audience"}"""),
        )
            .andExpect(status().isOk).andExpect(jsonPath("$.data.friendsVisibility").value(audience.name))
        mvc.perform(get("/api/users/me/privacy").with(user(viewer.id.toString())))
            .andExpect(jsonPath("$.data.friendsVisibility").value(audience.name))
    }

    @Test
    fun `absent null and invalid friends privacy never reset a saved choice`() {
        for (field in listOf("", ",\"friendsVisibility\":null", ",\"friendsVisibility\":\"UNKNOWN\"", ",\"friendsVisibility\":true")) {
            mvc.perform(
                put("/api/users/me/privacy").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON)
                    .content("""{"scheduleVisibility":"ALL","sportVisibility":"ALL"$field}"""),
            )
                .andExpect(status().isBadRequest)
        }
        verifyNoInteractions(users)
    }

    @ParameterizedTest
    @MethodSource("birthdayCases")
    fun `a birthday reaches only its owner and friends the owner chose to share it with`(audience: SharingVisibility?, relation: Relation) {
        val owner = (if (relation == Relation.SELF) viewer else person(200002, SharingVisibility.ALL)).apply {
            birthday = "02-29"
            settings.birthdayVisibility = audience
        }
        `when`(users.findUserByIsu(owner.isu)).thenReturn(owner)
        `when`(friends.areFriends(viewer.isu, owner.isu)).thenReturn(relation == Relation.FRIEND)
        `when`(friends.relation(viewer.isu, owner.isu)).thenReturn(FriendService.Relation(RelationshipState.NONE, null))
        // ALL is never stored (the service and the column refuse it); even so it opens nothing.
        val visible = relation == Relation.SELF || (audience == SharingVisibility.FRIENDS && relation == Relation.FRIEND)
        mvc.perform(get("/api/users/${owner.isu}").with(user(viewer.id.toString())))
            .andExpect(status().isOk)
            .andExpect(jsonPath("$.data.user.birthday").value(if (visible) "02-29" else null))
            .andExpect(jsonPath("$.data.user.birthdayVisibility").doesNotExist())
            .andExpect(jsonPath("$.data.user.capabilities.birthdayVisibility").doesNotExist())
    }

    @Test
    fun `own user data carries the birthday whatever the audience and null before the id token`() {
        mvc.perform(get("/api/users/me/data").with(user(viewer.id.toString())))
            .andExpect(status().isOk).andExpect(jsonPath("$.data.birthday").value(null as Any?))
        viewer.birthday = "12-07"
        viewer.settings.birthdayVisibility = SharingVisibility.NOBODY
        mvc.perform(get("/api/users/me/data").with(user(viewer.id.toString())))
            .andExpect(status().isOk).andExpect(jsonPath("$.data.birthday").value("12-07"))
    }

    @Test
    fun `the birthday audience is optional on the wire and null until chosen`() {
        val three = UserPrivacyUpdate(SharingVisibility.NOBODY, SharingVisibility.FRIENDS, SharingVisibility.ALL)
        val unchosen = UserPrivacySettings(SharingVisibility.NOBODY, SharingVisibility.FRIENDS, SharingVisibility.ALL, null)
        `when`(users.updatePrivacySettings(viewer, three)).thenReturn(unchosen)
        `when`(users.privacySettings(viewer)).thenReturn(unchosen)
        for (field in listOf("", ",\"birthdayVisibility\":null")) {
            mvc.perform(
                put("/api/users/me/privacy").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON)
                    .content("""{"scheduleVisibility":"NOBODY","sportVisibility":"FRIENDS","friendsVisibility":"ALL"$field}"""),
            )
                .andExpect(status().isOk)
                .andExpect(jsonPath("$.data.birthdayVisibility").value(null as Any?))
                .andExpect(jsonPath("$.data", org.hamcrest.Matchers.hasKey("birthdayVisibility")))
        }
        mvc.perform(get("/api/users/me/privacy").with(user(viewer.id.toString())))
            .andExpect(jsonPath("$.data", org.hamcrest.Matchers.hasKey("birthdayVisibility")))

        val chosen = three.copy(birthdayVisibility = SharingVisibility.FRIENDS)
        `when`(users.updatePrivacySettings(viewer, chosen)).thenReturn(unchosen.copy(birthdayVisibility = SharingVisibility.FRIENDS))
        mvc.perform(
            put("/api/users/me/privacy").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON).content(
                """{"scheduleVisibility":"NOBODY","sportVisibility":"FRIENDS","friendsVisibility":"ALL","birthdayVisibility":"FRIENDS"}""",
            ),
        )
            .andExpect(status().isOk).andExpect(jsonPath("$.data.birthdayVisibility").value("FRIENDS"))
        verify(users).updatePrivacySettings(viewer, chosen)
    }

    @ParameterizedTest
    @ValueSource(strings = ["\"UNKNOWN\"", "\"friends\"", "true", "0", "[]"])
    fun `an invalid birthday audience fails closed without changing settings`(value: String) {
        mvc.perform(
            put("/api/users/me/privacy").with(user(viewer.id.toString())).contentType(MediaType.APPLICATION_JSON).content(
                """{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":"ALL","birthdayVisibility":$value}""",
            ),
        )
            .andExpect(status().isBadRequest)
        verifyNoInteractions(users)
    }

    enum class Relation { SELF, FRIEND, STRANGER }

    companion object {
        private val FROM = LocalDate.of(2026, 9, 8)
        private val TO = FROM.plusDays(1)
        private val NOW = OffsetDateTime.parse("2026-09-08T09:00:00Z")
        private fun person(isu: Int, visibility: SharingVisibility) = User(
            isu = isu,
            name = "Synthetic user",
            pictureUrl = null,
            createdAt = NOW.toInstant(),
        ).apply {
            settings = UserSettingsEntity(user = this, scheduleVisibility = visibility, sportVisibility = visibility)
        }

        @JvmStatic fun accessCases(): Stream<Arguments> = SharingVisibility.entries.flatMap { visibility ->
            Relation.entries.map { relation -> Arguments.of(visibility, relation) }
        }.stream()

        @JvmStatic fun birthdayCases(): Stream<Arguments> = (SharingVisibility.entries + null).flatMap { audience ->
            Relation.entries.map { relation -> Arguments.of(audience, relation) }
        }.stream()

        @JvmStatic fun privacyPairs(): Stream<Arguments> = SharingVisibility.entries.flatMap { schedule ->
            SharingVisibility.entries.map { sport -> Arguments.of(schedule, sport) }
        }.stream()
    }
}
