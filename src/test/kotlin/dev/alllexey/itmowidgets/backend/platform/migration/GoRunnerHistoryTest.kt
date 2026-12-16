package dev.alllexey.itmowidgets.backend.platform.migration

import org.flywaydb.core.api.MigrationState
import org.flywaydb.core.api.MigrationVersion
import org.junit.jupiter.api.Test
import org.springframework.core.io.support.PathMatchingResourcePatternResolver
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue
import kotlin.test.fail

/**
 * Flyway validates a schema migrated by the Go runner (`internal/platform/migrate`), so the Kotlin image can run on a
 * database the Go image migrated (docs/go-rewrite/features.md, "Migrations"). The JVM cannot run the Go runner, so
 * [goMigrated] repeats what it does, statement for statement: its `createHistory` DDL, each script and its history
 * row in one transaction, and the row its `apply` inserts (`installed_by` = `current_user`, `installed_on` left to
 * the column default) with the checksums the Go runner computes, pinned by `migrate_test.go` and this list. The
 * reverse direction, the Go runner accepting a history Flyway wrote, is `flyway_test.go` on the Go side.
 */
class GoRunnerHistoryTest : MigrationTestBase() {
    private class Script(val version: String, val description: String, val file: String, val sql: String)

    private val scripts: List<Script> by lazy {
        PathMatchingResourcePatternResolver().getResources("classpath*:db/migration/V*__*.sql")
            .map { resource ->
                val file = requireNotNull(resource.filename)
                Script(
                    version = file.removePrefix("V").substringBefore("__"),
                    description = file.substringAfter("__").removeSuffix(".sql").replace('_', ' '),
                    file = file,
                    sql = resource.inputStream.use { it.readBytes().toString(Charsets.UTF_8) }.removePrefix("\uFEFF"),
                )
            }
            .sortedBy { MigrationVersion.fromVersion(it.version) }
    }

    /** A schema the way the Go runner leaves it; only the schema name differs from its `public`. */
    private fun goMigrated(): String {
        val schema = newSchemaName()
        connection().use { connection ->
            connection.createStatement().use {
                it.execute("CREATE SCHEMA $schema")
                it.execute("SET search_path TO $schema")
                it.execute(
                    """
                    CREATE TABLE IF NOT EXISTS $schema.flyway_schema_history (
                        installed_rank integer NOT NULL,
                        version varchar(50),
                        description varchar(200) NOT NULL,
                        type varchar(20) NOT NULL,
                        script varchar(1000) NOT NULL,
                        checksum integer,
                        installed_by varchar(100) NOT NULL,
                        installed_on timestamp NOT NULL DEFAULT now(),
                        execution_time integer NOT NULL,
                        success boolean NOT NULL,
                        CONSTRAINT flyway_schema_history_pk PRIMARY KEY (installed_rank)
                    );
                    CREATE INDEX IF NOT EXISTS flyway_schema_history_s_idx ON $schema.flyway_schema_history (success);
                    """.trimIndent(),
                )
            }
            connection.autoCommit = false
            scripts.forEachIndexed { index, script ->
                val checksum = goChecksums[script.version]
                    ?: fail("add the Go runner's checksum of ${script.file} (migrate.Embedded().Scripts()) to goChecksums")
                connection.createStatement().use { it.execute(script.sql) }
                connection.prepareStatement(
                    "INSERT INTO $schema.flyway_schema_history " +
                        "(installed_rank, version, description, type, script, checksum, installed_by, execution_time, success) " +
                        "VALUES (?, ?, ?, 'SQL', ?, ?, current_user, ?, true)",
                ).use {
                    it.setInt(1, index + 1)
                    it.setString(2, script.version)
                    it.setString(3, script.description)
                    it.setString(4, script.file)
                    it.setInt(5, checksum)
                    it.setInt(6, 3)
                    it.executeUpdate()
                }
                connection.commit()
            }
        }
        return schema
    }

    @Test
    fun `Flyway validates a history the Go runner wrote and finds nothing to migrate`() {
        val schema = goMigrated()
        val flyway = isolatedFlyway(schema)
        val result = flyway.validateWithResult()
        assertTrue(
            result.validationSuccessful,
            result.errorDetails?.errorMessage ?: result.invalidMigrations.joinToString { it.errorDetails.errorMessage },
        )
        val applied = flyway.info().applied()
        assertEquals(MigrationScripts.count, applied.size)
        assertTrue(applied.all { it.state == MigrationState.SUCCESS }, applied.joinToString { "${it.version} ${it.state}" })
        assertEquals(MigrationScripts.latest, flyway.info().current().version.toString())
        assertEquals(0, flyway.migrate().migrationsExecuted)
    }

    @Test
    fun `Flyway refuses a Go history whose checksum or description differs`() {
        val schema = goMigrated()
        execute("UPDATE $schema.flyway_schema_history SET checksum = checksum + 1 WHERE version = '${MigrationScripts.latest}'")
        assertFalse(isolatedFlyway(schema).validateWithResult().validationSuccessful)

        val other = goMigrated()
        execute("UPDATE $other.flyway_schema_history SET description = description || ' x' WHERE version = '1'")
        assertFalse(isolatedFlyway(other).validateWithResult().validationSuccessful)
    }

    private companion object {
        /**
         * The checksums the Go runner stores (`migrate.Embedded().Scripts()`): V1..V43 equal Flyway's own golden list
         * of `migrate_test.go`, V44 is the Go value of docs/go-rewrite/features.md, so this test is also Flyway's
         * check of it.
         */
        val goChecksums = mapOf(
            "1" to 2141784825, "2" to 1413684701, "3" to -1417092174, "4" to 1569685034, "5" to -931902261,
            "6" to 2103221731, "7" to 1610620824, "8" to -757901707, "9" to 1329266436, "10" to 1915682821,
            "11" to -1149487857, "12" to 345323051, "13" to 1843899553, "14" to -762526339, "15" to -1338178537,
            "16" to -529977722, "17" to -297503586, "18" to 981251643, "19" to -2079754256, "20" to 237316105,
            "21" to -2016512937, "22" to -1388758274, "24" to -661145745, "25" to 691295798, "26" to 1301905575,
            "27" to 1927704445, "28" to -1632223415, "29" to 704347694, "30" to 1566763683, "31" to 1545984651,
            "32" to -1504047617, "33" to -2036756537, "34" to -91238154, "35" to 1379401005, "36" to -1201622293,
            "37" to 2114205931, "38" to 843408855, "39" to -115470765, "40" to 1864904193, "41" to -2116792248,
            "42" to 636955585, "43" to -739277631, "44" to 747923740,
        )
    }
}
