package dev.alllexey.itmowidgets.backend.feature.connections.service

import dev.alllexey.itmowidgets.backend.feature.connections.model.ClientType
import dev.alllexey.itmowidgets.backend.feature.connections.persistence.ClientEventStore
import dev.alllexey.itmowidgets.backend.testing.TestClock
import org.junit.jupiter.api.Test
import org.mockito.Mockito.mock
import org.mockito.Mockito.verifyNoInteractions
import java.util.UUID
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Client kinds are switched per Backend, not per user: the stored agent beta grant is never read for access. */
class ClientAccessServiceTest {
    private val store = mock(ClientEventStore::class.java)
    private val user = UUID.randomUUID()

    private fun access(agentEnabled: Boolean = true, mcpEnabled: Boolean = true) =
        ClientAccessService(store, ConnectionsConfig(agentEnabled = agentEnabled, mcpEnabled = mcpEnabled), TestClock.CLOCK)

    @Test
    fun `agents are on for every user while the switch holds, without a grant`() {
        assertTrue(access().isEnabled(user, ClientType.AGENT))
        assertFalse(access(agentEnabled = false).isEnabled(user, ClientType.AGENT))
        verifyNoInteractions(store)
    }

    @Test
    fun `the other kinds keep their own switches`() {
        assertTrue(access(agentEnabled = false).isEnabled(user, ClientType.MCP))
        assertFalse(access(mcpEnabled = false).isEnabled(user, ClientType.MCP))
        assertTrue(access(agentEnabled = false, mcpEnabled = false).isEnabled(user, ClientType.WEB))
        assertTrue(access(agentEnabled = false, mcpEnabled = false).isEnabled(user, ClientType.APP))
    }
}
