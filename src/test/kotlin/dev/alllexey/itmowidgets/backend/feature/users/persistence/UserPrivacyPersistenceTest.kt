package dev.alllexey.itmowidgets.backend.feature.users.persistence

import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserSettingsEntity
import dev.alllexey.itmowidgets.backend.feature.users.service.GroupService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserGroupUpdater
import dev.alllexey.itmowidgets.backend.feature.users.service.UserRegistrationService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserService
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacySettings
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacyUpdate
import dev.alllexey.itmowidgets.backend.platform.PostgreSqlRepositoryTest
import dev.alllexey.itmowidgets.backend.platform.error.InvalidRequestDataException
import dev.alllexey.itmowidgets.backend.platform.security.ItmoJwtVerifier
import dev.alllexey.itmowidgets.backend.testing.TestClock
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.jpa.test.autoconfigure.TestEntityManager
import org.springframework.context.annotation.Import
import org.springframework.test.context.bean.override.mockito.MockitoBean
import java.util.UUID
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull

@Import(UserService::class, UserGroupUpdater::class, UserRegistrationService::class)
class UserPrivacyPersistenceTest @Autowired constructor(
    private val users: UserRepository,
    private val em: TestEntityManager,
    private val service: UserService,
) : PostgreSqlRepositoryTest() {
    @MockitoBean private lateinit var itmoJwtVerifier: ItmoJwtVerifier

    @MockitoBean private lateinit var groupService: GroupService

    @Test
    fun `privacy update persists audiences even when passed user is detached`() {
        val owner = User(isu = 100001, pictureUrl = null, name = "Synthetic user", createdAt = TestClock.now()).apply {
            settings = UserSettingsEntity(user = this)
        }
        em.persistAndFlush(owner)
        em.clear()
        val requested = UserPrivacyUpdate(SharingVisibility.ALL, SharingVisibility.FRIENDS, SharingVisibility.NOBODY)
        assertEquals(
            UserPrivacySettings(SharingVisibility.ALL, SharingVisibility.FRIENDS, SharingVisibility.NOBODY, null),
            service.updatePrivacySettings(owner, requested),
        )
        em.flush()
        em.clear()
        val persisted = em.find(User::class.java, owner.id)!!.settings
        assertEquals(SharingVisibility.ALL, persisted.scheduleVisibility)
        assertEquals(SharingVisibility.FRIENDS, persisted.sportVisibility)
        assertEquals(SharingVisibility.NOBODY, persisted.friendsVisibility)
        assertEquals(owner.id, persisted.userId)
    }

    @Test
    fun `the birthday audience starts unchosen, keeps its value when absent and never takes ALL`() {
        val owner = User(isu = 100005, pictureUrl = null, name = "Synthetic user", createdAt = TestClock.now()).apply {
            settings = UserSettingsEntity(user = this)
        }
        em.persistAndFlush(owner)
        em.clear()
        fun stored(): SharingVisibility? {
            em.flush()
            em.clear()
            return em.find(User::class.java, owner.id)!!.settings.birthdayVisibility
        }
        val three = UserPrivacyUpdate(SharingVisibility.ALL, SharingVisibility.FRIENDS, SharingVisibility.NOBODY)
        assertNull(service.privacySettings(em.find(User::class.java, owner.id)!!).birthdayVisibility)

        // An app that does not know the field sends three values: nothing is chosen for the owner.
        assertNull(service.updatePrivacySettings(owner, three).birthdayVisibility)
        assertNull(stored())

        val shared = three.copy(birthdayVisibility = SharingVisibility.FRIENDS)
        assertEquals(SharingVisibility.FRIENDS, service.updatePrivacySettings(owner, shared).birthdayVisibility)
        assertEquals(SharingVisibility.FRIENDS, stored())
        assertEquals(SharingVisibility.FRIENDS, service.updatePrivacySettings(owner, three).birthdayVisibility)
        assertEquals(SharingVisibility.FRIENDS, stored())

        assertFailsWith<InvalidRequestDataException> {
            service.updatePrivacySettings(
                owner,
                three.copy(scheduleVisibility = SharingVisibility.NOBODY, birthdayVisibility = SharingVisibility.ALL),
            )
        }
        em.clear()
        val kept = em.find(User::class.java, owner.id)!!.settings
        assertEquals(SharingVisibility.FRIENDS, kept.birthdayVisibility)
        assertEquals(SharingVisibility.ALL, kept.scheduleVisibility)

        val hidden = three.copy(birthdayVisibility = SharingVisibility.NOBODY)
        assertEquals(SharingVisibility.NOBODY, service.updatePrivacySettings(owner, hidden).birthdayVisibility)
        assertEquals(SharingVisibility.NOBODY, stored())
    }

    @Test
    fun `native new user settings default to friends`() {
        val id = UUID.randomUUID()
        assertEquals(1, users.insertIgnore(id, 100002))
        assertEquals(1, users.insertSettingsIgnore(id))
        val settings = em.find(UserSettingsEntity::class.java, id)!!
        assertEquals(SharingVisibility.FRIENDS, settings.scheduleVisibility)
        assertEquals(SharingVisibility.FRIENDS, settings.sportVisibility)
        assertEquals(SharingVisibility.ALL, settings.friendsVisibility)
        assertNull(settings.birthdayVisibility)
        assertEquals(id, settings.userId)
        assertEquals(0, users.insertSettingsIgnore(id))
    }

    @Test
    fun `explicit audiences and quota round trip without altering choices`() {
        val owner = User(isu = 100003, pictureUrl = null, name = "Synthetic user", createdAt = TestClock.now()).apply {
            settings = UserSettingsEntity(
                user = this,
                autoSignLimit = 7,
                sportVisibility = SharingVisibility.NOBODY,
                scheduleVisibility = SharingVisibility.ALL,
            )
        }
        em.persistAndFlush(owner)
        em.clear()
        val settings = em.find(UserSettingsEntity::class.java, owner.id)!!
        assertEquals(SharingVisibility.ALL, settings.scheduleVisibility)
        assertEquals(SharingVisibility.NOBODY, settings.sportVisibility)
        assertEquals(7, settings.autoSignLimit)
        assertEquals(owner.id, settings.userId)
    }

    @Test
    fun `JPA creates shared settings with friends defaults and removes them with their user`() {
        val owner = User(isu = 100004, pictureUrl = null, name = "Synthetic user", createdAt = TestClock.now()).apply {
            settings = UserSettingsEntity(user = this)
        }
        em.persistAndFlush(owner)
        em.clear()
        val persisted = em.find(User::class.java, owner.id)!!
        assertEquals(owner.id, persisted.settings.userId)
        assertEquals(owner.id, persisted.settings.user.id)
        assertEquals(SharingVisibility.FRIENDS, persisted.settings.scheduleVisibility)
        assertEquals(SharingVisibility.FRIENDS, persisted.settings.sportVisibility)

        em.remove(persisted)
        em.flush()
        em.clear()

        assertNull(em.find(User::class.java, owner.id))
        assertNull(em.find(UserSettingsEntity::class.java, owner.id))
    }
}
