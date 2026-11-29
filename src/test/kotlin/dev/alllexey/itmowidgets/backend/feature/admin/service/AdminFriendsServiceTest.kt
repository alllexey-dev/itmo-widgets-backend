package dev.alllexey.itmowidgets.backend.feature.admin.service

import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminGraphLink
import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminGraphUser
import dev.alllexey.itmowidgets.backend.feature.social.model.FriendshipEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRole
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRoleEntity
import dev.alllexey.itmowidgets.backend.feature.users.model.UserRoleId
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
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

@Import(AdminFriendsService::class, AdminAccess::class)
class AdminFriendsServiceTest @Autowired constructor(private val service: AdminFriendsService, private val em: TestEntityManager) :
    PostgreSqlRepositoryTest() {
    private lateinit var admin: User

    @BeforeEach
    fun fixture() {
        admin = em.persistUser(961100, "Администратор Синтетический", createdAt = NOW)
        em.persistAndFlush(UserRoleEntity(UserRoleId(admin.id, UserRole.ADMIN), NOW))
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
                AdminGraphUser(961100, "Администратор Синтетический", null),
                AdminGraphUser(961201, "Первый Синтетический", null),
                AdminGraphUser(961202, "", "https://example.org/avatars/961202.jpg"),
                AdminGraphUser(961203, "Третий Синтетический", null),
                AdminGraphUser(961204, "Одинокий Синтетический", null),
            ),
            graph.users.filter { it.isu in 961100..961204 },
        )
        val ours = { link: AdminGraphLink -> link.from in 961100..961204 }
        assertEquals(listOf(AdminGraphLink(961201, 961202), AdminGraphLink(961203, 961201)), graph.friendships.filter(ours))
        assertEquals(listOf(AdminGraphLink(961100, 961203), AdminGraphLink(961202, 961203)), graph.requests.filter(ours))
    }

    @Test
    fun `the graph takes the same queries whatever the number of users`() {
        em.clear()
        val alone = em.statements { service.graph(admin.id) }
        val people = (1..12).map { em.persistUser(961300 + it, "Синтетический $it", createdAt = NOW) }
        people.zipWithNext().forEachIndexed { index, (a, b) -> friendship(a, b, accepted = index % 3 != 0) }
        em.flush()
        em.clear()
        var edges = 0

        val many = em.statements { edges = service.graph(admin.id).run { friendships.size + requests.size } }

        assertEquals(true, edges >= 11)
        assertEquals(alone, many)
    }

    @Test
    fun `only an admin reads the graph`() {
        val moderator = em.persistUser(961401, "Модератор Синтетический", createdAt = NOW)
        em.persistAndFlush(UserRoleEntity(UserRoleId(moderator.id, UserRole.MODERATOR), NOW))
        val student = em.persistUser(961402, "Студент Синтетический", createdAt = NOW)

        assertFailsWith<PermissionDeniedException> { service.graph(moderator.id) }
        assertFailsWith<PermissionDeniedException> { service.graph(student.id) }
    }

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
