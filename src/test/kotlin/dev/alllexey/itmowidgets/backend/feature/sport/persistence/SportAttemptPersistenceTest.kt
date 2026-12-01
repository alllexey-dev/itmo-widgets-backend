package dev.alllexey.itmowidgets.backend.feature.sport.persistence

import dev.alllexey.itmowidgets.backend.feature.app.model.AppPlatform
import dev.alllexey.itmowidgets.backend.feature.connections.model.ConnectionScope
import dev.alllexey.itmowidgets.backend.feature.push.service.PushAlert
import dev.alllexey.itmowidgets.backend.feature.push.web.FcmTypedWrapper
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAttemptExecutor
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportQueueCandidate
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportQueueKind
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptReporter
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportNotificationIntent
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptOutcome
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptPriority
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptReportRequest
import dev.alllexey.itmowidgets.backend.platform.error.InvalidRequestDataException
import dev.alllexey.itmowidgets.backend.platform.error.NotFoundException
import dev.alllexey.itmowidgets.backend.platform.metrics.DailyCounters
import dev.alllexey.itmowidgets.backend.platform.metrics.DailyMetric
import dev.alllexey.itmowidgets.backend.testing.InstantMatchers.anyInstant
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.params.ParameterizedTest
import org.junit.jupiter.params.provider.EnumSource
import org.mockito.ArgumentMatchers.any
import org.mockito.ArgumentMatchers.anyInt
import org.mockito.ArgumentMatchers.eq
import org.mockito.Mockito.verify
import org.mockito.Mockito.verifyNoInteractions
import org.mockito.Mockito.`when`
import org.springframework.beans.factory.annotation.Autowired
import java.time.Duration
import java.time.OffsetDateTime
import java.util.UUID
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/** The `sport_attempts` row of a reservation, the push's `attempt` key and `POST /api/sport/attempts/report`'s service. */
class SportAttemptPersistenceTest : SportQueuePersistenceTest() {
    @Autowired private lateinit var attempts: SportAttemptService

    @Autowired private lateinit var counters: DailyCounters

    @BeforeEach
    fun forgetEarlierCounts() {
        counters.drain()
    }

    @ParameterizedTest
    @EnumSource(SportQueueKind::class)
    fun `a reservation writes one row for its attempt with the owner, the lesson and the push as executor`(kind: SportQueueKind) {
        val fixture = fixture(kind)

        val first = prepare(fixture)
        clock.advance(Duration.ofMinutes(15))
        val second = prepare(fixture, bindUnresolved = false)

        assertEquals(SportAttemptExecutor.PUSH, first.executor)
        assertEquals(
            listOf(
                listOf(
                    kind.name,
                    fixture.candidate.entryId,
                    1,
                    fixture.owner,
                    fixture.lesson,
                    "PUSH",
                    clock.instant().minusSeconds(15 * 60),
                ),
                listOf(kind.name, fixture.candidate.entryId, 2, fixture.owner, fixture.lesson, "PUSH", clock.instant()),
            ),
            rows(fixture.owner),
        )
        assertEquals(2, second.attemptNumber)
        assertEquals(mapOf(Triple(SportAttemptExecutor.METRIC, kind.name, "PUSH") to 2L), counts())
    }

    @ParameterizedTest
    @EnumSource(SportQueueKind::class)
    fun `an attempt reserved for a live agent records the agent as executor`(kind: SportQueueKind) {
        val fixture = fixture(kind, withDevice = false)
        `when`(agents.isLive(fixture.owner, ConnectionScope.SPORT)).thenReturn(true)

        val intent = prepare(fixture)

        assertEquals(SportAttemptExecutor.AGENT, intent.executor)
        assertEquals("AGENT", rows(fixture.owner).single()[5])
        assertEquals(mapOf(Triple(SportAttemptExecutor.METRIC, kind.name, "AGENT") to 1L), counts())
    }

    @ParameterizedTest
    @EnumSource(SportQueueKind::class)
    fun `a rolled back reservation leaves no row and no count`(kind: SportQueueKind) {
        val fixture = fixture(kind)

        assertFailsWith<IllegalStateException> {
            inTransaction {
                prepare(fixture)
                error("Synthetic reservation rollback")
            }
        }

        assertEquals(emptyList(), rows(fixture.owner))
        assertEquals(emptyMap(), counts())
    }

    @ParameterizedTest
    @EnumSource(SportQueueKind::class)
    fun `an Android push carries the attempt key next to recipient_isu`(kind: SportQueueKind) {
        val fixture = fixture(kind)
        val intent = prepare(fixture)

        delivery.deliver(intent)

        val key = mapOf("attempt" to "sport-${kind.name.lowercase()}:${fixture.candidate.entryId}:1")
        verify(fcm).sendDataMessage(eq(fixture.token), any<FcmTypedWrapper<Any?>>(), anyInt(), anyInstant(), eq(key) ?: key)
    }

    @ParameterizedTest
    @EnumSource(SportQueueKind::class)
    fun `an iOS alert carries the same attempt key`(kind: SportQueueKind) {
        val fixture = fixture(kind, platform = "IOS")
        val intent = prepare(fixture)

        delivery.deliver(intent)

        val key = mapOf("attempt" to "sport-${kind.name.lowercase()}:${fixture.candidate.entryId}:1")
        verify(fcm).sendAlertMessage(
            eq(fixture.token),
            any<FcmTypedWrapper<Any?>>(),
            anyInt(),
            anyInstant(),
            any(PushAlert::class.java) ?: ALERT,
            eq(key) ?: key,
        )
    }

    @Test
    fun `the owner's report is stored with the reporting app and Backend's time, counted once`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        counters.drain()
        val install = UUID.randomUUID()

        assertTrue(attempts.report(fixture.owner, report(intent), SportAttemptReporter(install, AppPlatform.IOS, "2.4.0")))

        assertEquals(
            listOf(
                install, "IOS", "2.4.0", "FAILED", "network", RECEIVED.toInstant(), STARTED.toInstant(), FINISHED.toInstant(),
                clock.instant(),
            ),
            reports(intent).single(),
        )
        assertEquals(
            mapOf(
                Triple(SportAttemptOutcome.METRIC, "FREE", "FAILED") to 1L,
                Triple(SportAttemptOutcome.FIRST_METRIC, "FREE", "") to 1L,
            ),
            counts(),
        )
    }

    @Test
    fun `a report changes no queue state`() {
        val fixture = fixture(SportQueueKind.AUTO)
        val intent = prepare(fixture)
        val before = entry(fixture)

        attempts.report(fixture.owner, report(intent, outcome = SportAttemptOutcome.BOOKED, reason = null), reporter())

        assertEquals(before, entry(fixture))
    }

    @Test
    fun `an unknown and a foreign attempt answer the same not found and store nothing`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        val stranger = owner()

        val foreign = assertFailsWith<NotFoundException> { attempts.report(stranger, report(intent), reporter()) }
        val unknown = assertFailsWith<NotFoundException> {
            attempts.report(fixture.owner, report(intent, attempt = "sport-free:${fixture.candidate.entryId}:2"), reporter())
        }

        assertEquals(foreign.message, unknown.message)
        assertEquals(emptyList(), reports(intent))
        assertEquals(emptyMap(), counts().filterKeys { it.first != SportAttemptExecutor.METRIC })
    }

    @Test
    fun `a repeated report of the same install changes nothing`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        val reporter = reporter()
        attempts.report(fixture.owner, report(intent), reporter)
        counters.drain()

        assertFalse(attempts.report(fixture.owner, report(intent, outcome = SportAttemptOutcome.BOOKED, reason = null), reporter))

        assertEquals("FAILED", reports(intent).single()[3])
        assertEquals(emptyMap(), counts())
    }

    @Test
    fun `two devices of the owner keep a report each and the first one counts as the attempt's first`() {
        val fixture = fixture(SportQueueKind.AUTO)
        val intent = prepare(fixture)
        counters.drain()

        assertTrue(attempts.report(fixture.owner, report(intent), reporter()))
        assertTrue(
            attempts.report(fixture.owner, report(intent, outcome = SportAttemptOutcome.BOOKED, reason = null), reporter()),
        )

        assertEquals(listOf("FAILED", "BOOKED"), reports(intent).map { it[3] })
        assertEquals(
            mapOf(
                Triple(SportAttemptOutcome.METRIC, "AUTO", "FAILED") to 1L,
                Triple(SportAttemptOutcome.METRIC, "AUTO", "BOOKED") to 1L,
                Triple(SportAttemptOutcome.FIRST_METRIC, "AUTO", "") to 1L,
            ),
            counts(),
        )
    }

    @Test
    fun `apps that name no install share one report per attempt`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        val anonymous = SportAttemptReporter(null, AppPlatform.ANDROID, "2.3.0")

        assertTrue(attempts.report(fixture.owner, report(intent), anonymous))
        assertFalse(attempts.report(fixture.owner, report(intent, outcome = SportAttemptOutcome.FULL), anonymous))
        assertTrue(attempts.report(fixture.owner, report(intent), reporter()))

        assertEquals(listOf(null, "FAILED"), reports(intent).first().let { listOf(it[0], it[3]) })
        assertEquals(2, reports(intent).size)
    }

    @Test
    fun `at most five installs report one attempt`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)

        val stored = (1..7).map { attempts.report(fixture.owner, report(intent), reporter()) }

        assertEquals(List(5) { true } + listOf(false, false), stored)
        assertEquals(SportAttemptService.MAX_REPORTS_PER_ATTEMPT, reports(intent).size)
    }

    @Test
    fun `malformed keys, reasons, lessons and timestamps are refused before anything is stored`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        val invalid = listOf(
            report(intent, attempt = "sport-free:${fixture.candidate.entryId}"),
            report(intent, attempt = "sport-other:${fixture.candidate.entryId}:1"),
            report(intent, attempt = "sport-free:0:1"),
            report(intent, attempt = "sport-free:${"9".repeat(70)}:1"),
            report(intent, reason = "Network"),
            report(intent, reason = "a".repeat(33)),
            report(intent, reason = ""),
            report(intent).copy(lessonId = intent.lessonId + 1),
            report(intent).copy(receivedAt = OffsetDateTime.parse("1970-01-01T00:00:00Z")),
            report(intent).copy(startedAt = OffsetDateTime.parse("2100-01-01T00:00:00Z")),
            report(intent).copy(finishedAt = OffsetDateTime.parse("+20000-01-01T00:00:00Z")),
        )

        invalid.forEach { request ->
            assertFailsWith<InvalidRequestDataException>(request.toString()) { attempts.report(fixture.owner, request, reporter()) }
        }
        assertEquals(emptyList(), reports(intent))
    }

    @Test
    fun `the priorities are stored as sent and a downgrade is counted by sent and arrived priority`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        counters.drain()
        val requests = listOf(
            report(intent).copy(priority = SportAttemptPriority.NORMAL, originalPriority = SportAttemptPriority.HIGH),
            report(intent).copy(priority = SportAttemptPriority.HIGH, originalPriority = SportAttemptPriority.HIGH),
            report(intent).copy(priority = SportAttemptPriority.UNKNOWN, originalPriority = SportAttemptPriority.UNKNOWN),
            report(intent).copy(priority = SportAttemptPriority.NORMAL, originalPriority = null),
            report(intent),
        )

        requests.forEach { assertTrue(attempts.report(fixture.owner, it, reporter())) }

        assertEquals(
            listOf(
                listOf("NORMAL", "HIGH"),
                listOf("HIGH", "HIGH"),
                listOf("UNKNOWN", "UNKNOWN"),
                listOf("NORMAL", null),
                listOf(null, null),
            ),
            priorities(intent),
        )
        assertEquals(
            mapOf(
                Triple(SportAttemptPriority.METRIC, "HIGH", "NORMAL") to 1L,
                Triple(SportAttemptPriority.METRIC, "HIGH", "HIGH") to 1L,
                Triple(SportAttemptPriority.METRIC, "UNKNOWN", "UNKNOWN") to 1L,
            ),
            counts().filterKeys { it.first == SportAttemptPriority.METRIC },
        )
    }

    @Test
    fun `a repeated report counts no priority`() {
        val fixture = fixture(SportQueueKind.AUTO)
        val intent = prepare(fixture)
        val reporter = reporter()
        val request = report(intent).copy(priority = SportAttemptPriority.NORMAL, originalPriority = SportAttemptPriority.HIGH)
        attempts.report(fixture.owner, request, reporter)
        counters.drain()

        assertFalse(attempts.report(fixture.owner, request, reporter))

        assertEquals(emptyMap(), counts())
    }

    @Test
    fun `a device clock far off is stored as sent, and the start may be absent`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        val skewed = OffsetDateTime.parse("2019-05-01T03:00:00+03:00")

        attempts.report(
            fixture.owner,
            report(intent, outcome = SportAttemptOutcome.SKIPPED, reason = "signed_out")
                .copy(receivedAt = skewed, startedAt = null, finishedAt = skewed.plusSeconds(1)),
            reporter(),
        )

        val row = reports(intent).single()
        assertEquals(listOf(skewed.toInstant(), null, skewed.plusSeconds(1).toInstant()), row.subList(5, 8))
        assertEquals("signed_out", row[4])
    }

    @Test
    fun `account deletion and retention find the rows of an attempt through its owner`() {
        val fixture = fixture(SportQueueKind.FREE)
        val intent = prepare(fixture)
        attempts.report(fixture.owner, report(intent), reporter())

        assertEquals(1, attempts.deleteBatchBefore(OffsetDateTime.now(clock).plusSeconds(1).toInstant(), 10))

        assertEquals(emptyList(), rows(fixture.owner))
        assertEquals(0, jdbc.queryForObject("SELECT count(*) FROM sport_attempt_reports", Int::class.java))
        verifyNoInteractions(fcm)
    }

    private data class Fixture(
        val kind: SportQueueKind,
        val owner: UUID,
        val lesson: Long,
        val candidate: SportQueueCandidate,
        val token: String?,
    )

    private fun fixture(kind: SportQueueKind, withDevice: Boolean = true, platform: String = "ANDROID"): Fixture {
        val owner = owner()
        val start = OffsetDateTime.now(clock).plusHours(3)
        val target = lesson(start = start, end = start.plusHours(1))
        val candidate = when (kind) {
            SportQueueKind.AUTO -> auto(owner, lesson(start = start.minusWeeks(2), end = start.minusWeeks(2).plusHours(1)))
            SportQueueKind.FREE -> free(owner, target)
        }
        val token = if (withDevice) registerDevice(owner, platform = platform) else null
        return Fixture(kind, owner, target, candidate, token)
    }

    private fun prepare(fixture: Fixture, bindUnresolved: Boolean = true): SportNotificationIntent = assertNotNull(
        when (fixture.kind) {
            SportQueueKind.AUTO -> transitions.prepareAutoNotification(fixture.candidate, fixture.lesson, bindUnresolved)
            SportQueueKind.FREE -> transitions.prepareFreeNotification(fixture.candidate, fixture.lesson)
        },
    )

    private fun report(
        intent: SportNotificationIntent,
        attempt: String = intent.key.wire,
        outcome: SportAttemptOutcome = SportAttemptOutcome.FAILED,
        reason: String? = "network",
    ) = SportAttemptReportRequest(attempt, intent.lessonId, outcome, reason, RECEIVED, STARTED, FINISHED)

    private fun reporter() = SportAttemptReporter(UUID.randomUUID(), AppPlatform.ANDROID, "2.4.0")

    private fun rows(owner: UUID): List<List<Any?>> = jdbc.query(
        "SELECT queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at FROM sport_attempts WHERE user_id = ? ORDER BY attempt",
        { rs, _ ->
            listOf(
                rs.getString(1),
                rs.getLong(2),
                rs.getInt(3),
                rs.getObject(4, UUID::class.java),
                rs.getLong(5),
                rs.getString(6),
                rs.getObject(7, OffsetDateTime::class.java).toInstant(),
            )
        },
        owner,
    )

    private fun priorities(intent: SportNotificationIntent): List<List<String?>> = jdbc.query(
        """
        SELECT r.priority, r.original_priority FROM sport_attempt_reports r JOIN sport_attempts a ON a.id = r.attempt_id
        WHERE a.queue = ? AND a.entry_id = ? AND a.attempt = ? ORDER BY r.id
        """.trimIndent(),
        { rs, _ -> listOf(rs.getString(1), rs.getString(2)) },
        intent.kind.name,
        intent.entryId,
        intent.attemptNumber,
    )

    private fun reports(intent: SportNotificationIntent): List<List<Any?>> = jdbc.query(
        """
        SELECT r.install_id, r.platform, r.app_version, r.outcome, r.reason, r.received_at, r.started_at, r.finished_at, r.reported_at
        FROM sport_attempt_reports r JOIN sport_attempts a ON a.id = r.attempt_id
        WHERE a.queue = ? AND a.entry_id = ? AND a.attempt = ? ORDER BY r.id
        """.trimIndent(),
        { rs, _ ->
            listOf(
                rs.getObject(1, UUID::class.java), rs.getString(2), rs.getString(3), rs.getString(4), rs.getString(5),
                rs.getObject(6, OffsetDateTime::class.java)?.toInstant(), rs.getObject(7, OffsetDateTime::class.java)?.toInstant(),
                rs.getObject(8, OffsetDateTime::class.java)?.toInstant(), rs.getObject(9, OffsetDateTime::class.java)?.toInstant(),
            )
        },
        intent.kind.name,
        intent.entryId,
        intent.attemptNumber,
    )

    private fun entry(fixture: Fixture): String? = jdbc.queryForObject(
        "SELECT to_jsonb(e)::text FROM ${if (fixture.kind == SportQueueKind.AUTO) "sport_auto_sign_entries" else "sport_free_sign_entries"} e WHERE id = ?",
        String::class.java,
        fixture.candidate.entryId,
    )

    /** The pending counts of the sport attempt metrics, taken out of the counters. */
    private fun counts(): Map<Triple<DailyMetric, String, String>, Long> = counters.drain()
        .filterKeys { it.metric in METRICS }
        .entries.groupBy({ Triple(it.key.metric, it.key.dim1, it.key.dim2) }, { it.value })
        .mapValues { (_, values) -> values.sum() }

    companion object {
        private val RECEIVED = OffsetDateTime.parse("2026-09-21T09:00:01+03:00")
        private val STARTED = OffsetDateTime.parse("2026-09-21T09:04:30+03:00")
        private val FINISHED = OffsetDateTime.parse("2026-09-21T09:04:33+03:00")
        private val ALERT = PushAlert("t", "l", emptyList(), "c", "sport", PushAlert.InterruptionLevel.ACTIVE)
        private val METRICS = setOf(
            SportAttemptExecutor.METRIC,
            SportAttemptOutcome.METRIC,
            SportAttemptOutcome.FIRST_METRIC,
            SportAttemptPriority.METRIC,
        )
    }
}
