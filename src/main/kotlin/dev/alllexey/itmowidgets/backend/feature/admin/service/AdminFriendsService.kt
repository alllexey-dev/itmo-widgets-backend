package dev.alllexey.itmowidgets.backend.feature.admin.service

import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminFriendsGraph
import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminGraphLink
import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminGraphUser
import dev.alllexey.itmowidgets.backend.feature.social.model.FriendshipEntity
import dev.alllexey.itmowidgets.backend.feature.social.persistence.FriendshipRepository
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Transactional
import java.util.UUID

/** Admin-only view of the whole friendship network. */
@Service
class AdminFriendsService(
    private val access: AdminAccess,
    private val users: UserRepository,
    private val summaries: AdminUserSummaries,
    private val friendships: FriendshipRepository,
) {
    /**
     * Three queries whatever the size: every user by ISU, every stored group for the current one of each user, then
     * every friendship row split by its status.
     */
    @Transactional(readOnly = true)
    fun graph(adminId: UUID): AdminFriendsGraph {
        access.requireAdmin(adminId)
        val rows = users.findGraphRows()
        val groups = summaries.currentGroups()
        val people = rows.map { AdminGraphUser(it.isu, it.name ?: "", it.pictureUrl, groups[it.id]) }
        val (accepted, pending) = friendships.findGraphRows().partition { it.status == FriendshipEntity.Status.ACCEPTED }
        return AdminFriendsGraph(
            users = people,
            friendships = accepted.map { AdminGraphLink(it.requesterIsu, it.addresseeIsu) },
            requests = pending.map { AdminGraphLink(it.requesterIsu, it.addresseeIsu) },
        )
    }
}
