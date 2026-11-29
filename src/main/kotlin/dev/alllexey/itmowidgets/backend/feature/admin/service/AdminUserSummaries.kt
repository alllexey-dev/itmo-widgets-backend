package dev.alllexey.itmowidgets.backend.feature.admin.service

import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserGroupRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserSummaryRow
import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminUserSummary
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import dev.alllexey.itmowidgets.backend.feature.users.web.GroupData
import org.springframework.stereotype.Component
import java.util.UUID

/** Stored identities of many users in two queries, for admin lists. Callers check roles. */
@Component
class AdminUserSummaries(private val users: UserRepository) {
    fun of(ids: Collection<UUID>): Map<UUID, AdminUserSummary> {
        if (ids.isEmpty()) return emptyMap()
        val distinct = ids.toSet()
        return of(users.findSummaryRows(distinct))
    }

    fun of(rows: List<UserSummaryRow>): Map<UUID, AdminUserSummary> {
        if (rows.isEmpty()) return emptyMap()
        val groups = users.findGroupRows(rows.map { it.id }.toSet()).groupBy { it.userId }
        return rows.associate { row ->
            row.id to
                AdminUserSummary(row.isu, row.name ?: "", row.pictureUrl, groups[row.id].orEmpty().sorted())
        }
    }

    /**
     * The current group of every user who has one, in one query: the first of the user's [AdminUserSummary.groups],
     * the rule the audience statistics count faculties and courses by.
     */
    fun currentGroups(): Map<UUID, GroupData> = users.findAllGroupRows().groupBy { it.userId }.mapValues { it.value.sorted().first() }

    /** The same order as `UserPrivacyService.userDataFor`: the highest course is the best guess at the current one. */
    private fun List<UserGroupRow>.sorted(): List<GroupData> = sortedWith(
        compareByDescending<UserGroupRow> {
            it.course
        }.thenBy { it.name },
    )
        .map { GroupData(it.name, it.course, it.facultyShortName) }
}
