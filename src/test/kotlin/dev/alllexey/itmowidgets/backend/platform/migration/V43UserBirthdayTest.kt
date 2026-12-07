package dev.alllexey.itmowidgets.backend.platform.migration

import org.junit.jupiter.api.Test
import java.sql.SQLException
import java.util.UUID
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

/** `V43__user_birthday.sql`; the version is looked up by name, so a renumbering at merge needs no edit here. */
class V43UserBirthdayTest : MigrationTestBase() {
    private val version = MigrationScripts.versionOf("user_birthday")

    @Test
    fun `adds an empty birthday and an unchosen audience without rewriting the tables or touching other audiences`() {
        val schema = newSchemaName()
        isolatedFlyway(schema, target = MigrationScripts.before(version)).migrate()
        val user = UUID.randomUUID()
        execute("INSERT INTO $schema.users(id, isu, name) VALUES ('$user', 964301, 'Synthetic user')")
        execute(
            "INSERT INTO $schema.user_settings(user_id, schedule_visibility, sport_visibility, friends_visibility) " +
                "VALUES ('$user', 'NOBODY', 'ALL', 'FRIENDS')",
        )
        val storage = { table: String -> count("SELECT pg_relation_filenode('$schema.$table')::bigint") }
        val before = listOf(storage("users"), storage("user_settings"))

        assertEquals(1, isolatedFlyway(schema, target = version).migrate().migrationsExecuted)

        // Nullable columns without defaults are a catalog change: the tables keep their files, nothing is rewritten.
        assertEquals(before, listOf(storage("users"), storage("user_settings")))
        assertEquals(1, count("SELECT count(*) FROM $schema.users WHERE id = '$user' AND name = 'Synthetic user' AND birthday IS NULL"))
        assertEquals(
            1,
            count(
                "SELECT count(*) FROM $schema.user_settings WHERE user_id = '$user' AND birthday_visibility IS NULL " +
                    "AND schedule_visibility = 'NOBODY' AND sport_visibility = 'ALL' AND friends_visibility = 'FRIENDS'",
            ),
        )
    }

    @Test
    fun `a birthday is a month and a day and its audience is friends or nobody`() {
        val schema = newSchemaName()
        isolatedFlyway(schema, target = version).migrate()
        val user = UUID.randomUUID()
        execute("INSERT INTO $schema.users(id, isu) VALUES ('$user', 964302)")
        execute("INSERT INTO $schema.user_settings(user_id) VALUES ('$user')")

        for (value in listOf("01-01", "02-29", "12-31")) {
            assertEquals(1, execute("UPDATE $schema.users SET birthday = '$value' WHERE id = '$user'"))
        }
        for (value in listOf("2004-02-29", "00-10", "13-01", "01-00", "01-32", "1-1", "0229", "")) {
            assertFailsWith<SQLException> { execute("UPDATE $schema.users SET birthday = '$value' WHERE id = '$user'") }
        }
        for (value in listOf("FRIENDS", "NOBODY")) {
            assertEquals(1, execute("UPDATE $schema.user_settings SET birthday_visibility = '$value' WHERE user_id = '$user'"))
        }
        for (value in listOf("ALL", "friends", "")) {
            assertFailsWith<SQLException> {
                execute("UPDATE $schema.user_settings SET birthday_visibility = '$value' WHERE user_id = '$user'")
            }
        }
        assertEquals(1, execute("UPDATE $schema.user_settings SET birthday_visibility = NULL WHERE user_id = '$user'"))
    }
}
