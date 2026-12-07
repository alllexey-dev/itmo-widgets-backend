package dev.alllexey.itmowidgets.backend.feature.users.service

import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserSettingsEntity
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacySettings
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacyUpdate
import dev.alllexey.itmowidgets.backend.platform.security.ItmoJwtVerifier
import dev.alllexey.itmowidgets.backend.testing.TestClock
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.Mockito.mock
import org.mockito.Mockito.`when`
import java.util.Optional
import kotlin.test.assertEquals

class UserPrivacySettingsTest {
    private val users = mock(UserRepository::class.java)
    private val service = UserService(
        users,
        mock(ItmoJwtVerifier::class.java),
        mock(UserRegistrationService::class.java),
        mock(UserGroupUpdater::class.java),
    )
    private val user = User(isu = 100001, pictureUrl = null, name = "Synthetic user", createdAt = TestClock.now()).apply {
        settings = UserSettingsEntity(user = this)
    }

    @BeforeEach
    fun managedUserLookup() {
        `when`(users.findById(user.id)).thenReturn(Optional.of(user))
    }

    @Test
    fun `new settings default both audiences to friends`() {
        assertEquals(
            UserPrivacySettings(SharingVisibility.FRIENDS, SharingVisibility.FRIENDS, SharingVisibility.ALL, null),
            service.privacySettings(user),
        )
    }

    @Test
    fun `enum update changes both independent settings`() {
        val requested = UserPrivacyUpdate(SharingVisibility.ALL, SharingVisibility.NOBODY, SharingVisibility.ALL)
        assertEquals(
            UserPrivacySettings(SharingVisibility.ALL, SharingVisibility.NOBODY, SharingVisibility.ALL, null),
            service.updatePrivacySettings(user, requested),
        )
        assertEquals(SharingVisibility.ALL, user.settings.scheduleVisibility)
        assertEquals(SharingVisibility.NOBODY, user.settings.sportVisibility)
    }

    @Test
    fun `schedule and sport choices can be reversed independently`() {
        service.updatePrivacySettings(user, UserPrivacyUpdate(SharingVisibility.ALL, SharingVisibility.NOBODY, SharingVisibility.ALL))
        service.updatePrivacySettings(user, UserPrivacyUpdate(SharingVisibility.NOBODY, SharingVisibility.FRIENDS, SharingVisibility.ALL))
        assertEquals(
            UserPrivacySettings(SharingVisibility.NOBODY, SharingVisibility.FRIENDS, SharingVisibility.ALL, null),
            service.privacySettings(user),
        )
    }

    @Test
    fun `updating privacy does not modify auto sign limit or settings identity`() {
        user.settings.autoSignLimit = 7
        service.updatePrivacySettings(user, UserPrivacyUpdate(SharingVisibility.ALL, SharingVisibility.ALL, SharingVisibility.ALL))
        assertEquals(7, user.settings.autoSignLimit)
        assertEquals(user.id, user.settings.userId)
    }
}
