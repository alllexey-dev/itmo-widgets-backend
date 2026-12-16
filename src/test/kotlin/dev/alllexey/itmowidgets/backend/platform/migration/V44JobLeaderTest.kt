package dev.alllexey.itmowidgets.backend.platform.migration

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

/** `V44__job_leader.sql`; the version is looked up by name, so a renumbering at merge needs no edit here. */
class V44JobLeaderTest : MigrationTestBase() {
    private val version = MigrationScripts.versionOf("job_leader")

    /** The three work leases that get a holder and an expiry. */
    private val stateTables = listOf("external_review_sync_state", "teacher_summary_state", "sheet_rule_state")

    @Test
    fun `adds the expired leader row and empty work leases without rewriting the state tables or touching their rows`() {
        val schema = newSchemaName()
        isolatedFlyway(schema, target = MigrationScripts.before(version)).migrate()
        execute(
            "UPDATE $schema.external_review_sync_state SET etag = 'synthetic-etag', running_since = $SQL_START, " +
                "last_outcome = 'UPDATED', reviews_total = 7 WHERE provider = 'REVIEWS_WORK_GD'",
        )
        execute(
            "UPDATE $schema.teacher_summary_state SET running_since = $SQL_START, last_trigger = 'ADMIN', " +
                "budget_day = DATE '2026-09-08', budget_used = 5 WHERE id = 1",
        )
        execute(
            "UPDATE $schema.sheet_rule_state SET running_since = $SQL_START, budget_day = DATE '2026-09-08', budget_used = 3 WHERE id = 1",
        )
        val storage = { stateTables.map { count("SELECT pg_relation_filenode('$schema.$it')::bigint") } }
        val before = storage()
        assertEquals(0, count("SELECT count(*) FROM pg_tables WHERE schemaname = '$schema' AND tablename = 'job_leader'"))

        assertEquals(1, isolatedFlyway(schema, target = version).migrate().migrationsExecuted)

        // Nullable columns without defaults are a catalog change: the tables keep their files, nothing is rewritten.
        assertEquals(before, storage())
        assertEquals(
            1,
            count(
                "SELECT count(*) FROM $schema.external_review_sync_state WHERE provider = 'REVIEWS_WORK_GD' " +
                    "AND etag = 'synthetic-etag' AND running_since = $SQL_START AND last_outcome = 'UPDATED' AND reviews_total = 7 " +
                    "AND lease_holder IS NULL AND lease_expires_at IS NULL",
            ),
        )
        assertEquals(
            1,
            count(
                "SELECT count(*) FROM $schema.teacher_summary_state WHERE id = 1 AND running_since = $SQL_START " +
                    "AND last_trigger = 'ADMIN' AND budget_day = DATE '2026-09-08' AND budget_used = 5 " +
                    "AND lease_holder IS NULL AND lease_expires_at IS NULL",
            ),
        )
        assertEquals(
            1,
            count(
                "SELECT count(*) FROM $schema.sheet_rule_state WHERE id = 1 AND running_since = $SQL_START " +
                    "AND budget_day = DATE '2026-09-08' AND budget_used = 3 AND lease_holder IS NULL AND lease_expires_at IS NULL",
            ),
        )
        for (table in stateTables) assertEquals(1, count("SELECT count(*) FROM $schema.$table"), table)
        // The previous image never writes the new columns, so each has to be optional and without a default.
        assertEquals(
            3,
            count(
                "SELECT count(*) FROM information_schema.columns WHERE table_schema = '$schema' AND column_name = 'lease_holder' " +
                    "AND data_type = 'character varying' AND character_maximum_length = 128 " +
                    "AND is_nullable = 'YES' AND column_default IS NULL",
            ),
        )
        assertEquals(
            3,
            count(
                "SELECT count(*) FROM information_schema.columns WHERE table_schema = '$schema' AND column_name = 'lease_expires_at' " +
                    "AND data_type = 'timestamp with time zone' AND datetime_precision = 6 " +
                    "AND is_nullable = 'YES' AND column_default IS NULL",
            ),
        )

        // Nobody holds the leader row yet and it expired long ago, so the first instance takes it at once.
        assertEquals(1, count("SELECT count(*) FROM $schema.job_leader"))
        assertEquals(
            1,
            count(
                "SELECT count(*) FROM $schema.job_leader WHERE id = 1 AND holder = '' AND fencing_token = 0 " +
                    "AND expires_at = to_timestamp(0) AND expires_at < now()",
            ),
        )
    }

    @Test
    fun `the leader is one row with every field set and a token that never goes below zero`() {
        withConstraintSchema(version) { schema, sql, _, _ ->
            val leader = "$schema.job_leader"
            // The seeded row is the only one: another id breaks the check, the same id the primary key.
            assertSqlState(sql, "23514", "INSERT INTO $leader (id, holder, fencing_token, expires_at) VALUES (2, '', 0, now())")
            assertSqlState(sql, "23514", "INSERT INTO $leader (id, holder, fencing_token, expires_at) VALUES (0, '', 0, now())")
            assertSqlState(sql, "23505", "INSERT INTO $leader (id, holder, fencing_token, expires_at) VALUES (1, '', 0, now())")
            assertSqlState(sql, "23514", "UPDATE $leader SET id = 2")
            assertSqlState(sql, "23514", "UPDATE $leader SET fencing_token = -1")
            for (column in listOf("holder", "fencing_token", "expires_at")) {
                assertSqlState(sql, "23502", "UPDATE $leader SET $column = NULL")
            }
            assertSqlState(sql, "22001", "UPDATE $leader SET holder = '${"n".repeat(129)}'")
            assertEquals(1, sql.executeUpdate("UPDATE $leader SET holder = '${"n".repeat(128)}'"))

            // A take succeeds only on an expired row and moves the token up by one.
            val take = { holder: String ->
                sql.executeUpdate(
                    "UPDATE $leader SET holder = '$holder', fencing_token = fencing_token + 1, " +
                        "expires_at = now() + interval '30 seconds' WHERE id = 1 AND expires_at < now()",
                )
            }
            assertEquals(1, take("node-a/synthetic-1"))
            assertEquals(0, take("node-b/synthetic-2"))
            assertEquals(1, count("SELECT count(*) FROM $leader WHERE holder = 'node-a/synthetic-1' AND fencing_token = 1"))
            assertEquals(1, count("SELECT count(*) FROM $leader"))
        }
    }

    @Test
    fun `a work lease takes a holder and an expiry and gives them back`() {
        withConstraintSchema(version) { schema, sql, _, _ ->
            for (table in stateTables) {
                assertEquals(
                    1,
                    sql.executeUpdate(
                        "UPDATE $schema.$table SET lease_holder = '${"n".repeat(128)}', lease_expires_at = now() + interval '30 seconds'",
                    ),
                    table,
                )
                assertSqlState(sql, "22001", "UPDATE $schema.$table SET lease_holder = '${"n".repeat(129)}'")
                assertEquals(1, sql.executeUpdate("UPDATE $schema.$table SET lease_holder = NULL, lease_expires_at = NULL"), table)
            }
        }
    }
}
