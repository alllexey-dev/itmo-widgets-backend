package dev.alllexey.itmowidgets.backend.platform.migration

import org.junit.jupiter.api.Test
import java.util.UUID
import kotlin.test.assertEquals

/** `V42__sport_attempt_priority.sql`; the version is looked up by name, so a renumbering at merge needs no edit here. */
class V42SportAttemptPriorityTest : MigrationTestBase() {
    private val version = MigrationScripts.versionOf("sport_attempt_priority")

    @Test
    fun `existing reports keep null priorities and only the three values are accepted`() {
        val schema = newSchemaName()
        isolatedFlyway(schema, target = MigrationScripts.before(version)).migrate()
        val owner = UUID.randomUUID()
        execute("INSERT INTO $schema.users(id, isu) VALUES ('$owner', 964201)")
        execute(
            "INSERT INTO $schema.sport_attempts (queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at) " +
                "VALUES ('FREE', 42, 1, '$owner', 9001, 'PUSH', now())",
        )
        val attempt = count("SELECT id FROM $schema.sport_attempts")
        execute(
            "INSERT INTO $schema.sport_attempt_reports (attempt_id, outcome, received_at, finished_at, reported_at) " +
                "VALUES ($attempt, 'BOOKED', now(), now(), now())",
        )

        assertEquals(1, isolatedFlyway(schema, target = version).migrate().migrationsExecuted)

        assertEquals(1, count("SELECT count(*) FROM $schema.sport_attempt_reports WHERE priority IS NULL AND original_priority IS NULL"))
        withConstraintSchema(version) { constraintSchema, statement, user, _ ->
            statement.executeUpdate(
                "INSERT INTO $constraintSchema.sport_attempts (queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at) " +
                    "VALUES ('AUTO', 7, 1, '$user', 1, 'PUSH', now())",
            )
            val id = statement.executeQuery("SELECT id FROM $constraintSchema.sport_attempts").use {
                it.next()
                it.getLong(1)
            }
            val insert = "INSERT INTO $constraintSchema.sport_attempt_reports (attempt_id, install_id, outcome, received_at, " +
                "finished_at, reported_at, priority, original_priority) VALUES ($id, gen_random_uuid(), 'FULL', now(), now(), now(), "
            for ((priority, original) in listOf(
                "'HIGH'" to "'HIGH'",
                "'NORMAL'" to "'HIGH'",
                "'UNKNOWN'" to "'UNKNOWN'",
                "NULL" to "NULL",
            )) {
                statement.executeUpdate("$insert$priority, $original)")
            }
            assertSqlState(statement, "23514", "$insert'URGENT', 'HIGH')")
            assertSqlState(statement, "23514", "$insert'HIGH', 'high')")
        }
    }
}
