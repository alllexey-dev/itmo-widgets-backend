package dev.alllexey.itmowidgets.backend.feature.admin.service

import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminGraphLink
import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminGraphUser
import dev.alllexey.itmowidgets.backend.feature.social.model.FriendshipEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.FacultyEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.GroupEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.QualificationEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRole
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRoleEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRoleId
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserStatisticsRepository
import dev.alllexey.itmowidgets.backend.feature.users.service.UserStatistics
import dev.alllexey.itmowidgets.backend.feature.users.web.GroupData
import dev.alllexey.itmowidgets.backend.platform.PostgreSqlRepositoryTest
import dev.alllexey.itmowidgets.backend.platform.error.PermissionDeniedException
import dev.alllexey.itmowidgets.backend.testing.persistUser
import dev.alllexey.itmowidgets.backend.testing.statements
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.jpa.test.autoconfigure.TestEntityManager
import org.springframework.context.annotation.Import
import java.time.Instant
import java.util.UUID
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull

@Import(AdminFriendsService::class, AdminAccess::class, AdminUserSummaries::class, UserStatistics::class, UserStatisticsRepository::class)
class AdminFriendsServiceTest @Autowired constructor(
    private val service: AdminFriendsService,
    private val summaries: AdminUserSummaries,
    private val statistics: UserStatistics,
    private val em: TestEntityManager,
) : PostgreSqlRepositoryTest() {
    private lateinit var admin: User
    private lateinit var qualification: QualificationEntity
    private lateinit var facultyOne: FacultyEntity
    private lateinit var facultyTwo: FacultyEntity

    @BeforeEach
    fun fixture() {
        admin = em.persistUser(961100, "Администратор Синтетический", createdAt = NOW)
        em.persistAndFlush(UserRoleEntity(UserRoleId(admin.id, UserRole.ADMIN), NOW))
        qualification = em.persist(QualificationEntity(961_100, "Synthetic"))
        facultyOne = em.persist(FacultyEntity(961_101, "Synthetic faculty one", "СФ1"))
        facultyTwo = em.persistAndFlush(FacultyEntity(961_102, "Synthetic faculty two", "СФ2"))
    }

    @Test
    fun `the graph lists every user by ISU and splits friendships from pending requests`() {
        val third = em.persistUser(961203, "Третий Синтетический", createdAt = NOW)
        val first = em.persistUser(961201, "Первый Синтетический", createdAt = NOW)
        val second = em.persistUser(961202, name = null, createdAt = NOW)
        second.pictureUrl = "https://example.org/avatars/961202.jpg"
        em.persistUser(961204, "Одинокий Синтетический", createdAt = NOW)
        friendship(third, first, accepted = true)
        friendship(first, second, accepted = true)
        friendship(second, third, accepted = false)
        friendship(admin, third, accepted = false)
        em.flush()
        em.clear()

        val graph = service.graph(admin.id)

        assertEquals(
            listOf(
                AdminGraphUser(961100, "Администратор Синтетический", null, null),
                AdminGraphUser(961201, "Первый Синтетический", null, null),
                AdminGraphUser(961202, "", "https://example.org/avatars/961202.jpg", null),
                AdminGraphUser(961203, "Третий Синтетический", null, null),
                AdminGraphUser(961204, "Одинокий Синтетический", null, null),
            ),
            graph.users.filter { it.isu in 961100..961204 },
        )
        val ours = { link: AdminGraphLink -> link.from in 961100..961204 }
        assertEquals(listOf(AdminGraphLink(961201, 961202), AdminGraphLink(961203, 961201)), graph.friendships.filter(ours))
        assertEquals(listOf(AdminGraphLink(961100, 961203), AdminGraphLink(961202, 961203)), graph.requests.filter(ours))
    }

    @Test
    fun `a graph user carries the current group the statistics count by and null without a group`() {
        val first = group("S9611", 1, facultyOne)
        val third = group("S9631", 3, facultyTwo)
        val thirdToo = group("S9632", 3, facultyOne)
        val single = em.persistUser(961501, "Один Синтетический", createdAt = NOW, groups = listOf(first))
        // A student who moved on: the highest course decides.
        val movedOn = em.persistUser(961502, "Старший Синтетический", createdAt = NOW, groups = listOf(first, third))
        // Two groups of one course: the group name decides.
        val tied = em.persistUser(961503, "Двойной Синтетический", createdAt = NOW, groups = listOf(thirdToo, third))
        em.persistUser(961504, "Безгруппный Синтетический", createdAt = NOW)
        em.flush()
        em.clear()

        val users = service.graph(admin.id).users.associateBy { it.isu }

        assertEquals(GroupData("S9611", 1, "СФ1"), users.getValue(961501).group)
        assertEquals(GroupData("S9631", 3, "СФ2"), users.getValue(961502).group)
        assertEquals(GroupData("S9631", 3, "СФ2"), users.getValue(961503).group)
        assertNull(users.getValue(961504).group)
        assertNull(users.getValue(961100).group)
        // The same group as the first of the user's groups in the admin lists, and as the audience statistics count by.
        for (user in listOf(single, movedOn, tied)) {
            val group = users.getValue(user.isu).group
            assertEquals(summaries.of(listOf(user.id)).getValue(user.id).groups.first(), group)
            val counted = statistics.groups(setOf(user.id))
            assertEquals(group?.facultyShortName, counted.faculties.single { it.selected == 1L }.shortName)
            assertEquals(group?.course, counted.courses.single { it.selected == 1L }.course)
        }
    }

    @Test
    fun `the graph takes the same queries whatever the number of users and groups`() {
        val groupIds = listOf(group("S9711", 1, facultyOne), group("S9721", 2, facultyTwo)).map { it.id }
        em.flush()
        em.clear()
        val alone = em.statements { service.graph(admin.id) }
        val groups = groupIds.map { em.find(GroupEntity::class.java, it)!! }
        val people = (1..12).map { em.persistUser(961300 + it, "Синтетический $it", createdAt = NOW, groups = groups.take(it % 3)) }
        people.zipWithNext().forEachIndexed { index, (a, b) -> friendship(a, b, accepted = index % 3 != 0) }
        em.flush()
        em.clear()
        var edges = 0
        var grouped = 0

        val many = em.statements {
            val graph = service.graph(admin.id)
            edges = graph.friendships.size + graph.requests.size
            grouped = graph.users.count { it.group != null }
        }

        assertEquals(true, edges >= 11)
        assertEquals(true, grouped >= 8)
        assertEquals(alone, many)
        // The admin role check, then the users, their groups and the friendship rows.
        assertEquals(4, many)
    }

    @Test
    fun `only an admin reads the graph`() {
        val moderator = em.persistUser(961401, "Модератор Синтетический", createdAt = NOW)
        em.persistAndFlush(UserRoleEntity(UserRoleId(moderator.id, UserRole.MODERATOR), NOW))
        val student = em.persistUser(961402, "Студент Синтетический", createdAt = NOW)

        assertFailsWith<PermissionDeniedException> { service.graph(moderator.id) }
        assertFailsWith<PermissionDeniedException> { service.graph(student.id) }
    }

    private fun group(name: String, course: Int, faculty: FacultyEntity): GroupEntity =
        em.persist(GroupEntity(UUID.nameUUIDFromBytes(name.toByteArray()), name, course, qualification, faculty))

    private fun friendship(requester: User, addressee: User, accepted: Boolean) {
        em.persist(
            FriendshipEntity(
                requester = requester,
                addressee = addressee,
                status = if (accepted) FriendshipEntity.Status.ACCEPTED else FriendshipEntity.Status.PENDING,
                createdAt = NOW.minusSeconds(100),
                respondedAt = if (accepted) NOW.minusSeconds(50) else null,
            ),
        )
    }

    private companion object {
        val NOW: Instant = Instant.parse("2026-09-24T09:00:00Z")
    }
}
