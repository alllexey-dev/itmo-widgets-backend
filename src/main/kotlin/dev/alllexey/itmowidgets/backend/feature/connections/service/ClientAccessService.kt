package dev.alllexey.itmowidgets.backend.feature.connections.service

import dev.alllexey.itmowidgets.backend.feature.connections.model.ClientType
import dev.alllexey.itmowidgets.backend.feature.connections.persistence.ClientEventStore
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.util.UUID

/**
 * Whether a client type is on for a user: agents and MCP for everyone while `agent-enabled` and `mcp-enabled` hold; the
 * web and registered apps always (a suspended app cannot pair at all). The per-user agent grant of the closed beta is
 * still stored and reported to the admin but decides nothing; it goes in a later release (connections.md).
 */
@Service
class ClientAccessService(private val store: ClientEventStore, private val config: ConnectionsConfig, private val clock: Clock) {
    @Transactional(readOnly = true)
    fun isEnabled(userId: UUID, client: ClientType): Boolean = when (client) {
        ClientType.AGENT -> config.agentEnabled
        ClientType.MCP -> config.mcpEnabled
        ClientType.WEB, ClientType.APP -> true
    }

    @Transactional(readOnly = true)
    fun isAgentGranted(userId: UUID): Boolean = store.hasAccess(userId)

    /** The inert beta grant: idempotent, returns true when it changed. Connections are kept either way. */
    @Transactional
    fun setAgentGranted(userId: UUID, granted: Boolean): Boolean =
        if (granted) store.grantAccess(userId, clock.instant()) else store.revokeAccess(userId)
}
