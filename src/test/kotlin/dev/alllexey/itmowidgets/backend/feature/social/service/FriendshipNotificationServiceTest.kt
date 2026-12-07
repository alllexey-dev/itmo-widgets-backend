package dev.alllexey.itmowidgets.backend.feature.social.service

import dev.alllexey.itmowidgets.backend.feature.connections.model.ConnectionScope
import dev.alllexey.itmowidgets.backend.feature.connections.service.ClientEventService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ClientReachability
import dev.alllexey.itmowidgets.backend.feature.push.service.DeviceService
import dev.alllexey.itmowidgets.backend.feature.push.service.PushAlert
import dev.alllexey.itmowidgets.backend.feature.push.web.FcmPayload
import dev.alllexey.itmowidgets.backend.feature.social.web.FriendshipEvent
import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.model.UserSettingsEntity
import dev.alllexey.itmowidgets.backend.feature.users.service.UserPrivacyService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserService
import dev.alllexey.itmowidgets.backend.feature.users.web.RelationshipState
import dev.alllexey.itmowidgets.backend.testing.TestClock
import org.junit.jupiter.api.Test
import org.junit.jupiter.params.ParameterizedTest
import org.junit.jupiter.params.provider.EnumSource
import org.mockito.Mockito.*
import java.time.OffsetDateTime
import kotlin.test.*

class FriendshipNotificationServiceTest {
    private val users = mock(UserService::class.java)
    private val friends = mock(FriendService::class.java)
    private val devices = mock(DeviceService::class.java)
    private val payloads = FriendshipNotificationPayloadService(users, UserPrivacyService(friends), friends)
    private val agents = mock(ClientReachability::class.java)
    private val agentEvents = mock(ClientEventService::class.java)
    private val service = FriendshipNotificationService(payloads, devices, agents, agentEvents)
    private val recipient = User(isu = 100001, name = "Recipient", pictureUrl = null, createdAt = TestClock.now())
    private val actor = User(isu = 100002, name = "Actor", pictureUrl = null, createdAt = TestClock.now())
    private val now = OffsetDateTime.parse("2026-09-15T10:00:00+03:00")

    @ParameterizedTest
    @EnumSource(FriendshipEvent::class)
    fun `identity uses recipient capabilities and event time`(event: FriendshipEvent) {
        val intent = fixture(event)
        actor.settings = UserSettingsEntity(actor)
        actor.settings.scheduleVisibility = SharingVisibility.ALL
        actor.settings.sportVisibility = SharingVisibility.NOBODY
        val payload = assertNotNull(payloads.currentPayload(intent))
        assertEquals(actor.isu, payload.user.isu)
        assertEquals(actor.name, payload.user.name)
        assertTrue(payload.user.capabilities.canViewSchedule)
        assertFalse(payload.user.capabilities.canViewSport)
        assertEquals(now, payload.occurredAt)
        assertEquals(event, payload.event)
        assertEquals("FRIENDSHIP_EVENT_PAYLOAD", payload.getType())
        service.deliver(intent)
        val text = if (event == FriendshipEvent.REQUEST_RECEIVED) "notification_friend_request" else "notification_friend_accepted"
        val alert =
            PushAlert("notification_channel_friends", text, listOf("Actor"), "friend-100002", "friends", PushAlert.InterruptionLevel.ACTIVE)
        verify(devices).sendDataMessageToUser(recipient.id, payload as FcmPayload, now.toInstant().plusSeconds(12 * 3600), alert)
    }

    @Test
    fun `a push never carries the birthday a friend shares`() {
        val intent = fixture(FriendshipEvent.REQUEST_ACCEPTED)
        actor.birthday = "03-12"
        actor.settings = UserSettingsEntity(actor)
        actor.settings.birthdayVisibility = SharingVisibility.FRIENDS
        `when`(friends.areFriends(recipient.isu, actor.isu)).thenReturn(true)
        assertEquals("03-12", UserPrivacyService(friends).userDataFor(recipient, actor).birthday)

        val payload = assertNotNull(payloads.currentPayload(intent))

        assertNull(payload.user.birthday)
        assertEquals(actor.isu, payload.user.isu)
    }

    @Test
    fun `an agent live for friends gets the same payload as an event next to the push`() {
        val intent = fixture(FriendshipEvent.REQUEST_ACCEPTED)
        actor.settings = UserSettingsEntity(actor)
        val payload = assertNotNull(payloads.currentPayload(intent))
        val expiresAt = now.toInstant().plusSeconds(12 * 3600)
        `when`(agents.isLive(recipient.id, ConnectionScope.FRIENDS_READ)).thenReturn(true)

        service.deliver(intent)

        val alert = PushAlert(
            "notification_channel_friends",
            "notification_friend_accepted",
            listOf("Actor"),
            "friend-100002",
            "friends",
            PushAlert.InterruptionLevel.ACTIVE,
        )
        verify(devices).sendDataMessageToUser(recipient.id, payload as FcmPayload, expiresAt, alert)
        verify(agentEvents).append(
            recipient.id,
            "FRIENDSHIP_EVENT_PAYLOAD",
            "friend:REQUEST_ACCEPTED:100002:${now.toEpochSecond()}",
            payload,
            expiresAt,
        )
    }

    @Test
    fun `without a live agent nothing is appended`() {
        val intent = fixture(FriendshipEvent.REQUEST_RECEIVED)
        actor.settings = UserSettingsEntity(actor)

        service.deliver(intent)

        verifyNoInteractions(agentEvents)
    }

    @Test
    fun `an actor without a name is named by ISU in the iOS alert`() {
        val intent = fixture(FriendshipEvent.REQUEST_RECEIVED)
        actor.name = " "
        actor.settings = UserSettingsEntity(actor)
        val payload = assertNotNull(payloads.currentPayload(intent))

        service.deliver(intent)

        val alert = PushAlert(
            "notification_channel_friends",
            "notification_friend_request",
            listOf("100002"),
            "friend-100002",
            "friends",
            PushAlert.InterruptionLevel.ACTIVE,
        )
        verify(devices).sendDataMessageToUser(recipient.id, payload as FcmPayload, now.toInstant().plusSeconds(12 * 3600), alert)
    }

    @Test
    fun `obsolete events are suppressed and delivery errors never escape`() {
        val intent = fixture(FriendshipEvent.REQUEST_RECEIVED)
        `when`(friends.relationship(recipient.isu, actor.isu)).thenReturn(RelationshipState.NONE)
        service.deliver(intent)
        verifyNoInteractions(devices)
        `when`(users.findUserById(recipient.id)).thenThrow(IllegalStateException("Synthetic failure"))
        service.deliver(intent)
        verifyNoInteractions(devices)
    }

    private fun fixture(event: FriendshipEvent): FriendshipNotificationIntent {
        `when`(users.findUserById(recipient.id)).thenReturn(recipient)
        `when`(users.findUserByIsu(actor.isu)).thenReturn(actor)
        `when`(
            friends.relationship(recipient.isu, actor.isu),
        ).thenReturn(if (event == FriendshipEvent.REQUEST_RECEIVED) RelationshipState.INCOMING else RelationshipState.FRIENDS)
        return FriendshipNotificationIntent(recipient.id, actor.isu, event, now)
    }
}
