package dev.alllexey.itmowidgets.backend.platform.migration

import org.junit.jupiter.api.Test
import java.util.UUID
import kotlin.test.assertEquals

/** `V41__sport_attempts.sql`; the version is looked up by name, so a renumbering at merge needs no edit here. */
class V41SportAttemptsTest : MigrationTestBase() {
    private val version = MigrationScripts.versionOf("sport_attempts")

    @Test
    fun `attempts and their reports keep one row per attempt and install and refuse what no code writes`() {
        val schema = newSchemaName()
        isolatedFlyway(schema, target = MigrationScripts.before(version)).migrate()
        val owner = UUID.randomUUID()
        execute("INSERT INTO $schema.users(id, isu) VALUES ('$owner', 964101)")

        assertEquals(1, isolatedFlyway(schema, target = version).migrate().migrationsExecuted)

        val attempt = "INSERT INTO $schema.sport_attempts (queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at)"
        execute("$attempt VALUES ('FREE', 42, 1, '$owner', 9001, 'PUSH', now())")
        execute("$attempt VALUES ('AUTO', 42, 1, '$owner', 9001, 'AGENT', now())")
        val id = count("SELECT id FROM $schema.sport_attempts WHERE queue = 'FREE'")
        val report = "INSERT INTO $schema.sport_attempt_reports (attempt_id, install_id, platform, app_version, outcome, reason, " +
            "received_at, started_at, finished_at, reported_at)"
        val install = UUID.randomUUID()
        execute("$report VALUES ($id, '$install', 'IOS', '2.4.0', 'BOOKED', NULL, now(), now(), now(), now())")
        execute("$report VALUES ($id, NULL, NULL, NULL, 'SKIPPED', 'signed_out', now(), NULL, now(), now())")

        withConstraintSchema(version) { constraintSchema, statement, user, _ ->
            val insertAttempt = "INSERT INTO $constraintSchema.sport_attempts (queue, entry_id, attempt, user_id, lesson_id, " +
                "executor, reserved_at)"
            statement.executeUpdate("$insertAttempt VALUES ('FREE', 7, 1, '$user', 9001, 'PUSH', now())")
            val attemptId = statement.executeQuery("SELECT id FROM $constraintSchema.sport_attempts").use {
                it.next()
                it.getLong(1)
            }
            assertSqlState(statement, "23505", "$insertAttempt VALUES ('FREE', 7, 1, '$user', 9001, 'AGENT', now())")
            assertSqlState(statement, "23514", "$insertAttempt VALUES ('OTHER', 8, 1, '$user', 9001, 'PUSH', now())")
            assertSqlState(statement, "23514", "$insertAttempt VALUES ('FREE', 8, 1, '$user', 9001, 'PHONE', now())")
            assertSqlState(statement, "23514", "$insertAttempt VALUES ('FREE', 8, 0, '$user', 9001, 'PUSH', now())")
            assertSqlState(statement, "23503", "$insertAttempt VALUES ('FREE', 8, 1, '${UUID.randomUUID()}', 9001, 'PUSH', now())")

            val insertReport = "INSERT INTO $constraintSchema.sport_attempt_reports (attempt_id, install_id, platform, outcome, " +
                "reason, received_at, finished_at, reported_at)"
            statement.executeUpdate("$insertReport VALUES ($attemptId, NULL, 'ANDROID', 'FULL', NULL, now(), now(), now())")
            // NULLS NOT DISTINCT: apps that name no install share one report per attempt.
            assertSqlState(statement, "23505", "$insertReport VALUES ($attemptId, NULL, 'ANDROID', 'FAILED', NULL, now(), now(), now())")
            val other = UUID.randomUUID()
            assertSqlState(statement, "23514", "$insertReport VALUES ($attemptId, '$other', 'WEB', 'FULL', NULL, now(), now(), now())")
            assertSqlState(statement, "23514", "$insertReport VALUES ($attemptId, '$other', 'IOS', 'MAYBE', NULL, now(), now(), now())")
            assertSqlState(statement, "23514", "$insertReport VALUES ($attemptId, '$other', 'IOS', 'FAILED', 'Bad', now(), now(), now())")
            assertSqlState(statement, "23503", "$insertReport VALUES (-1, '$other', 'IOS', 'FAILED', NULL, now(), now(), now())")

            statement.executeUpdate("DELETE FROM $constraintSchema.sport_attempts")
            assertEquals(
                0,
                statement.executeQuery("SELECT count(*) FROM $constraintSchema.sport_attempt_reports").use {
                    it.next()
                    it.getInt(1)
                },
            )
        }
        assertEquals(2, count("SELECT count(*) FROM $schema.sport_attempt_reports WHERE attempt_id = $id"))
    }
}
