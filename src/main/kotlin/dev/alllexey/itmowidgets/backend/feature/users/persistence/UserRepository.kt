package dev.alllexey.itmowidgets.backend.feature.users.persistence

import dev.alllexey.itmowidgets.backend.feature.admin.persistence.GraphUserRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserGroupRow
import dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserSummaryRow
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import org.springframework.data.jpa.repository.EntityGraph
import org.springframework.data.jpa.repository.JpaRepository
import org.springframework.data.jpa.repository.Modifying
import org.springframework.data.jpa.repository.Query
import org.springframework.transaction.annotation.Transactional
import java.time.Instant
import java.util.*

interface UserRepository : JpaRepository<User, UUID> {
    /** With the groups and their faculties: controllers read them from a detached user after the repository call (no open-in-view). */
    @EntityGraph(attributePaths = ["groups", "groups.faculty"])
    override fun findById(id: UUID): Optional<User>

    fun findByIsu(isu: Int): User?

    /** Lock only the owner row: eager optional settings must not enter FOR UPDATE joins. */
    @Query(value = "SELECT id FROM users WHERE id = :id FOR UPDATE", nativeQuery = true)
    fun lockById(id: UUID): UUID?

    @Query(value = "SELECT id FROM users WHERE isu = :isu FOR UPDATE", nativeQuery = true)
    fun lockByIsu(isu: Int): UUID?

    @Modifying
    @Transactional
    @Query(
        value = """
        INSERT INTO users (id, isu, created_at)
        VALUES (:id, :isu, CURRENT_TIMESTAMP)
        ON CONFLICT (isu) DO NOTHING
        """,
        nativeQuery = true,
    )
    fun insertIgnore(id: UUID, isu: Int): Int

    @Modifying
    @Transactional
    @Query(
        value = """
        INSERT INTO user_settings (user_id) VALUES (:id)
        ON CONFLICT (user_id) DO NOTHING
    """,
        nativeQuery = true,
    )
    fun insertSettingsIgnore(id: UUID): Int

    @Query("SELECT u.isu FROM User u WHERE u.id = :id")
    fun findIsuById(id: UUID): Int?

    @Query("SELECT u.id FROM User u WHERE u.isu = :isu")
    fun findIdByIsu(isu: Int): UUID?

    /** The ISU's user id when the user and its settings row both exist: the single read of a known caller. */
    @Query(
        value = "SELECT u.id FROM users u JOIN user_settings s ON s.user_id = u.id WHERE u.isu = :isu",
        nativeQuery = true,
    )
    fun findRegisteredIdByIsu(isu: Int): UUID?

    /** The user of [isu] once enrolled (V25); null for an unknown or not yet enrolled ISU. */
    @Query(
        value = "SELECT u.id FROM users u JOIN user_settings s ON s.user_id = u.id WHERE u.isu = :isu AND u.enrolled_at IS NOT NULL",
        nativeQuery = true,
    )
    fun findEnrolledIdByIsu(isu: Int): UUID?

    /** Enrolls once, at the database's time; a [consentVersion] replaces the stored one, null keeps it. */
    @Modifying
    @Transactional
    @Query(
        value = """
        UPDATE users SET enrolled_at = COALESCE(enrolled_at, now()),
            consent_version = COALESCE(CAST(:consentVersion AS integer), consent_version)
        WHERE id = :id
        """,
        nativeQuery = true,
    )
    fun enroll(id: UUID, consentVersion: Int?): Int

    /** With the settings, groups and faculties in the same query, so mapping a list to `UserData` reads nothing per user. */
    @EntityGraph(attributePaths = ["settings", "groups", "groups.faculty"])
    fun findAllByIsuIn(isu: Collection<Int>): List<User>

    @Query(
        "SELECT new dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserSummaryRow(u.id, u.isu, u.name, u.pictureUrl, u.createdAt) FROM User u WHERE u.id IN :ids",
    )
    fun findSummaryRows(ids: Collection<UUID>): List<UserSummaryRow>

    @Query(
        "SELECT new dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserSummaryRow(u.id, u.isu, u.name, u.pictureUrl, u.createdAt) FROM User u WHERE u.isu IN :isus",
    )
    fun findSummaryRowsByIsu(isus: Collection<Int>): List<UserSummaryRow>

    @Query(
        """
        SELECT new dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserGroupRow(u.id, g.name, g.course, f.shortName)
        FROM User u JOIN u.groups g JOIN g.faculty f
        WHERE u.id IN :ids
        """,
    )
    fun findGroupRows(ids: Collection<UUID>): List<UserGroupRow>

    /** Every stored group of every user: [findGroupRows] without the list of ids, for a read of all users. */
    @Query(
        """
        SELECT new dev.alllexey.itmowidgets.backend.feature.admin.persistence.UserGroupRow(u.id, g.name, g.course, f.shortName)
        FROM User u JOIN u.groups g JOIN g.faculty f
        """,
    )
    fun findAllGroupRows(): List<UserGroupRow>

    @Query(
        "SELECT new dev.alllexey.itmowidgets.backend.feature.admin.persistence.GraphUserRow(u.id, u.isu, u.name, u.pictureUrl) FROM User u ORDER BY u.isu",
    )
    fun findGraphRows(): List<GraphUserRow>
}
